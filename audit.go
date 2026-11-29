package main

import (
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

const auditUser = `jsonb_build_object('user',(SELECT ` + userBrief + ` FROM users u WHERE u.id=l."userId"))`

func (a *application) auditRoutes(r fiber.Router) {
	route(r, "GET", "/audit-logs", 200, a.auditList, a.auth(managers))
	route(r, "GET", "/audit-logs/:id", 200, func(c fiber.Ctx) (any, error) {
		v, err := readJSON(c.Context(), a.pool, `SELECT to_jsonb(l)||`+auditUser+` FROM audit_logs l WHERE l.id=$1`, c.Params("id"))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, missing("Registro de auditoría no encontrado")
		}
		return v, err
	}, a.auth(managers))
}
func (a *application) auditList(c fiber.Ctx) (any, error) {
	limit, err := queryInt(c, "limit", 30, 1, 100)
	if err != nil {
		return nil, err
	}
	offset, err := queryInt(c, "offset", 0, 0, 100000)
	if err != nil {
		return nil, err
	}
	from, to := c.Query("from"), c.Query("to")
	aTime, fromErr := auditDate(from)
	bTime, toErr := auditDate(to)
	if fromErr != nil || toErr != nil || (aTime != nil && bTime != nil && !aTime.Before(*bTime)) {
		return nil, bad("El rango requiere fechas válidas y from anterior a to")
	}
	return readJSON(c.Context(), a.pool, `WITH matching AS (
 SELECT l.id,l."createdAt",to_jsonb(l)-'oldData'-'newData'-'ipAddress'-'userAgent'||`+auditUser+` AS log
 FROM audit_logs l WHERE ($1='' OR l.action::text=$1) AND ($2='' OR l."userId"=nullif($2,'')::uuid)
 AND ($3='' OR l.entity=$3) AND ($4='' OR l."entityId"=$4)
 AND ($5::timestamp IS NULL OR l."createdAt">=$5) AND ($6::timestamp IS NULL OR l."createdAt"<$6)
 ), page AS (SELECT * FROM matching ORDER BY "createdAt" DESC,id DESC LIMIT $7 OFFSET $8)
 SELECT jsonb_build_object('items',coalesce((SELECT jsonb_agg(log ORDER BY "createdAt" DESC,id DESC) FROM page),'[]'::jsonb),
 'total',(SELECT count(*) FROM matching),'limit',$7::int,'offset',$8::int)`, c.Query("action"), c.Query("userId"), c.Query("entity"), c.Query("entityId"), aTime, bTime, limit, offset)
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
