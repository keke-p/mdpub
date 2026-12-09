// Command mdpub publishes Markdown articles with images as static HTML.
//
// Usage:
//
//	mdpub [serve]         start the HTTP server (default)
//	mdpub rebuild         regenerate every public page
//	mdpub hash-password   read a password from stdin and print an argon2id hash
//	mdpub healthcheck     exit 0 if GET /_health succeeds (for Docker HEALTHCHECK)
//	mdpub backup <file|-> write a consistent copy of the database (VACUUM INTO); "-" = stdout
//	mdpub version         print the version
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // honour TZ in minimal containers

	"golang.org/x/term"

	"mdpub/internal/auth"
	"mdpub/internal/config"
	"mdpub/internal/db"
	"mdpub/internal/markdown"
	"mdpub/internal/server"
	"mdpub/internal/site"
)

// version is set with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	cmd := "serve"
	args := os.Args[1:]
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "serve":
		err = runServe(log)
	case "rebuild":
		err = runRebuild(log)
	case "hash-password":
		err = runHashPassword()
	case "healthcheck":
		err = runHealthcheck()
	case "backup":
		err = runBackup(log, args)
	case "version", "-v", "--version":
		fmt.Println("mdpub", version)
	case "help", "-h", "--help":
		usage(os.Stdout)
	default:
		usage(os.Stderr)
		os.Exit(2)
	}
	if err != nil {
		log.Error("fatal", "cmd", cmd, "err", err)
		os.Exit(1)
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `usage: mdpub <command>

commands:
  serve           start the HTTP server (default)
  rebuild         regenerate every public page
  hash-password   read a password from stdin and print an argon2id hash
  healthcheck     check GET /_health on LISTEN_ADDR (for Docker HEALTHCHECK)
  backup <file|-> write a consistent copy of the database (VACUUM INTO);
                  "-" writes it to stdout
  version         print the version
`)
}

type app struct {
	cfg  *config.Config
	db   *db.DB
	site *site.Site
}

func open(ctx context.Context, log *slog.Logger, mode config.Mode) (*app, error) {
	cfg, err := config.Load(mode)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, err
	}
	database, err := db.Open(ctx, cfg.DBPath())
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	st, err := site.New(cfg, database, markdown.New(markdown.Options{AllowRawHTML: cfg.AllowRawHTML}), log)
	if err != nil {
		database.Close()
		return nil, err
	}
	if err := st.EnsureDirs(); err != nil {
		database.Close()
		return nil, err
	}
	return &app{cfg: cfg, db: database, site: st}, nil
}

func runServe(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a, err := open(ctx, log, config.ModeServe)
	if err != nil {
		return err
	}
	defer a.db.Close()
	log.Info("starting mdpub", "version", version, "data_dir", a.cfg.DataDir)
	if rebuilt, err := a.site.RebuildIfNeeded(ctx); err != nil {
		return fmt.Errorf("initial rebuild: %w", err)
	} else if rebuilt {
		log.Info("templates or settings changed: site rebuilt")
	}
	srv, err := server.New(a.cfg, a.db, a.site, log)
	if err != nil {
		return err
	}
	if err := srv.Run(ctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runRebuild(log *slog.Logger) error {
	ctx := context.Background()
	a, err := open(ctx, log, config.ModeCLI)
	if err != nil {
		return err
	}
	defer a.db.Close()
	return a.site.RebuildAll(ctx)
}

func runBackup(log *slog.Logger, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: mdpub backup <destination file | ->")
	}
	dest := args[0]
	toStdout := dest == "-"
	if toStdout {
		// stdout carries the database; keep logs on stderr.
		log = slog.New(slog.NewJSONHandler(os.Stderr, nil))
	} else if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("%s already exists", dest)
	}
	ctx := context.Background()
	a, err := open(ctx, log, config.ModeCLI)
	if err != nil {
		return err
	}
	defer a.db.Close()
	if !toStdout {
		if err := a.db.Backup(ctx, dest); err != nil {
			return err
		}
		log.Info("database backed up", "file", dest)
		return nil
	}
	tmp := filepath.Join(a.cfg.DataDir, fmt.Sprintf(".backup-%d.db", time.Now().UnixNano()))
	defer os.Remove(tmp)
	if err := a.db.Backup(ctx, tmp); err != nil {
		return err
	}
	f, err := os.Open(tmp)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(os.Stdout, f)
	return err
}

func runHashPassword() error {
	var pass string
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "Password: ")
		p1, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		fmt.Fprint(os.Stderr, "Confirm:  ")
		p2, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return err
		}
		if string(p1) != string(p2) {
			return errors.New("passwords do not match")
		}
		pass = string(p1)
	} else {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		pass = strings.TrimRight(line, "\r\n")
	}
	if len(pass) < 8 {
		return errors.New("password must be at least 8 characters")
	}
	h, err := auth.HashPassword(pass)
	if err != nil {
		return err
	}
	fmt.Println(h)
	return nil
}

func runHealthcheck() error {
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/_health")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("health check returned %s", resp.Status)
	}
	return nil
}
