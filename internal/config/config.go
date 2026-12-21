package config

import (
	"fmt"
	"os"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/filestore/minio"
	"gopkg.in/yaml.v3"
)

type App struct {
	LogLevel      string   `yaml:"log_level"`
	ShutdownGrace Duration `yaml:"shutdown_grace"`
}

type Server struct {
	Addr string `yaml:"addr"`
}

type Auth struct {
	Token string `yaml:"token"`
}

type StorageConfig struct {
	Kind      string         `yaml:"kind"`
	LocalPath string         `yaml:"local_path"`
	S3Config  minio.S3Config `yaml:"s3"`
}

type DatasourceConfig struct {
	Kind string   `yaml:"kind"`
	Pg   PgConfig `yaml:"pg"`
}

type PgConfig struct {
	DSN         string `yaml:"dsn"`
	MaxConns    int    `yaml:"max_conns"`
	AutoMigrate bool   `yaml:"auto_migrate"`
}

type Provider struct {
	Kind    string   `yaml:"kind"`
	Timeout Duration `yaml:"timeout"`
	Delay   Duration `yaml:"delay"`
	BaseURL string   `yaml:"base_url"`
	Model   string   `yaml:"model"`
}

// Общий метод для загрузки конфигураций приложений
func Load(path string, cfg any) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %q: %w", path, err)

	}
	defer f.Close()
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err = dec.Decode(cfg); err != nil {
		return fmt.Errorf("parse %q: %w", path, err)
	}
	return nil
}

type Duration time.Duration

// Разбор строк вида 15s 30s  и тд
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var raw string
	if err := value.Decode(&raw); err != nil {
		return err
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return err
	}
	*d = Duration(parsed)
	return nil
}

func (d Duration) Std() time.Duration { return time.Duration(d) }
