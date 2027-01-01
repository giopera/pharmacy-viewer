// Command pcs runs the PCS backend (Pharmacies Completeness Status):
// the HTTP API and the worker.
//
//	pcs serve                          HTTP API on LISTEN_ADDR (default :8000)
//	pcs worker [--once]                job loop: MSAL import, comparison, export
//	pcs worker msal                   download and import the Ministry's lists now
//	pcs worker lombardia               download and import Lombardy's positions now
//	pcs worker osm-feed                register the OSM feed again and show its state
//	pcs worker streets                 look up the street names now
//	pcs worker conflate|export         rebuild the comparison / write a PBF snapshot now
//	pcs import FARMACIE PARAFARMACIE import local copies of the two lists (.json or .geojson)
//	pcs healthcheck                    exit 0 if the local API answers /healthz
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/giopera/pharmacy-viewer/backend/internal/api"
	"github.com/giopera/pharmacy-viewer/backend/internal/config"
	"github.com/giopera/pharmacy-viewer/backend/internal/conflate"
	"github.com/giopera/pharmacy-viewer/backend/internal/db"
	"github.com/giopera/pharmacy-viewer/backend/internal/export"
	"github.com/giopera/pharmacy-viewer/backend/internal/lombardia"
	"github.com/giopera/pharmacy-viewer/backend/internal/msal"
	"github.com/giopera/pharmacy-viewer/backend/internal/osmfeed"
	"github.com/giopera/pharmacy-viewer/backend/internal/street"
	"github.com/giopera/pharmacy-viewer/backend/internal/worker"
)

const usage = `usage: pcs serve | pcs worker [--once] [loop|msal|lombardia|osm-feed|streets|conflate|export] | pcs import FARMACIE PARAFARMACIE | pcs healthcheck`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	var err error
	switch args[0] {
	case "serve", "api":
		err = serve(ctx)
	case "worker":
		err = runWorker(ctx, args[1:])
	case "import":
		err = importFiles(ctx, args[1:])
	case "healthcheck":
		err = healthcheck()
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func serve(ctx context.Context) error {
	cfg := config.Load()
	// Create/upgrade the schema before serving (waits for the database).
	pool, err := db.Connect(ctx, poolURL(cfg.DatabaseURL), 10, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.New(cfg, pool),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	slog.Info("API listening", "addr", cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// poolURL adds a short connect timeout for the API (a down database answers 503 quickly).
func poolURL(u string) string {
	if strings.Contains(u, "connect_timeout") {
		return u
	}
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	if strings.HasPrefix(u, "postgres://") || strings.HasPrefix(u, "postgresql://") {
		return u + sep + "connect_timeout=5"
	}
	return u + " connect_timeout=5"
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func runWorker(ctx context.Context, args []string) error {
	once := false
	cmd := "loop"
	for _, a := range args {
		switch a {
		case "--once":
			once = true
		case "loop", "msal", "lombardia", "osm-feed", "streets", "conflate", "export":
			cmd = a
		default:
			return fmt.Errorf("unknown worker argument %q\n%s", a, usage)
		}
	}
	cfg := config.Load()
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return err
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL, 4, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	switch cmd {
	case "msal":
		_, err = msal.Run(ctx, cfg, pool, true)
		return err
	case "lombardia":
		_, err = lombardia.Run(ctx, cfg, pool, true)
		return err
	case "streets":
		n, err := street.Run(ctx, cfg, pool)
		fmt.Println(n, "stations looked up")
		return err
	case "osm-feed":
		sub, err := osmfeed.Register(ctx, cfg)
		if err != nil {
			return err
		}
		printJSON(sub)
		if _, err := osmfeed.EnsureView(ctx, cfg, pool); err != nil {
			return err
		}
		st, err := osmfeed.Sync(ctx, cfg, pool)
		fmt.Println(st)
		return err
	case "conflate":
		stats, err := conflate.Run(ctx, cfg, pool)
		if err == nil {
			printJSON(stats)
		}
		return err
	case "export":
		path, err := export.Run(ctx, cfg, pool)
		if err == nil {
			fmt.Println(path)
		}
		return err
	}
	worker.New(cfg, pool).Loop(ctx, once)
	return nil
}

func healthcheck() error {
	addr := config.Load().ListenAddr
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("healthz: HTTP %d", resp.StatusCode)
	}
	return nil
}

// importFiles imports local copies of the two lists: the Ministry's JSON files,
// or the GeoJSON files of All The Places.
func importFiles(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("%s", usage)
	}
	cfg := config.Load()
	pool, err := db.Connect(ctx, cfg.DatabaseURL, 4, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	d, err := msal.ReadFiles(args[0], args[1])
	if err != nil {
		return err
	}
	_, err = msal.Store(ctx, cfg, pool, d, true)
	return err
}
