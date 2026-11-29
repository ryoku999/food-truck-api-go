package audit

import (
	"context"
	"time"

	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"
)

const auditUser = `jsonb_build_object('user',(SELECT ` + postgres.UserBrief + ` FROM users u WHERE u.id=l."userId"))`

func readAuditPage(ctx context.Context, q postgres.Querier, action string, userID string, entity string, entityID string, from *time.Time, to *time.Time, limit int, offset int) (any, error) {
	return postgres.JSONResult(db.New(q).ReadAuditPage(ctx, db.ReadAuditPageParams{ArgLimit: int32(limit), ArgOffset: int32(offset), ArgAction: action, ArgUserID: userID, ArgEntity: entity, ArgEntityID: entityID, ArgFrom: postgres.OptionalTimestamp(from), ArgTo: postgres.OptionalTimestamp(to)}))
}

func readAuditEntry(ctx context.Context, q postgres.Querier, id string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadAuditEntry(ctx, id))
}
