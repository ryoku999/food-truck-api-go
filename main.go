package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/helmet"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/joho/godotenv"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrations embed.FS

const jsonTime = "2006-01-02T15:04:05.000Z"

func timestamp() string { return time.Now().UTC().Format(jsonTime) }

type application struct {
	pool    *pgxpool.Pool
	storage *fileStorage
	events  *realtime
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func main() {
	if err := run(); err != nil {
		slog.Error("Food Truck", "error", err)
		os.Exit(1)
	}
}

func run() error {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("configuración .env inválida")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startup, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if os.Getenv("DATABASE_URL") == "" {
		return errors.New("DATABASE_URL es obligatorio")
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		return errors.New("DATABASE_URL tiene un formato inválido")
	}
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cfg.MaxConns = 12
	pool, err := pgxpool.NewWithConfig(startup, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err = pool.Ping(startup); err != nil {
		return errors.New("no se pudo conectar a PostgreSQL")
	}
	a := &application{pool: pool}
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "migrate", "migrate-status", "migrate-down":
		sqlDB := stdlib.OpenDBFromPool(pool)
		defer sqlDB.Close()
		files, err := fs.Sub(migrations, "migrations")
		if err != nil {
			return err
		}
		provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, files)
		if err != nil {
			return err
		}
		if cmd == "migrate-status" {
			status, err := provider.Status(startup)
			for _, item := range status {
				fmt.Printf("%d %s\n", item.Source.Version, item.State)
			}
			return err
		}
		if cmd == "migrate-down" {
			_, err = provider.Down(startup)
		} else {
			_, err = provider.Up(startup)
		}
		return err
	case "bootstrap-admin":
		return a.bootstrapAdmin(startup)
	case "serve":
		return a.serve(ctx, startup)
	default:
		return errors.New("usa serve, migrate, migrate-status, migrate-down o bootstrap-admin")
	}
}

func (a *application) serve(ctx, startup context.Context) error {
	if len(os.Getenv("JWT_SECRET")) < 32 {
		return errors.New("JWT_SECRET debe contener al menos 32 bytes")
	}
	if (env("NODE_ENV", "development") == "production" || env("AUTH_COOKIE_SAME_SITE", "lax") == "none") && env("AUTH_COOKIE_SECURE", "false") != "true" {
		return errors.New("AUTH_COOKIE_SECURE debe ser true en producción o con SameSite=None")
	}
	for _, name := range []string{"JWT_EXPIRES_IN", "JWT_REFRESH_EXPIRES_IN"} {
		if duration(env(name, "15m")) <= 0 {
			return fmt.Errorf("%s tiene una duración inválida", name)
		}
	}
	var err error
	a.storage, err = newStorage(startup)
	if err != nil {
		return err
	}
	a.events, err = a.newRealtime()
	if err != nil {
		return err
	}
	defer a.events.close()
	go a.tokenCleanup(ctx)
	app := fiber.New(fiber.Config{BodyLimit: a.storage.maxSize + 65536, ErrorHandler: handleError})
	app.Use(recover.New(), helmet.New(), cors.New(cors.Config{
		AllowOrigins:     strings.Split(env("CORS_ORIGINS", "http://localhost:5173,http://localhost:7000"), ","),
		AllowCredentials: true,
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Content-Type", "Authorization"},
	}))
	app.Use(limiter.New(limiter.Config{Max: 6000, Expiration: 10 * time.Second, LimitReached: rateLimit}))
	prefix := "/" + strings.Trim(env("API_PREFIX", "api"), "/")
	a.routes(app.Group(prefix))
	mux := http.NewServeMux()
	mux.Handle("/socket.io/", a.events.handler)
	mux.Handle("/", adaptor.FiberApp(app))
	server := &http.Server{Addr: ":" + env("PORT", "8000"), Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 75 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	slog.Info("Food Truck API", "address", server.Addr, "prefix", prefix)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
