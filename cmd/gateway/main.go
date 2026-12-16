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
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/core"
	"github.com/KonstantinPavlov/meet-memo/internal/gateway"
	"github.com/KonstantinPavlov/meet-memo/internal/http_server"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/labstack/echo/v5"
)

type AppConfig struct {
	App    config.App            `yaml:"app"`
	Server config.Server         `yaml:"server"`
	Auth   config.Auth           `yaml:"auth"`
	Proxy  Proxy                 `yaml:"proxy"`
	Routes []gateway.RouteConfig `yaml:"routes"`
	Tokens []Token               `yaml:"tokens"`
}

type Proxy struct {
	Timeout config.Duration `yaml:"timeout"`
}

type Token struct {
	Token  string `yaml:"token"`
	Source string `yaml:"source"` // cli | vk | tg
}

type AppResources struct {
	ConfigPath string
	Logger     *logger.Logger
	Config     *AppConfig
	Auth       auth.Authenticator
	Proxy      *gateway.Proxy
	HTTPServer http_server.HttpServer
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

func setUpProxy(c core.Container[AppResources]) core.StopFn {
	cfg := c.GetResources().Config
	l := c.GetResources().Logger

	if cfg.Auth.Token == "" {
		c.Stop(fmt.Errorf("%w: auth.token is empty", errConfig))
		return func() {}
	}
	if cfg.Proxy.Timeout.Std() <= 0 {
		c.Stop(fmt.Errorf("%w: gateway.timeout must be positive and greater than 0 ", errConfig))
		return func() {}
	}
	tokens := make(map[string]string, len(cfg.Tokens))
	for idx, token := range cfg.Tokens {
		if token.Token == "" || !identity.ValidSource(token.Source) {
			c.Stop(fmt.Errorf("%w: token with index %d has invalid source %q", errConfig, idx, token.Source))
			return func() {}
		}

		if prev, ok := tokens[token.Token]; ok && prev != token.Source {
			c.Stop(fmt.Errorf("%w: token with index %d is listed for sources %q and %q", errConfig, idx, prev, token.Source))
			return func() {}
		}
		tokens[token.Token] = token.Source
	}
	routes, err := gateway.ParseRoutes(cfg.Routes)
	if err != nil {
		c.Stop(fmt.Errorf("%w: %w", errConfig, err))
		return func() {}
	}
	if len(routes) == 0 {
		l.Warn("gateway started without routes")
	}
	c.GetResources().Auth = auth.GatewayAuthenticator{Tokens: tokens}
	c.GetResources().Proxy = gateway.New(
		gateway.Config{
			Routes:  routes,
			Token:   cfg.Auth.Token,
			Timeout: cfg.Proxy.Timeout.Std(),
		}, l,
	)
	return func() {}
}

func setUpHTTPServer(c core.Container[AppResources]) core.StopFn {
	cfg := c.GetResources().Config
	l := c.GetResources().Logger
	grace := cfg.App.ShutdownGrace.Std()
	res := c.GetResources()

	srv := http_server.NewHttpServer(&http_server.HttpServerOptions{
		Name:    "gateway",
		Address: cfg.Server.Addr,
		ConnectedRoutes: func(e *echo.Echo) {
			res.Proxy.Register(e, gateway.Middleware(res.Auth))
		},
		Log:              l,
		GracefullTimeout: grace,
	})
	c.GetResources().HTTPServer = srv
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := srv.Start(c.GetContext())
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, http.ErrServerClosed) {
			l.Error("Http server stopped with error", "err", err)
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
			l.Warn("http server did not finis live requests within grace", "grace", grace.String())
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
		setUpProxy,
		setUpHTTPServer,
	); err != nil {
		if errors.Is(err, errConfig) {
			fmt.Fprintf(os.Stderr, "gateway: %v\n", err)
			os.Exit(2)
		}
		log.Fatalf("gateway: startup failed: %v", err)
	}
	
	container.GetResources().Logger.Info("application stopped")
}
