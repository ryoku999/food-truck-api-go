package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"food-truck-api-go/internal/postgres/sqlc"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

var sqlDate = regexp.MustCompile(`"(createdAt|updatedAt|openedAt|closedAt|paidAt|sentAt|cancelledAt|joinedAt|lastSeenAt|processingAt|printedAt|failedAt)"\s*:\s*"([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,3})?)"`)

func ReadJSON(ctx context.Context, q Querier, sql string, args ...any) (any, error) {
	var data json.RawMessage
	err := q.QueryRow(ctx, sql, args...).Scan(&data)
	return JSONResult(data, err)
}

// JSONResult keeps the API date format for JSON projected by PostgreSQL.
func JSONResult(result []byte, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	data := json.RawMessage(result)
	if len(data) > 0 {
		data = sqlDate.ReplaceAllFunc(data, func(raw []byte) []byte {
			parts := sqlDate.FindSubmatch(raw)
			t, err := time.Parse("2006-01-02T15:04:05", string(parts[2]))
			if err != nil {
				return raw
			}
			return fmt.Appendf(nil, `"%s":"%s"`, parts[1], t.Format(shared.JSONTime))
		})
	}
	return data, nil
}

func InTx[T any](ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) (T, error)) (T, error) {
	var zero T
	tx, err := pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback(context.Background())
	data, err := fn(tx)
	if err != nil {
		return zero, err
	}
	if err = tx.Commit(ctx); err != nil {
		return zero, err
	}
	return data, nil
}

func Healthy(ctx context.Context, pool *pgxpool.Pool) bool {
	ok, err := db.New(pool).DatabaseHealth(ctx)
	return err == nil && ok
}

const UserBrief = `jsonb_build_object('id',u.id,'username',u.username)`
