package reports

import (
	"food-truck-api-go/internal/modules/auth"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	pool *pgxpool.Pool
	auth *auth.Service
}

func New(pool *pgxpool.Pool, sessions *auth.Service) *Service {
	return &Service{pool: pool, auth: sessions}
}
