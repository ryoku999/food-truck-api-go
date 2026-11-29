package postgres

import (
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func OptionalBool(value *bool) pgtype.Bool {
	if value == nil {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: *value, Valid: true}
}

func OptionalTimestamp(value *time.Time) pgtype.Timestamp {
	if value == nil {
		return pgtype.Timestamp{}
	}
	return pgtype.Timestamp{Time: *value, Valid: true}
}

func UUIDString(value pgtype.UUID) *string {
	if !value.Valid {
		return nil
	}
	id := value.String()
	return &id
}
