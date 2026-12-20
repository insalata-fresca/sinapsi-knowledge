// Command sinapsi-knowledge serves platform canon, procedures, the inventory
// graph and search from an in-memory index of KNOWLEDGE_ROOT.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/canoncheck"
	"github.com/insalata-fresca/sinapsi-knowledge/internal/fts"
	"github.com/insalata-fresca/sinapsi-knowledge/internal/knowledge"
	"github.com/insalata-fresca/sinapsi-knowledge/internal/server"
)

// version is set at build time: -ldflags "-X main.version=<v>".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "validate" {
		os.Exit(canoncheck.Run(os.Args[2:], os.Stdout))
	}
	addr := env("LISTEN_ADDR", ":8080")
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" { // for the distroless HEALTHCHECK, which has no shell or curl
		os.Exit(healthcheck(addr))
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(addr, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(addr string, log *slog.Logger) error {
	root := os.Getenv("KNOWLEDGE_ROOT")
	if root == "" {
		return errors.New("KNOWLEDGE_ROOT is required")
	}
	search := knowledge.SearchBackend{}
	if dsn := os.Getenv("INDEX_DATABASE_URL"); dsn != "" {
		search.Configured = true
		store, err := fts.Open(dsn)
		if err != nil {
			log.Warn("index database configuration unavailable; serving memory search")
		} else {
			defer store.Close()
			search.Store = store
		}
	}
	s, err := server.New(root, version, log, search)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		for range hup {
			log.Info("SIGHUP: reloading")
			_ = s.Reload() // failure is logged; the old index keeps serving
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", addr, "version", version)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

func healthcheck(addr string) int {
	if addr[0] == ':' {
		addr = "127.0.0.1" + addr
	}
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "unhealthy:", err)
		return 1
	}
	return 0
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
