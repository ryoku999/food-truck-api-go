package operations

import (
	"context"

	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/objectstore"
	"food-truck-api-go/internal/realtime"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	pool    *pgxpool.Pool
	auth    *auth.Service
	storage *objectstore.Storage
	events  realtime.Publisher
}

func New(pool *pgxpool.Pool, sessions *auth.Service, storage *objectstore.Storage, events realtime.Publisher) *Service {
	return &Service{pool: pool, auth: sessions, storage: storage, events: events}
}

func AgentAuthenticator(pool *pgxpool.Pool) func(context.Context, string) (string, error) {
	return func(ctx context.Context, token string) (string, error) { return authenticateAgent(ctx, pool, token) }
}
