package users

import (
	"context"

	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5/pgconn"
)

func lockAdminUsers(ctx context.Context, q postgres.Querier) (pgconn.CommandTag, error) {
	return db.New(q).LockAdminUsers(ctx)
}

func isLastActiveAdmin(ctx context.Context, q postgres.Querier, id string, last *bool) error {
	row, err := db.New(q).IsLastActiveAdmin(ctx, id)
	if err != nil {
		return err
	}
	*last = row.Bool
	return nil
}

func writeUser(ctx context.Context, q postgres.Querier, id string, body shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "users", id, body, true)
}

func revokeUserRefreshTokens(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).RevokeUserRefreshTokens(ctx, id)
}

func readPublicUser(ctx context.Context, q postgres.Querier, saved string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadPublicUser(ctx, saved))
}

func (a *Service) listUsers(ctx context.Context, params query.Values) (any, error) {
	page, size, order, err := params.Page("createdAt", "desc", "username", "firstName", "createdAt", "updatedAt")
	if err != nil {
		return nil, err
	}
	var f postgres.Filters
	if s := params.Get("search"); s != "" {
		f.Add(s, `(strpos(lower(u.username),lower($%[1]d))>0 OR strpos(u.dni,$%[1]d)>0 OR strpos(lower(u."firstName"),lower($%[1]d))>0 OR strpos(lower(u."lastName"),lower($%[1]d))>0)`)
	}
	if s := params.Get("status"); s != "" {
		f.Add(s, `u.status=$%d`)
	}
	if s := params.Get("userRole"); s != "" {
		f.Add(s, `u."userRole"=$%d`)
	}
	return postgres.Paginated(ctx, a.pool, f, page, size, `SELECT u.id,u.username,u."firstName",u."createdAt",u."updatedAt",to_jsonb(u)-'password' AS payload FROM users u`, order)
}

func (a *Service) findUser(ctx context.Context, id string) (any, error) {
	return readPublicUser(ctx, a.pool, id)
}
