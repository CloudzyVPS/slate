// Package config loads runtime configuration for both the web server and the
// root agent from environment variables, with safe defaults.
package config

import (
	"os"
	"path/filepath"
	"runtime"
)

// Config holds runtime configuration shared by the `serve` and `agent` commands.
type Config struct {
	DataDir     string // base dir for the sqlite db and (in dev) generated configs
	DBPath      string // sqlite database file path
	HTTPAddr    string // listen address for the web UI, e.g. ":8080"
	AgentSocket string // path to the root agent's unix socket
	Dev         bool   // dev mode: agent simulates host ops instead of touching the system
}

// Load builds a Config from SLATE_* environment variables with sensible defaults.
// On non-Linux hosts (i.e. a Mac dev box) Dev defaults to true so the agent never
// tries to run useradd/nginx/systemctl.
func Load() Config {
	dev := runtime.GOOS != "linux" || os.Getenv("SLATE_DEV") == "1"
	dataDir := env("SLATE_DATA_DIR", defaultDataDir(dev))
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs // absolute paths so the agent's docroot validation passes
	}

	return Config{
		DataDir:     dataDir,
		DBPath:      filepath.Join(dataDir, "slate.db"),
		HTTPAddr:    env("SLATE_HTTP_ADDR", ":8080"),
		AgentSocket: env("SLATE_AGENT_SOCKET", defaultSocket(dev, dataDir)),
		Dev:         dev,
	}
}

func defaultDataDir(dev bool) string {
	if dev {
		return "./data"
	}
	return "/var/lib/slate"
}

func defaultSocket(dev bool, dataDir string) string {
	if dev {
		return filepath.Join(dataDir, "agent.sock")
	}
	return "/run/slate/agent.sock"
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
