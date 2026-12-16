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

	"github.com/KonstantinPavlov/meet-memo/internal/auth"
	"github.com/KonstantinPavlov/meet-memo/internal/catalog"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/core"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore/local"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore/minio"
	"github.com/KonstantinPavlov/meet-memo/internal/http_server"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/KonstantinPavlov/meet-memo/internal/pg"
	"github.com/KonstantinPavlov/meet-memo/migrations"
	"github.com/labstack/echo/v5"
)

type AppConfig struct {
	App        config.App              `yaml:"app"`
	Server     config.Server           `yaml:"server"`
	Auth       config.Auth             `yaml:"auth"`
	Worker     WorkerConfig            `yaml:"worker"`
	Limits     Limits                  `yaml:"limits"`
	Storage    config.StorageConfig    `yaml:"storage"`
	Datasource config.DatasourceConfig `yaml:"datasource"`
}

type WorkerConfig struct {
	Addr    string          `yaml:"addr"`
	Token   string          `yaml:"token"`
	Timeout config.Duration `yaml:"timeout"`
}

type Limits struct {
	MaxUploadBytes  int64 `yaml:"max_upload_bytes"`
	MaxChatBodySize int64 `yaml:"max_chat_body_size"`
}

type AppResources struct {
	ConfigPath   string
	Logger       *logger.Logger
	Config       *AppConfig
	Store        filestore.Store
	Service      catalog.MeetingService
	WorkerClient *client.WorkerClient
	HTTPServer   http_server.HttpServer
}

var errConfig = errors.New("config error")

func setUpConfig(c core.Container[AppResources]) core.StopFn {
	cfg := AppConfig{}
	if err := config.Load(c.GetResources().ConfigPath, &cfg); err != nil {
		c.Stop(fmt.Errorf("%w: %w", errConfig, err))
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

func setUpService(c core.Container[AppResources]) core.StopFn {
	datasourceCfg := c.GetResources().Config.Datasource
	log := c.GetResources().Logger
	if datasourceCfg.Kind == "memory" {
		service := catalog.NewMemoryMeetingService(c.GetResources().Store, log)
		c.GetResources().Service = service
		return func() {}
	}
	if datasourceCfg.Kind == "pg" {
		pgClient := pg.New(datasourceCfg.Pg, log)
		err := pgClient.Start(c.GetContext())
		if err != nil {
			c.Stop(fmt.Errorf("%w: %w", errConfig, err))
			return func() {}
		}
		if datasourceCfg.Pg.AutoMigrate {
			err = pgClient.Migrate(c.GetContext(), migrations.FS)
			if err != nil {
				c.Stop(fmt.Errorf("%w: %w", errConfig, err))
				return func() {}
			}
		}
		service := catalog.NewPgMeetingService(c.GetResources().Store, pgClient, log)
		c.GetResources().Service = service
		return func() {
			err := pgClient.Stop(c.GetContext())
			if err != nil {
				log.Warn("pg client dont stop gracefully", "err", err)
			}
		}
	}
	c.Stop(fmt.Errorf("%w: failed to create datasource with kind %q", errConfig, datasourceCfg.Kind))
	return func() {}
}

func setUpHTTPServer(c core.Container[AppResources]) core.StopFn {
	cfg := c.GetResources().Config
	log := c.GetResources().Logger
	grace := cfg.App.ShutdownGrace.Std()

	auth := auth.InternalAuthenticator{Token: c.GetResources().Config.Auth.Token}
	workerClient := client.NewWorkerClient(cfg.Worker.Addr, cfg.Worker.Token, cfg.Worker.Timeout.Std())
	c.GetResources().WorkerClient = workerClient

	srv := http_server.NewHttpServer(&http_server.HttpServerOptions{
		Name:    "catalog",
		Address: cfg.Server.Addr,
		ConnectedRoutes: func(e *echo.Echo) {
			catalog.Routes(
				e,
				c.GetResources().Service,
				workerClient,
				auth,
				log,
				catalog.Limits{
					MaxUploadBytes:   c.GetResources().Config.Limits.MaxUploadBytes,
					MaxChatBodyBytes: c.GetResources().Config.Limits.MaxChatBodySize,
				})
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
		setUpService,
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
