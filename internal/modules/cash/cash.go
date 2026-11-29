package cash

import (
	"context"
	"errors"
	"fmt"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/shared"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func (a *Service) saveCashRegister(ctx context.Context, b shared.Object, routeID string) (any, error) {
	var err error
	id := routeID
	required := ""
	if id == "" {
		required = "name"
	}
	if len(b) == 0 {
		return nil, apperror.Bad("Debe enviar al menos un campo para actualizar")
	}
	if err = shared.ValidateFields(b, required); err != nil {
		return nil, err
	}
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		if b["active"] == false && id != "" {
			var locked string
			if err := lockCashRegister(ctx, tx, id, &locked); err != nil {
				return nil, err
			}
			var open bool
			if err := hasOpenCashRegisterSession(ctx, tx, id, &open); err != nil {
				return nil, err
			}
			if open {
				return nil, apperror.Conflict("La caja tiene una sesion abierta")
			}
		}
		saved, err := writeCashRegister(ctx, tx, id, b)
		if err != nil {
			return nil, err
		}
		return readCashRegister(ctx, tx, saved)
	})
}

func (a *Service) openCash(ctx context.Context, b shared.Object, actorID string) (any, error) {
	var err error
	register := shared.String(b["cashRegisterId"])
	if _, err = uuid.Parse(register); err != nil {
		return nil, apperror.Bad("cashRegisterId must be a UUID")
	}
	amount, err := shared.Money(b["openingAmount"], false)
	if err != nil {
		return nil, err
	}
	actor := actorID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		var name string
		var active, exists bool
		err := lockCashRegisterDetails(ctx, tx, register, &name, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperror.Missing("Caja no encontrada")
		}
		if err != nil {
			return nil, err
		}
		if !active {
			return nil, apperror.Conflict("La caja esta inactiva")
		}
		if err = hasOpenCashRegisterSession(ctx, tx, register, &exists); err != nil {
			return nil, err
		}
		if exists {
			return nil, apperror.Conflict("La caja ya tiene una sesion abierta")
		}
		var session string
		err = insertCashSession(ctx, tx, register, amount.String(), actor, b["notes"], &session)
		if err != nil {
			return nil, err
		}
		if _, err = insertOpeningMovement(ctx, tx, session, amount.String(), actor); err != nil {
			return nil, err
		}
		if err = postgres.RecordAudit(ctx, tx, "OPEN_CASH", "CashRegisterSession", session, actor, "Apertura de "+name+" con "+amount.StringFixed(2)); err != nil {
			return nil, err
		}
		return getCash(ctx, tx, session)
	})
}

func (a *Service) cashMovement(ctx context.Context, b shared.Object, routeID string, actorID string) (any, error) {
	kind, reason := shared.String(b["type"]), shared.Trim(b["description"])
	if !shared.Contains([]string{"INCOME", "EXPENSE", "WITHDRAWAL", "ADJUSTMENT"}, kind) || !shared.ValidReason(reason) {
		return nil, apperror.Bad("Tipo o descripción de movimiento inválidos")
	}
	amount, err := shared.Money(b["amount"], kind == "ADJUSTMENT")
	if err != nil {
		return nil, err
	}
	if amount.IsZero() {
		return nil, apperror.Bad("El ajuste no puede ser cero")
	}
	id, actor := routeID, actorID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		if err := LockSession(ctx, tx, id); err != nil {
			return nil, err
		}
		var movement string
		if err := insertCashMovement(ctx, tx, id, kind, amount.String(), reason, actor, &movement); err != nil {
			return nil, err
		}
		if err := postgres.RecordAudit(ctx, tx, "CREATE", "CashMovement", movement, actor, fmt.Sprintf("%s de %s: %s", kind, amount.StringFixed(2), reason)); err != nil {
			return nil, err
		}
		return readCashMovement(ctx, tx, movement)
	})
}

func (a *Service) closeCash(ctx context.Context, b shared.Object, routeID string, actorID string) (any, error) {
	actual, err := shared.Money(b["actualAmount"], false)
	if err != nil {
		return nil, err
	}
	id, actor := routeID, actorID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		if err := LockSession(ctx, tx, id); err != nil {
			return nil, err
		}
		var raw, name string
		if err := readCashClosingBalance(ctx, tx, id, &raw, &name); err != nil {
			return nil, err
		}
		expected := decimal.RequireFromString(raw)
		diff := actual.Sub(expected)
		if _, err := markCashSessionClosed(ctx, tx, id, expected.String(), actual.String(), diff.String(), actor, b["notes"]); err != nil {
			return nil, err
		}
		if err := postgres.RecordAudit(ctx, tx, "CLOSE_CASH", "CashRegisterSession", id, actor, fmt.Sprintf("Cierre de %s: esperado %s, contado %s, diferencia %s", name, expected.StringFixed(2), actual.StringFixed(2), diff.StringFixed(2))); err != nil {
			return nil, err
		}
		return getCash(ctx, tx, id)
	})
}
