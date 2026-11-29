package auth

import (
	"context"
	"time"

	"food-truck-api-go/internal/config"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"
	"food-truck-api-go/internal/shared"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func saveRefresh(ctx context.Context, tx pgx.Tx, id string, token string) error {
	userID, err := uuid.Parse(id)
	if err != nil {
		return err
	}
	return db.New(tx).CreateRefreshToken(ctx, db.CreateRefreshTokenParams{
		UserId: pgtype.UUID{Bytes: userID, Valid: true}, TokenHash: shared.HashToken(token),
		ExpiresAt: pgtype.Timestamp{Time: time.Now().UTC().Add(config.Duration(config.Get("JWT_REFRESH_EXPIRES_IN", "7d"))), Valid: true},
	})
}

func findUser(ctx context.Context, q postgres.Querier, id pgtype.UUID) (*User, error) {
	row, err := db.New(q).FindSessionUser(ctx, id)
	if err != nil {
		return nil, err
	}
	return toUser(row), nil
}

func findLoginUser(ctx context.Context, q postgres.Querier, username string) (*User, string, error) {
	row, err := db.New(q).FindLoginUser(ctx, username)
	if err != nil {
		return nil, "", err
	}
	user := toUser(db.FindSessionUserRow{ID: row.ID, Username: row.Username, Dni: row.Dni, FirstName: row.FirstName, LastName: row.LastName, UserRole: row.UserRole, Status: row.Status})
	return user, row.Password, nil
}

func toUser(row db.FindSessionUserRow) *User {
	user := &User{ID: row.ID, Username: row.Username, DNI: row.Dni, Role: string(row.UserRole), Status: string(row.Status)}
	if row.FirstName.Valid {
		user.FirstName = &row.FirstName.String
	}
	if row.LastName.Valid {
		user.LastName = &row.LastName.String
	}
	return user
}

func lockAdminUsers(ctx context.Context, q postgres.Querier) (pgconn.CommandTag, error) {
	return db.New(q).LockAdminUsers(ctx)
}

func insertInitialAdmin(ctx context.Context, q postgres.Querier, username string, dni string, passwordHash string, firstName string, userID *string) error {
	row, err := db.New(q).InsertInitialAdmin(ctx, db.InsertInitialAdminParams{ArgUsername: username, ArgDni: dni, ArgPasswordHash: passwordHash, ArgFirstName: firstName})
	if err != nil {
		return err
	}
	*userID = row
	return nil
}

type lockedRefreshToken struct {
	userID    pgtype.UUID
	expiresAt time.Time
}

func lockRefreshToken(ctx context.Context, q postgres.Querier, raw string) (lockedRefreshToken, error) {
	token, err := db.New(q).LockRefreshToken(ctx, shared.HashToken(raw))
	return lockedRefreshToken{userID: token.UserId, expiresAt: token.ExpiresAt.Time}, err
}

func consumeRefreshToken(ctx context.Context, q postgres.Querier, raw string) (pgtype.UUID, error) {
	return db.New(q).ConsumeRefreshToken(ctx, shared.HashToken(raw))
}

func purgeExpiredTokens(ctx context.Context, q postgres.Querier) error {
	return db.New(q).PurgeExpiredTokens(ctx)
}
