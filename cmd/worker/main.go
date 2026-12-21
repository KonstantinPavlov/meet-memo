package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/auth"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/core"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore/local"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore/minio"
	"github.com/KonstantinPavlov/meet-memo/internal/http_server"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/llm"
	llmdemo "github.com/KonstantinPavlov/meet-memo/internal/llm/demo"
	ollama "github.com/KonstantinPavlov/meet-memo/internal/llm/ollama"
	llmstub "github.com/KonstantinPavlov/meet-memo/internal/llm/stub"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/KonstantinPavlov/meet-memo/internal/pg"
	"github.com/KonstantinPavlov/meet-memo/internal/speech"
	speechdemo "github.com/KonstantinPavlov/meet-memo/internal/speech/demo"
	speechstub "github.com/KonstantinPavlov/meet-memo/internal/speech/stub"
	"github.com/KonstantinPavlov/meet-memo/internal/worker"
	"github.com/labstack/echo/v5"
)

type AppConfig struct {
	App        config.App              `yaml:"app"`
	Server     config.Server           `yaml:"server"`
	Auth       config.Auth             `yaml:"auth"`
	Storage    config.StorageConfig    `yaml:"storage"`
	Datasource config.DatasourceConfig `yaml:"datasource"`
	Worker     WorkerConfig            `yaml:"worker"`
	Providers  ProviderConfig          `yaml:"providers"`
}

type WorkerConfig struct {
	PollInterval config.Duration `yaml:"poll_interval"`
	StartDelay   config.Duration `yaml:"start_delay"`
	Lease        config.Duration `yaml:"lease"`
	Concurrency  int             `yaml:"concurrency"`
}

type ProviderConfig struct {
	Speech config.Provider `yaml:"speech"`
	LLM    config.Provider `yaml:"llm"`
}

type AppResources struct {
	ConfigPath string
	Logger     *logger.Logger
	Config     *AppConfig
	Store      filestore.Store
	PgClient   pg.PgClient
	Jobs       worker.JobSource
	Meetings   worker.MeetingSource
	Speech     speech.Speech
	LLM        llm.LLM
	HTTPServer http_server.HttpServer
}

var errConfig = errors.New("config error")

func setUpConfig(c core.Container[AppResources]) core.StopFn {
	cfg := AppConfig{}
	if err := config.Load(c.GetResources().ConfigPath, &cfg); err != nil {
		c.Stop(fmt.Errorf("%w: %w", errConfig, err))
		return func() {}
	}
	if cfg.Worker.PollInterval.Std() <= 0 || cfg.Worker.Lease.Std() <= 0 || cfg.Worker.Concurrency < 1 {
		c.Stop(fmt.Errorf("%w: worker.poll_interval and worker.lease must be positive, worker.concurrency must be at least 1", errConfig))
		return func() {}
	}
	c.GetResources().Config = &cfg
	return func() {}
}

func setUpLogger(c core.Container[AppResources]) core.StopFn {
	cfg := c.GetResources().Config
	l := logger.NewWithLevel(logger.StrLevel(cfg.App.LogLevel).Level())
	c.GetResources().Logger = l
	l.Info("Logger initialized", "level", cfg.App.LogLevel)
	return func() {}
}

func setUpStorage(c core.Container[AppResources]) core.StopFn {
	storageCfg := c.GetResources().Config.Storage
	if storageCfg.Kind == "local" {
		store, err := local.New(storageCfg.LocalPath)
		if err != nil {
			c.Stop(fmt.Errorf("%w: %w", errConfig, err))
			return func() {}
		}
		c.GetResources().Store = store
		return func() {}
	}
	if storageCfg.Kind == "minio" {
		store, err := minio.New(c.GetContext(), storageCfg.S3Config)
		if err != nil {
			c.Stop(fmt.Errorf("%w: %w", errConfig, err))
			return func() {}
		}
		c.GetResources().Store = store
		return func() {}
	}
	c.Stop(fmt.Errorf("%w: failed to create storage with kind %q", errConfig, storageCfg.Kind))
	return func() {}
}

func setUpDatasource(c core.Container[AppResources]) core.StopFn {
	cfg := c.GetResources().Config
	log := c.GetResources().Logger
	if cfg.Datasource.Kind != "pg" {
		c.Stop(fmt.Errorf("%w: datasource kind %q is not supported by worker", errConfig, cfg.Datasource.Kind))
		return func() {}
	}
	pgClient := pg.New(cfg.Datasource.Pg, log)
	if err := pgClient.Start(c.GetContext()); err != nil {
		c.Stop(fmt.Errorf("%w: %w", errConfig, err))
		return func() {}
	}
	c.GetResources().Meetings = pg.NewMeetingsRepo(pgClient, log)
	c.GetResources().PgClient = pgClient
	c.GetResources().Jobs = pg.NewJobsRepo(pgClient, pg.JobsRepoConfig{
		Lease:      cfg.Worker.Lease.Std(),
		StartDelay: cfg.Worker.StartDelay.Std(),
	})

	return func() {
		if err := pgClient.Stop(c.GetContext()); err != nil {
			log.Warn("pg client dont stop gracefully", "err", err)
		}
	}
}

func setUpProviders(c core.Container[AppResources]) core.StopFn {
	cfg := c.GetResources().Config.Providers
	log := c.GetResources().Logger
	switch cfg.Speech.Kind {
	case "stub":
		c.GetResources().Speech = speechstub.New(cfg.Speech)
	case "demo":
		c.GetResources().Speech = speechdemo.New(cfg.Speech)
	default:
		c.Stop(fmt.Errorf("%w: failed to create speech provider witk kind %q", errConfig, cfg.Speech.Kind))
		return func() {}
	}
	switch cfg.LLM.Kind {
	case "stub":
		c.GetResources().LLM = llmstub.New(cfg.LLM)
	case "demo":
		c.GetResources().LLM = llmdemo.New(cfg.LLM)
	case "ollama":
		c.GetResources().LLM = ollama.New(cfg.LLM)
	default:
		c.Stop(fmt.Errorf("%w: failed to create llm provider witk kind %q", errConfig, cfg.Speech.Kind))
		return func() {}
	}

	speechProvider := c.GetResources().Speech
	llmProvider := c.GetResources().LLM

	return func() {
		grace := c.GetResources().Config.App.ShutdownGrace.Std()
		stopCtx := context.WithoutCancel(c.GetContext())
		if grace > 0 {
			var cancel context.CancelFunc
			stopCtx, cancel = context.WithTimeout(stopCtx, grace)
			defer cancel()
		}
		if err := speechProvider.Stop(stopCtx); err != nil {
			log.Warn("speech provider dont stop gracefully", "err", err)
		}
		if err := llmProvider.Stop(stopCtx); err != nil {
			log.Warn("llm provider dont stop gracefully", "err", err)
		}
	}
}

func setUpWorker(c core.Container[AppResources]) core.StopFn {
	cfg := c.GetResources().Config
	log := c.GetResources().Logger

	runner := &worker.Runner{
		JobsSource: c.GetResources().Jobs,
		Processor: &worker.Processor{
			JobSource:     c.GetResources().Jobs,
			MeetingSource: c.GetResources().Meetings,
			Store:         c.GetResources().Store,
			Speech:        c.GetResources().Speech,
			LLM:           c.GetResources().LLM,
			Log:           c.GetResources().Logger,
		},
		Log:          c.GetResources().Logger,
		WorkerID:     instaceID(),
		Concurrency:  cfg.Worker.Concurrency,
		PollInterval: cfg.Worker.PollInterval.Std(),
	}

	go runner.Run(c.GetContext())
	log.Info("worker started", "worker_id", runner.WorkerID, "concurrency", cfg.Worker.Concurrency)

	return func() {
		grace := c.GetResources().Config.App.ShutdownGrace.Std()
		stopCtx := context.WithoutCancel(c.GetContext())
		if grace > 0 {
			var cancel context.CancelFunc
			stopCtx, cancel = context.WithTimeout(stopCtx, grace)
			defer cancel()
		}

		if err := runner.Shutdown(stopCtx); err != nil {
			log.Warn("worker dont stop gracefully", "err", err)
			return
		}
		log.Info("worker stopped")
	}
}

func instaceID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return fmt.Sprintf("worker-%d", os.Getpid())
	}
	return fmt.Sprintf("%s-%d", host, os.Getpid())
}

func setUpHTTPServer(c core.Container[AppResources]) core.StopFn {
	cfg := c.GetResources().Config
	log := c.GetResources().Logger
	grace := cfg.App.ShutdownGrace.Std()
	auth := auth.InternalAuthenticator{Token: cfg.Auth.Token}
	srv := http_server.NewHttpServer(&http_server.HttpServerOptions{
		Name:    "worker",
		Address: cfg.Server.Addr,
		ConnectedRoutes: func(e *echo.Echo) {
			chatter := &worker.Chatter{
				Users:    pg.NewUsersRepo(c.GetResources().PgClient, log),
				Chats:    pg.NewChatRepo(c.GetResources().PgClient, log),
				Meetings: c.GetResources().Meetings,
				LLM:      c.GetResources().LLM,
				Log:      log,
			}
			group := e.Group("", workerAuth(auth))
			group.POST("/chat", chatter.Chat)
		},
		Log:              log,
		GracefullTimeout: grace,
	})
	c.GetResources().HTTPServer = srv
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := srv.Start(c.GetContext())
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, http.ErrServerClosed) {
			log.Error("Http server stopped with error", "err", err)
			c.Stop(err)
		}
	}()

	return func() {
		srv.Stop()
		if grace <= 0 {
			<-done
			return
		}
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			log.Warn("http server did not finis live requests within grace", "grace", grace.String())
		}
	}
}

func workerAuth(a auth.Authenticator) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			id, err := a.Authenticate(c.Request())
			if err != nil {
				c.Response().Header().Set("Content-Type", "application/json")
				return c.JSON(http.StatusUnauthorized, api.ErrorBody{
					Error: api.ErrorDetail{Code: "unauthorized", Message: "not authorized"},
				})
			}
			c.SetRequest(c.Request().WithContext(identity.With(c.Request().Context(), id)))
			return next(c)
		}
	}
}

func main() {
	configPath := flag.String("config", "config.yaml", "Path to YAML file")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	container := core.NewContainer[AppResources](ctx)
	container.GetResources().ConfigPath = *configPath

	if err := container.Start(
		setUpConfig,
		setUpLogger,
		setUpStorage,
		setUpDatasource,
		setUpProviders,
		setUpWorker,
		setUpHTTPServer,
	); err != nil {
		if errors.Is(err, errConfig) {
			fmt.Fprintf(os.Stderr, "catalog: %v\n", err)
			os.Exit(2)
		}
		log.Fatalf("catalog: startup failed: %v", err)
	}
	container.GetResources().Logger.Info("application stopped")
}
