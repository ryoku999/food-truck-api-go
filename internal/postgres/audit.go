package postgres

import (
	"context"

	"food-truck-api-go/internal/postgres/sqlc"
)

func RecordAudit(ctx context.Context, q Querier, action, entity, id, actor, description string) error {
	return db.New(q).RecordAudit(ctx, db.RecordAuditParams{Action: db.AuditAction(action), Entity: entity, EntityID: id, ActorID: actor, Details: description})
}
