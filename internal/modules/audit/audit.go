package audit

import (
	"context"
	"errors"
	"time"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/query"

	"github.com/jackc/pgx/v5"
)

func (a *Service) listAudit(ctx context.Context, params query.Values) (any, error) {
	limit, err := params.Int("limit", 30, 1, 100)
	if err != nil {
		return nil, err
	}
	offset, err := params.Int("offset", 0, 0, 100000)
	if err != nil {
		return nil, err
	}
	from, to := params.Get("from"), params.Get("to")
	aTime, fromErr := auditDate(from)
	bTime, toErr := auditDate(to)
	if fromErr != nil || toErr != nil || (aTime != nil && bTime != nil && !aTime.Before(*bTime)) {
		return nil, apperror.Bad("El rango requiere fechas válidas y from anterior a to")
	}
	return readAuditPage(ctx, a.pool, params.Get("action"), params.Get("userId"), params.Get("entity"), params.Get("entityId"), aTime, bTime, limit, offset)
}

func auditDate(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	v, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		v, err = time.Parse("2006-01-02", raw)
	}
	utc := v.UTC()
	return &utc, err
}

func (a *Service) findAudit(ctx context.Context, id string) (any, error) {
	v, err := readAuditEntry(ctx, a.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.Missing("Registro de auditoría no encontrado")
	}
	return v, err
}
