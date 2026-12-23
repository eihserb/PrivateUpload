// Command up is the qwa.lol encrypted file upload service.
//
//	up               run the server
//	up revoke ID     delete a file, for abuse reports
//	up healthcheck   exit 0 if the local server is healthy
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func envInt(name string, fallback int64) (int64, error) {
	n, err := strconv.ParseInt(env(name, strconv.FormatInt(fallback, 10)), 10, 64)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a positive whole number", name)
	}
	return n, nil
}

func openStore(ctx context.Context) (*Store, error) {
	maxTotal, err := envInt("MAX_STORAGE_BYTES", 20<<30)
	if err != nil {
		return nil, err
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	if file := os.Getenv("DATABASE_PASSWORD_FILE"); file != "" {
		secret, err := os.ReadFile(file)
		if err != nil {
			return nil, errors.New("cannot read DATABASE_PASSWORD_FILE")
		}
		u, err := url.Parse(dsn)
		if err != nil {
			return nil, errors.New("DATABASE_URL is not valid")
		}
		u.User = url.UserPassword(u.User.Username(), strings.TrimSpace(string(secret)))
		dsn = u.String()
	}
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, errors.New("DATABASE_URL is not valid")
	}
	return &Store{db: db, dir: env("DATA_DIR", "/data"), maxTotal: maxTotal}, nil
}

func serve(ctx context.Context, store *Store) error {
	if err := store.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	cfg := Config{
		UploadsEnabled: env("UPLOADS_ENABLED", "true") == "true",
		BehindProxy:    env("BEHIND_PROXY", "false") == "true",
	}
	var downloads int64
	for _, v := range []struct {
		dst      *int64
		name     string
		fallback int64
	}{
		{&cfg.MaxUpload, "MAX_UPLOAD_BYTES", 1 << 30},
		{&downloads, "MAX_DOWNLOADS", 1000},
		{&cfg.CreatesPerHour, "UPLOADS_PER_HOUR", 30},
		{&cfg.BytesPerHour, "UPLOAD_BYTES_PER_HOUR", 5 << 30},
		{&cfg.ReadsPerHour, "REQUESTS_PER_HOUR", 10000},
		{&cfg.MissesPerHour, "WRONG_TOKENS_PER_HOUR", 60},
		{&cfg.ReportsPerHour, "REPORTS_PER_HOUR", 10},
	} {
		n, err := envInt(v.name, v.fallback)
		if err != nil {
			return err
		}
		*v.dst = n
	}
	cfg.MaxDownloads = int(downloads)

	go func() {
		for {
			if _, err := store.Cleanup(ctx); err != nil && ctx.Err() == nil {
				slog.Error("cleanup failed; will retry")
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
		}
	}()

	alerts, err := alerterFromEnv(store)
	if err != nil {
		return err
	}
	if alerts != nil {
		go alerts.run(ctx)
	}
	app := &Server{store: store, cfg: cfg, alerts: alerts}
	if err := serveAdmin(ctx, app); err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              env("LISTEN", ":8080"),
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       10 * time.Minute,
		WriteTimeout:      10 * time.Minute,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		// The default logger prints client addresses with connection errors.
		ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
	}
	go func() {
		<-ctx.Done()
		stop, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = srv.Shutdown(stop)
	}()
	slog.Info("listening", "addr", srv.Addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// serveAdmin starts the operator page if ADMIN_LISTEN is set.
func serveAdmin(ctx context.Context, app *Server) error {
	addr := os.Getenv("ADMIN_LISTEN")
	if addr == "" {
		return nil
	}
	secret, err := os.ReadFile(os.Getenv("ADMIN_PASSWORD_FILE"))
	password := strings.TrimSpace(string(secret))
	if err != nil || len(password) < 20 {
		return errors.New("ADMIN_LISTEN needs ADMIN_PASSWORD_FILE, holding at least 20 characters")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return errors.New("cannot listen on ADMIN_LISTEN")
	}
	srv := &http.Server{
		Handler: app.AdminHandler(password), ReadTimeout: 30 * time.Second, WriteTimeout: 2 * time.Minute,
		ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	go func() {
		if err := srv.Serve(l); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("admin page stopped")
		}
	}()
	return nil
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "healthcheck" {
		c := http.Client{Timeout: 3 * time.Second}
		res, err := c.Get("http://127.0.0.1:8080/healthz")
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusNoContent {
			return errors.New("unhealthy")
		}
		return nil
	}
	store, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer store.db.Close()
	switch {
	case len(args) == 2 && args[0] == "revoke":
		return store.Revoke(ctx, args[1])
	case len(args) == 0:
		return serve(ctx, store)
	}
	return errors.New("usage: up [revoke ID | healthcheck]")
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "up:", err)
		os.Exit(1)
	}
}
