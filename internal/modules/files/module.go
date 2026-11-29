package files

import (
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/objectstore"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Service struct {
	pool    *pgxpool.Pool
	auth    *auth.Service
	storage *objectstore.Storage
}

func New(pool *pgxpool.Pool, sessions *auth.Service, storage *objectstore.Storage) *Service {
	return &Service{pool: pool, auth: sessions, storage: storage}
}
