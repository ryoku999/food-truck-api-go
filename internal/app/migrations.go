package app

import (
	"context"
	"fmt"

	migrationdb "food-truck-api-go/db"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func runMigrations(ctx context.Context, pool *pgxpool.Pool, cmd string) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	files, err := migrationdb.Migrations()
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, files)
	if err != nil {
		return err
	}
	if cmd == "migrate-status" {
		status, err := provider.Status(ctx)
		for _, item := range status {
			fmt.Printf("%d %s\n", item.Source.Version, item.State)
		}
		return err
	}
	if cmd == "migrate-down" {
		_, err = provider.Down(ctx)
	} else {
		_, err = provider.Up(ctx)
	}
	return err
}
