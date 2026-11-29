package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/KonstantinPavlov/meet-memo/internal/config"
	"github.com/KonstantinPavlov/meet-memo/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
)

type tuiConfig struct {
	API      string          `yaml:"api"`
	BasePath string          `yaml:"base_path"`
	UserID   string          `yaml:"user_id"`
	Timeout  config.Duration `yaml:"timeout"`
	Auth     config.Auth     `yaml:"auth"`
}

func main() {
	cfgPath := flag.String("config", "configs/tui.yaml", "path to YAML config")
	userOverride := flag.String("user", "", "override user_id from config")
	flag.Parse()

	var cfg tuiConfig
	if err := config.Load(*cfgPath, &cfg); err != nil {
		fmt.Fprintf(os.Stderr, "failed to load config: %v\n", err)
		os.Exit(1)
	}

	if *userOverride != "" {
		cfg.UserID = *userOverride
	}

	if cfg.API == "" || cfg.Auth.Token == "" || cfg.UserID == "" {
		fmt.Fprintln(os.Stderr, "config must specify api, auth.token, and user_id")
		os.Exit(1)
	}

	apiClient := client.New(
		cfg.API,
		cfg.BasePath,
		cfg.Auth.Token,
		cfg.UserID,
		cfg.Timeout.Std(),
	)

	p := tea.NewProgram(
		tui.NewModel(apiClient),
		tea.WithAltScreen(),
	)

	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "tui error: %v\n", err)
		os.Exit(1)
	}
}