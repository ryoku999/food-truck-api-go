package cash

import (
	"context"
	"errors"
	"strings"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func readCashRegisters(ctx context.Context, q postgres.Querier, active *bool, search string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadCashRegisters(ctx, db.ReadCashRegistersParams{ArgActive: postgres.OptionalBool(active), ArgSearch: search}))
}

func lockCashRegister(ctx context.Context, q postgres.Querier, id string, locked *string) error {
	row, err := db.New(q).LockCashRegister(ctx, id)
	if err != nil {
		return err
	}
	*locked = row
	return nil
}

func hasOpenCashRegisterSession(ctx context.Context, q postgres.Querier, id string, open *bool) error {
	row, err := db.New(q).HasOpenCashRegisterSession(ctx, id)
	if err != nil {
		return err
	}
	*open = row
	return nil
}

func writeCashRegister(ctx context.Context, q postgres.Querier, id string, b shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "cash_registers", id, b, true)
}

func readCashRegister(ctx context.Context, q postgres.Querier, saved string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadCashRegister(ctx, saved))
}

func readCashSession(ctx context.Context, q postgres.Querier, id string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadCashSession(ctx, id))
}

func findOpenCashSession(ctx context.Context, q postgres.Querier, id string) (any, error) {
	return postgres.JSONResult(db.New(q).FindOpenCashSession(ctx, id))
}

func lockCashSessionStatus(ctx context.Context, q postgres.Querier, id string, status *string) error {
	row, err := db.New(q).LockCashSessionStatus(ctx, id)
	if err != nil {
		return err
	}
	*status = string(row)
	return nil
}

func lockCashRegisterDetails(ctx context.Context, q postgres.Querier, register string, name *string, active *bool) error {
	row, err := db.New(q).LockCashRegisterDetails(ctx, register)
	if err != nil {
		return err
	}
	*name = row.Name
	*active = row.Active
	return nil
}

func insertCashSession(ctx context.Context, q postgres.Querier, registerID string, amount string, actorID string, notes any, sessionID *string) error {
	var sessionNotes pgtype.Text
	if err := sessionNotes.Scan(notes); err != nil {
		return err
	}
	id, err := db.New(q).InsertCashSession(ctx, db.InsertCashSessionParams{RegisterID: registerID, Amount: amount, ActorID: actorID, SessionNotes: sessionNotes})
	if err != nil {
		return err
	}
	*sessionID = id
	return nil
}

func insertOpeningMovement(ctx context.Context, q postgres.Querier, session string, amount string, actor string) (pgconn.CommandTag, error) {
	return db.New(q).InsertOpeningMovement(ctx, db.InsertOpeningMovementParams{ArgSession: session, ArgAmount: amount, ArgActor: actor})
}

func insertCashMovement(ctx context.Context, q postgres.Querier, sessionID string, kind string, amount string, description string, actorID string, movementID *string) error {
	row, err := db.New(q).InsertCashMovement(ctx, db.InsertCashMovementParams{ArgSessionID: sessionID, ArgKind: db.CashMovementType(kind), ArgAmount: amount, ArgDescription: pgtype.Text{String: description, Valid: true}, ArgActorID: actorID})
	if err != nil {
		return err
	}
	*movementID = row
	return nil
}

func readCashMovement(ctx context.Context, q postgres.Querier, movement string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadCashMovement(ctx, movement))
}

func readCashClosingBalance(ctx context.Context, q postgres.Querier, id string, raw *string, name *string) error {
	row, err := db.New(q).ReadCashClosingBalance(ctx, id)
	if err != nil {
		return err
	}
	*raw = row.Column1
	*name = row.Name
	return nil
}

func markCashSessionClosed(ctx context.Context, q postgres.Querier, id string, expected string, actual string, diff string, actor string, notes any) (pgconn.CommandTag, error) {
	var sessionNotes pgtype.Text
	if err := sessionNotes.Scan(notes); err != nil {
		return pgconn.CommandTag{}, err
	}
	return db.New(q).MarkCashSessionClosed(ctx, db.MarkCashSessionClosedParams{SessionID: id, Expected: expected, Actual: actual, Diff: diff, ActorID: actor, SessionNotes: sessionNotes})
}

const registerView = `to_jsonb(r)||jsonb_build_object('sessionCount',(SELECT count(*) FROM cash_register_sessions WHERE "cashRegisterId"=r.id),
 'currentSession',(SELECT jsonb_build_object('id',s.id,'openedAt',s."openedAt",'openedBy',` + postgres.UserBrief + `) FROM cash_register_sessions s
 JOIN users u ON u.id=s."openedById" WHERE s."cashRegisterId"=r.id AND s.status='OPEN' ORDER BY s."openedAt" DESC LIMIT 1))`

const movementView = `to_jsonb(cm)-'userId'||jsonb_build_object('amount',trim_scale(cm.amount)::text,
 'user',(SELECT ` + postgres.UserBrief + ` FROM users u WHERE u.id=cm."userId"))`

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
 'openedBy',(SELECT ` + postgres.UserBrief + ` FROM users u WHERE u.id=s."openedById"),
 'closedBy',(SELECT ` + postgres.UserBrief + ` FROM users u WHERE u.id=s."closedById"),
 'liveExpectedAmount',trim_scale(` + liveCash + `)::text,'collections',` + collectionsView + `,
 'summary',(SELECT jsonb_object_agg(k,trim_scale(coalesce((SELECT sum(cm.amount) FROM cash_movements cm WHERE cm."cashSessionId"=s.id AND cm.type=k),0))::text)
 FROM unnest(enum_range(NULL::"CashMovementType")) k),
 'movements',coalesce((SELECT jsonb_agg(` + movementView + ` ORDER BY cm."createdAt" DESC,cm.id) FROM cash_movements cm WHERE cm."cashSessionId"=s.id),'[]'::jsonb))`

func (a *Service) listCashRegisters(ctx context.Context, params query.Values) (any, error) {
	active, err := params.Bool("active")
	if err != nil {
		return nil, err
	}
	return readCashRegisters(ctx, a.pool, active, strings.TrimSpace(params.Get("search")))
}

const cashRead = `SELECT ` + cashView + ` FROM cash_register_sessions s JOIN cash_registers r ON r.id=s."cashRegisterId"`

func getCash(ctx context.Context, q postgres.Querier, id string) (any, error) {
	result, err := readCashSession(ctx, q, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.Missing("Sesion de caja no encontrada")
	}
	return result, err
}

func (a *Service) currentCash(ctx context.Context, cashRegisterId string) (any, error) {
	id := cashRegisterId
	if _, err := uuid.Parse(id); err != nil {
		return nil, apperror.Bad("cashRegisterId must be a UUID")
	}
	v, err := findOpenCashSession(ctx, a.pool, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.Missing("No existe una sesion abierta para esta caja")
	}
	return v, err
}

func LockSession(ctx context.Context, q postgres.Querier, id string) error {
	var status string
	err := lockCashSessionStatus(ctx, q, id, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperror.Missing("Sesion de caja no encontrada")
	}
	if err == nil && status != "OPEN" {
		return apperror.Conflict("La sesion de caja esta cerrada")
	}
	return err
}
