package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

const registerView = `to_jsonb(r)||jsonb_build_object('sessionCount',(SELECT count(*) FROM cash_register_sessions WHERE "cashRegisterId"=r.id),
 'currentSession',(SELECT jsonb_build_object('id',s.id,'openedAt',s."openedAt",'openedBy',` + userBrief + `) FROM cash_register_sessions s
 JOIN users u ON u.id=s."openedById" WHERE s."cashRegisterId"=r.id AND s.status='OPEN' ORDER BY s."openedAt" DESC LIMIT 1))`
const movementView = `to_jsonb(cm)-'userId'||jsonb_build_object('amount',trim_scale(cm.amount)::text,
 'user',(SELECT ` + userBrief + ` FROM users u WHERE u.id=cm."userId"))`
const liveCash = `s."openingAmount"+coalesce((SELECT sum(CASE WHEN cm.type IN ('EXPENSE','WITHDRAWAL') THEN -cm.amount ELSE cm.amount END)
 FROM cash_movements cm WHERE cm."cashSessionId"=s.id AND cm.type<>'OPENING'),0)`
const collectionsView = `(SELECT jsonb_build_object(
 'total',coalesce(sum(p.amount) FILTER(WHERE p.status='COMPLETED'),0)::numeric(14,2)::text,
 'cash',coalesce(sum(p.amount) FILTER(WHERE p.status='COMPLETED' AND EXISTS(SELECT 1 FROM cash_movements m WHERE m."paymentId"=p.id)),0)::numeric(14,2)::text,
 'nonCash',coalesce(sum(p.amount) FILTER(WHERE p.status='COMPLETED' AND NOT EXISTS(SELECT 1 FROM cash_movements m WHERE m."paymentId"=p.id)),0)::numeric(14,2)::text,
 'cancelled',coalesce(sum(p.amount) FILTER(WHERE p.status='CANCELLED'),0)::numeric(14,2)::text,
 'refunded',coalesce(sum(p.amount) FILTER(WHERE p.status='REFUNDED'),0)::numeric(14,2)::text,
 'methods',coalesce((SELECT jsonb_agg(to_jsonb(methods) ORDER BY code) FROM (
  SELECT m.id,m.code,m.name,count(*) FILTER(WHERE p2.status='COMPLETED') AS count,
   coalesce(sum(p2.amount) FILTER(WHERE p2.status='COMPLETED'),0)::numeric(14,2)::text AS amount,
   coalesce(sum(p2.amount) FILTER(WHERE p2.status='CANCELLED'),0)::numeric(14,2)::text AS cancelled,
   coalesce(sum(p2.amount) FILTER(WHERE p2.status='REFUNDED'),0)::numeric(14,2)::text AS refunded
  FROM payments p2 JOIN payment_methods m ON m.id=p2."paymentMethodId" WHERE p2."cashSessionId"=s.id GROUP BY m.id
 ) methods),'[]'::jsonb))
 FROM payments p WHERE p."cashSessionId"=s.id)`
const cashView = `to_jsonb(s)-'openedById'-'closedById'||jsonb_build_object(
 'cashRegister',jsonb_build_object('id',r.id,'name',r.name,'active',r.active),
 'openingAmount',trim_scale(s."openingAmount")::text,'expectedAmount',trim_scale(s."expectedAmount")::text,
 'actualAmount',trim_scale(s."actualAmount")::text,'difference',trim_scale(s.difference)::text,
 'openedBy',(SELECT ` + userBrief + ` FROM users u WHERE u.id=s."openedById"),
 'closedBy',(SELECT ` + userBrief + ` FROM users u WHERE u.id=s."closedById"),
 'liveExpectedAmount',trim_scale(` + liveCash + `)::text,'collections',` + collectionsView + `,
 'summary',(SELECT jsonb_object_agg(k,trim_scale(coalesce((SELECT sum(cm.amount) FROM cash_movements cm WHERE cm."cashSessionId"=s.id AND cm.type=k),0))::text)
 FROM unnest(enum_range(NULL::"CashMovementType")) k),
 'movements',coalesce((SELECT jsonb_agg(` + movementView + ` ORDER BY cm."createdAt" DESC,cm.id) FROM cash_movements cm WHERE cm."cashSessionId"=s.id),'[]'::jsonb))`

func (a *application) cashRoutes(r fiber.Router) {
	route(r, "GET", "/cash-registers", 200, a.cashRegisters, a.auth(cashiers))
	route(r, "POST", "/cash-registers", 201, a.saveCashRegister, a.auth(managers))
	route(r, "PATCH", "/cash-registers/:id", 200, a.saveCashRegister, a.auth(managers))
	route(r, "POST", "/cash-sessions/open", 201, a.openCash, a.auth(cashiers))
	route(r, "GET", "/cash-sessions/current", 200, a.currentCash, a.auth(cashiers))
	route(r, "GET", "/cash-sessions/:id", 200, func(c fiber.Ctx) (any, error) { return getCash(c.Context(), a.pool, c.Params("id")) }, a.auth(cashiers))
	route(r, "POST", "/cash-sessions/:id/movements", 201, a.cashMovement, a.auth(cashiers))
	route(r, "POST", "/cash-sessions/:id/close", 201, a.closeCash, a.auth(cashiers))
}
func (a *application) cashRegisters(c fiber.Ctx) (any, error) {
	active, err := queryBool(c, "active")
	if err != nil {
		return nil, err
	}
	return readJSON(c.Context(), a.pool, `SELECT coalesce(jsonb_agg(`+registerView+` ORDER BY r.name,r.id),'[]'::jsonb)
  FROM cash_registers r WHERE ($1::boolean IS NULL OR r.active=$1) AND ($2='' OR strpos(lower(r.name),lower($2))>0)`, active, strings.TrimSpace(c.Query("search")))
}
func (a *application) saveCashRegister(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "name", "active")
	if err != nil {
		return nil, err
	}
	ctx, id := c.Context(), c.Params("id")
	required := ""
	if id == "" {
		required = "name"
	}
	if len(b) == 0 {
		return nil, bad("Debe enviar al menos un campo para actualizar")
	}
	if err = validateCatalog(b, required); err != nil {
		return nil, err
	}
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		if b["active"] == false && id != "" {
			var locked string
			if err := tx.QueryRow(ctx, `SELECT id::text FROM cash_registers WHERE id=$1 FOR UPDATE`, id).Scan(&locked); err != nil {
				return nil, err
			}
			var open bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM cash_register_sessions WHERE "cashRegisterId"=$1 AND status='OPEN')`, id).Scan(&open); err != nil {
				return nil, err
			}
			if open {
				return nil, conflict("La caja tiene una sesion abierta")
			}
		}
		saved, err := writeCatalog(ctx, tx, "cash_registers", id, b, true)
		if err != nil {
			return nil, err
		}
		return readJSON(ctx, tx, `SELECT `+registerView+` FROM cash_registers r WHERE r.id=$1`, saved)
	})
}

const cashRead = `SELECT ` + cashView + ` FROM cash_register_sessions s JOIN cash_registers r ON r.id=s."cashRegisterId"`

func getCash(ctx context.Context, q querier, id string) (any, error) {
	result, err := readJSON(ctx, q, cashRead+` WHERE s.id=$1`, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("Sesion de caja no encontrada")
	}
	return result, err
}
func (a *application) currentCash(c fiber.Ctx) (any, error) {
	id := c.Query("cashRegisterId")
	if _, err := uuid.Parse(id); err != nil {
		return nil, bad("cashRegisterId must be a UUID")
	}
	v, err := readJSON(c.Context(), a.pool, cashRead+` WHERE s."cashRegisterId"=$1 AND s.status='OPEN' ORDER BY s."openedAt" DESC LIMIT 1`, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("No existe una sesion abierta para esta caja")
	}
	return v, err
}
func lockCash(ctx context.Context, q querier, id string) error {
	var status string
	err := q.QueryRow(ctx, `SELECT status FROM cash_register_sessions WHERE id=$1 FOR UPDATE`, id).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return missing("Sesion de caja no encontrada")
	}
	if err == nil && status != "OPEN" {
		return conflict("La sesion de caja esta cerrada")
	}
	return err
}
func (a *application) openCash(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "cashRegisterId", "openingAmount", "notes")
	if err != nil {
		return nil, err
	}
	register := str(b["cashRegisterId"])
	if _, err = uuid.Parse(register); err != nil {
		return nil, bad("cashRegisterId must be a UUID")
	}
	amount, err := money(b["openingAmount"], false)
	if err != nil {
		return nil, err
	}
	ctx, actor := c.Context(), currentUser(c).ID
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		var name string
		var active, exists bool
		err := tx.QueryRow(ctx, `SELECT name,active FROM cash_registers WHERE id=$1 FOR UPDATE`, register).Scan(&name, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, missing("Caja no encontrada")
		}
		if err != nil {
			return nil, err
		}
		if !active {
			return nil, conflict("La caja esta inactiva")
		}
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM cash_register_sessions WHERE "cashRegisterId"=$1 AND status='OPEN')`, register).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			return nil, conflict("La caja ya tiene una sesion abierta")
		}
		var session string
		err = tx.QueryRow(ctx, `INSERT INTO cash_register_sessions ("cashRegisterId","openingAmount","openedById",notes)
   VALUES ($1,$2::text::numeric,$3,$4) RETURNING id::text`, register, amount.String(), actor, b["notes"]).Scan(&session)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO cash_movements ("cashSessionId",type,amount,description,"userId") VALUES ($1,'OPENING',$2::text::numeric,'Fondo inicial',$3)`, session, amount.String(), actor); err != nil {
			return nil, err
		}
		if err = audit(ctx, tx, "OPEN_CASH", "CashRegisterSession", session, actor, "Apertura de "+name+" con "+amount.StringFixed(2)); err != nil {
			return nil, err
		}
		return getCash(ctx, tx, session)
	})
}
func (a *application) cashMovement(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "type", "amount", "description")
	if err != nil {
		return nil, err
	}
	kind, reason := str(b["type"]), trim(b["description"])
	if !has([]string{"INCOME", "EXPENSE", "WITHDRAWAL", "ADJUSTMENT"}, kind) || !validReason(reason) {
		return nil, bad("Tipo o descripción de movimiento inválidos")
	}
	amount, err := money(b["amount"], kind == "ADJUSTMENT")
	if err != nil {
		return nil, err
	}
	if amount.IsZero() {
		return nil, bad("El ajuste no puede ser cero")
	}
	ctx, id, actor := c.Context(), c.Params("id"), currentUser(c).ID
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		if err := lockCash(ctx, tx, id); err != nil {
			return nil, err
		}
		var movement string
		if err := tx.QueryRow(ctx, `INSERT INTO cash_movements ("cashSessionId",type,amount,description,"userId") VALUES ($1,$2,$3::text::numeric,$4,$5) RETURNING id::text`,
			id, kind, amount.String(), reason, actor).Scan(&movement); err != nil {
			return nil, err
		}
		if err := audit(ctx, tx, "CREATE", "CashMovement", movement, actor, fmt.Sprintf("%s de %s: %s", kind, amount.StringFixed(2), reason)); err != nil {
			return nil, err
		}
		return readJSON(ctx, tx, `SELECT `+movementView+` FROM cash_movements cm WHERE cm.id=$1`, movement)
	})
}
func (a *application) closeCash(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "actualAmount", "notes")
	if err != nil {
		return nil, err
	}
	actual, err := money(b["actualAmount"], false)
	if err != nil {
		return nil, err
	}
	ctx, id, actor := c.Context(), c.Params("id"), currentUser(c).ID
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		if err := lockCash(ctx, tx, id); err != nil {
			return nil, err
		}
		var raw, name string
		if err := tx.QueryRow(ctx, `SELECT (`+liveCash+`)::text,r.name FROM cash_register_sessions s JOIN cash_registers r ON r.id=s."cashRegisterId" WHERE s.id=$1`, id).Scan(&raw, &name); err != nil {
			return nil, err
		}
		expected := decimal.RequireFromString(raw)
		diff := actual.Sub(expected)
		if _, err := tx.Exec(ctx, `UPDATE cash_register_sessions SET status='CLOSED',"expectedAmount"=$2::text::numeric,"actualAmount"=$3::text::numeric,difference=$4::text::numeric,
   "closedById"=$5,"closedAt"=CURRENT_TIMESTAMP,"updatedAt"=CURRENT_TIMESTAMP,notes=coalesce($6,notes) WHERE id=$1`,
			id, expected.String(), actual.String(), diff.String(), actor, b["notes"]); err != nil {
			return nil, err
		}
		if err := audit(ctx, tx, "CLOSE_CASH", "CashRegisterSession", id, actor, fmt.Sprintf("Cierre de %s: esperado %s, contado %s, diferencia %s", name, expected.StringFixed(2), actual.StringFixed(2), diff.StringFixed(2))); err != nil {
			return nil, err
		}
		return getCash(ctx, tx, id)
	})
}
