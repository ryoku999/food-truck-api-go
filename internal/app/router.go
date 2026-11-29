package app

import (
	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/audit"
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/modules/cash"
	"food-truck-api-go/internal/modules/catalog"
	"food-truck-api-go/internal/modules/files"
	"food-truck-api-go/internal/modules/operations"
	"food-truck-api-go/internal/modules/reports"
	"food-truck-api-go/internal/modules/users"
	"food-truck-api-go/internal/objectstore"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/realtime"
	"food-truck-api-go/internal/shared"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

func register(r fiber.Router, pool *pgxpool.Pool, sessions *auth.Service, storage *objectstore.Storage, events realtime.Publisher) {
	httpapi.Route(r, "GET", "/", 200, func(fiber.Ctx) (any, error) { return shared.Object{"messsage": "FoodTruck API"}, nil })
	httpapi.Route(r, "GET", "/health", 200, func(c fiber.Ctx) (any, error) {
		return shared.Object{
			"timestamp": shared.Timestamp(),
			"services": shared.Object{
				"database": postgres.Healthy(c.Context(), pool),
				"storage":  storage.Healthy(c.Context()),
			},
		}, nil
	})
	sessions.Register(r)
	catalog.New(pool, sessions, storage, events).Register(r)
	files.New(pool, sessions, storage).Register(r)
	users.New(pool, sessions).Register(r)
	cash.New(pool, sessions).Register(r)
	operations.New(pool, sessions, storage, events).Register(r)
	reports.New(pool, sessions).Register(r)
	audit.New(pool, sessions).Register(r)
}
