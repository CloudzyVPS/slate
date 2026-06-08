// Command slate is a lean, single-binary web hosting control panel.
//
//	slate serve     run the web UI (unprivileged)
//	slate agent     run the privileged agent (root)
//	slate migrate   create/upgrade the database
//	slate admin     create the first admin login
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"slate/internal/agent"
	"slate/internal/auth"
	"slate/internal/config"
	"slate/internal/store"
	"slate/internal/web"
)

// Version is overridden at build time via -ldflags "-X main.Version=...".
var Version = "0.1.0-dev"

func main() {
	log.SetFlags(log.Ltime)
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = cmdServe()
	case "agent":
		err = cmdAgent()
	case "migrate":
		err = cmdMigrate()
	case "admin":
		err = cmdAdmin(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Println("slate", Version)
	default:
		usage()
		os.Exit(1)
	}
	if err != nil {
		log.Fatalf("error: %v", err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `slate — lean web hosting control panel

usage:
  slate serve                 run the web UI (unprivileged)
  slate agent                 run the privileged agent (root; auto-started in dev)
  slate migrate               create/upgrade the database
  slate admin create-user --email <e> --password <p>
  slate version
`)
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
}

func cmdServe() error {
	cfg := config.Load()
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signalContext()
	defer stop()

	// In dev, run the agent in-process so a single `slate serve` works locally.
	// In production the agent runs as a separate root systemd service.
	if cfg.Dev {
		ag := agent.New(cfg)
		go func() {
			if err := ag.Run(ctx); err != nil {
				log.Printf("agent: %v", err)
			}
		}()
		waitForSocket(cfg.AgentSocket, 2*time.Second)
	}

	srv := web.New(cfg, st, agent.NewClient(cfg.AgentSocket), Version)
	log.Printf("slate %s — web UI on %s (dev=%v, data=%s)", Version, cfg.HTTPAddr, cfg.Dev, cfg.DataDir)
	return srv.Run(ctx)
}

func cmdAgent() error {
	cfg := config.Load()
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return err
	}
	ctx, stop := signalContext()
	defer stop()
	log.Printf("slate agent — socket %s (dev=%v)", cfg.AgentSocket, cfg.Dev)
	return agent.New(cfg).Run(ctx)
}

func cmdMigrate() error {
	cfg := config.Load()
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()
	fmt.Println("database ready at", cfg.DBPath)
	return nil
}

func cmdAdmin(args []string) error {
	if len(args) < 1 || args[0] != "create-user" {
		return fmt.Errorf("usage: slate admin create-user --email <e> --password <p>")
	}
	fs := flag.NewFlagSet("create-user", flag.ExitOnError)
	email := fs.String("email", "", "admin email")
	password := fs.String("password", "", "admin password")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *email == "" || *password == "" {
		return fmt.Errorf("--email and --password are required")
	}

	cfg := config.Load()
	if err := os.MkdirAll(cfg.DataDir, 0o750); err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx := context.Background()
	acc, err := st.CreateAccount(ctx, "admin", "admin")
	if err != nil {
		return err
	}
	hash, err := auth.HashPassword(*password)
	if err != nil {
		return err
	}
	if _, err := st.CreateUser(ctx, acc.ID, *email, hash, "admin"); err != nil {
		return err
	}
	fmt.Printf("created admin %s (account %d)\n", *email, acc.ID)
	return nil
}

// waitForSocket blocks briefly until the agent's socket appears (dev convenience).
func waitForSocket(path string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}
