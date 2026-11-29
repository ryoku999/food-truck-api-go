package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"food-truck-api-go/internal/config"
	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/modules/operations"
	"food-truck-api-go/internal/objectstore"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/realtime"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/gofiber/fiber/v3/middleware/cors"
	"github.com/gofiber/fiber/v3/middleware/helmet"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/gofiber/fiber/v3/middleware/recover"
	"github.com/jackc/pgx/v5/pgxpool"
)

func Run(args []string) error {
	if err := config.Load(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startup, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	pool, err := postgres.Open(startup, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer pool.Close()
	sessions := auth.New(pool)
	cmd := "serve"
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "migrate", "migrate-status", "migrate-down":
		return runMigrations(startup, pool, cmd)
	case "bootstrap-admin":
		return sessions.BootstrapAdmin(startup)
	case "serve":
		return serve(ctx, startup, pool, sessions)
	default:
		return errors.New("usa serve, migrate, migrate-status, migrate-down o bootstrap-admin")
	}
}

func serve(ctx, startup context.Context, pool *pgxpool.Pool, sessions *auth.Service) error {
	if err := config.ValidateServer(); err != nil {
		return err
	}
	storage, err := objectstore.Open(startup)
	if err != nil {
		return err
	}
	origins := config.Origins()
	sockets, err := realtime.Open(ctx, origins, config.AccessCookie(), func(ctx context.Context, token string) (string, string, error) {
		user, err := sessions.AccessUser(ctx, token)
		if err != nil {
			return "", "", err
		}
		return user.ID, user.Role, nil
	}, operations.AgentAuthenticator(pool))
	if err != nil {
		return err
	}
	defer sockets.Close()
	go sessions.CleanupTokens(ctx)
	web := fiber.New(fiber.Config{BodyLimit: storage.MaxSize() + 65536, ErrorHandler: httpapi.HandleError})
	web.Use(recover.New(), helmet.New(), cors.New(cors.Config{
		AllowOrigins:     origins,
		AllowCredentials: true,
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Content-Type", "Authorization"},
	}))
	web.Use(limiter.New(limiter.Config{Max: 6000, Expiration: 10 * time.Second, LimitReached: httpapi.RateLimit}))
	prefix := "/" + strings.Trim(config.Get("API_PREFIX", "api"), "/")
	register(web.Group(prefix), pool, sessions, storage, sockets)
	mux := http.NewServeMux()
	mux.Handle("/socket.io/", sockets)
	mux.Handle("/", adaptor.FiberApp(web))
	server := &http.Server{Addr: ":" + config.Get("PORT", "8000"), Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 75 * time.Second}
	server.RegisterOnShutdown(sockets.Close)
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
