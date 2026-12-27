// Command ops runs the goetics/ops MCP server (`ops serve`) and validates
// configuration files (`ops validate`).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/goetics/ops/internal/backend"
	"github.com/goetics/ops/internal/backend/corral"
	"github.com/goetics/ops/internal/backend/opsv1"
	"github.com/goetics/ops/internal/backend/surgat"
	"github.com/goetics/ops/internal/backend/webhook"
	"github.com/goetics/ops/internal/config"
	"github.com/goetics/ops/internal/contract"
	"github.com/goetics/ops/internal/mcpserver"
	"github.com/goetics/ops/internal/notify"
	"github.com/goetics/ops/internal/redact"
)

const usageText = `usage: ops <command> [flags]

commands:
  validate   validate a configuration file
  serve      run the ops MCP server
`

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) < 1 {
		fmt.Fprint(stderr, usageText)
		return 1
	}
	switch args[0] {
	case "validate":
		return runValidate(ctx, args[1:], getenv, stdout, stderr)
	case "serve":
		return runServe(ctx, args[1:], getenv, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "ops: unknown command %q\n", args[0])
		fmt.Fprint(stderr, usageText)
		return 1
	}
}

// failWith prints a redacted error using scrubber to stderr and returns exit code 1.
func failWith(stderr io.Writer, scrubber *redact.Scrubber, err error) int {
	if err == nil {
		return 1
	}
	if scrubber == nil {
		scrubber = redact.New()
	}
	fmt.Fprintln(stderr, scrubber.String("ops: "+err.Error()))
	return 1
}

// fail prints a redacted error to stderr and returns exit code 1.
func fail(stderr io.Writer, err error) int {
	return failWith(stderr, nil, err)
}

func isLoopbackAddr(addr string) bool {
	host := addr
	if strings.HasPrefix(host, "[") {
		end := strings.Index(host, "]")
		if end < 0 {
			return false
		}
		host = host[1:end]
	} else if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1":
		return true
	}
	return false
}

func runValidate(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", "", "path to the ops configuration file")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *path == "" {
		return fail(stderr, errors.New("validate: --config is required"))
	}
	cfg, _, err := config.Load(*path, getenv)
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintf(stdout, "config OK: %d backend(s) from %s\n", len(cfg.Backends), *path)
	return 0
}

func runServe(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", "", "path to the ops configuration file")
	transport := fs.String("transport", "", "stdio or http (overrides server.transport)")
	listen := fs.String("listen", "", "listen address (overrides server.listen_addr)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *path == "" {
		return fail(stderr, errors.New("serve: --config is required"))
	}
	cfg, secrets, err := config.Load(*path, getenv)
	if err != nil {
		return fail(stderr, err)
	}
	if secrets == nil {
		secrets = &config.ResolvedSecrets{BackendTokens: map[string]string{}}
	}
	scrubber := redact.New(secrets.Values()...)
	logger := slog.New(scrubber.WrapHandler(slog.NewJSONHandler(stderr, nil)))

	mode := cfg.Server.Transport
	if *transport != "" {
		mode = *transport
	}
	if mode != "stdio" && mode != "http" {
		return failWith(stderr, scrubber, fmt.Errorf("serve: transport %q not allowed (stdio, http)", mode))
	}
	addr := cfg.Server.ListenAddr
	if *listen != "" {
		addr = *listen
	}
	if mode == "http" {
		if addr == "" {
			addr = "127.0.0.1:8080"
		}
		if cfg.Server.AuthTokenEnv != "" && secrets.ServerAuthToken == "" {
			return failWith(stderr, scrubber, contract.NewError(contract.ErrInvalidConfig, fmt.Sprintf("server.auth_token_env %q is empty", cfg.Server.AuthTokenEnv)))
		}
		if secrets.ServerAuthToken == "" && !cfg.Server.AllowUnauthenticated && !isLoopbackAddr(addr) {
			return failWith(stderr, scrubber, contract.NewError(contract.ErrInvalidConfig, fmt.Sprintf("non-loopback listen_addr %q requires auth_token_env or allow_unauthenticated", addr)))
		}
	}

	backends := make([]backend.Backend, 0, len(cfg.Backends))
	for i := range cfg.Backends {
		bc := cfg.Backends[i]
		token := ""
		if secrets != nil {
			token = secrets.BackendTokens[bc.Name]
		}
		var b backend.Backend
		var berr error
		switch bc.Type {
		case config.BackendOpsV1:
			b, berr = opsv1.New(bc, token, nil)
		case config.BackendCorral:
			b, berr = corral.New(bc, token, nil)
		case config.BackendSurgat:
			b, berr = surgat.New(bc, token, nil)
		case config.BackendWebhook:
			b, berr = webhook.NewWebhook(bc, token, nil)
		case config.BackendForgejoDispatch:
			b, berr = webhook.NewForgejoDispatch(bc, token, nil)
		default:
			berr = contract.NewError(contract.ErrInvalidConfig, fmt.Sprintf("serve: unsupported backend type %q", bc.Type))
		}
		if berr != nil {
			return failWith(stderr, scrubber, berr)
		}
		if b != nil {
			backends = append(backends, b)
		}
	}
	registry := backend.NewRegistry(backends, nil)
	registry.Warmup(ctx)

	var watcher *notify.Watcher
	if cfg.Notify.URL != "" {
		client := notify.NewWebhookClient(cfg.Notify.URL, secrets.NotifyToken, secrets.NotifyHMACSecret, cfg.Notify.MaxRetries, nil, nil)
		watcher = notify.NewWatcher(cfg.Notify, client, nil, logger)
	}
	srv, serr := mcpserver.New(mcpserver.Options{
		Version:  "",
		Registry: registry,
		Watcher:  watcher,
		Scrubber: scrubber,
		Logger:   logger,
	})
	if serr != nil {
		return failWith(stderr, scrubber, serr)
	}

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	shutdown := time.Duration(cfg.Server.ShutdownTimeoutSec) * time.Second

	if mode == "http" {
		hs := &http.Server{
			Addr:              addr,
			Handler:           srv.HTTPHandler(secrets.ServerAuthToken),
			ReadHeaderTimeout: 10 * time.Second,
		}
		logger.Info("serving ops", "transport", "http", "addr", addr)
		errCh := make(chan error, 1)
		go func() { errCh <- hs.ListenAndServe() }()
		select {
		case err := <-errCh:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				_ = watcherClose(watcher, shutdown, logger)
				return failWith(stderr, scrubber, err)
			}
		case <-sigCtx.Done():
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdown)
		defer cancel()
		var shutErr error
		if err := hs.Shutdown(shutdownCtx); err != nil {
			logger.Warn("http server shutdown failed", "error", err.Error())
			shutErr = err
		}
		if watcher != nil {
			if err := watcher.Close(shutdownCtx); err != nil {
				logger.Warn("watcher close failed", "error", err.Error())
				if shutErr == nil {
					shutErr = err
				}
			}
		}
		if shutErr != nil {
			return failWith(stderr, scrubber, shutErr)
		}
		return 0
	}
	logger.Info("serving ops", "transport", "stdio")
	if err := srv.RunStdio(sigCtx); err != nil && !errors.Is(err, context.Canceled) {
		_ = watcherClose(watcher, shutdown, logger)
		return failWith(stderr, scrubber, err)
	}
	if err := watcherClose(watcher, shutdown, logger); err != nil {
		return failWith(stderr, scrubber, err)
	}
	return 0
}

// watcherClose closes the optional watcher within d, logging and returning failures.
func watcherClose(w *notify.Watcher, d time.Duration, logger *slog.Logger) error {
	if w == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	if err := w.Close(ctx); err != nil {
		logger.Warn("watcher close failed", "error", err.Error())
		return err
	}
	return nil
}
