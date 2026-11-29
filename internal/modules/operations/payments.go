package operations

import (
	"context"
	"errors"
	"fmt"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/modules/cash"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/shared"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type paymentChange struct {
	response      any
	order, status string
	tables        []shared.Object
}

func (a *Service) createPayment(ctx context.Context, body shared.Object, routeID string, actorID string) (any, error) {
	var err error
	for _, key := range []string{"paymentMethodId", "cashSessionId", "billPartId"} {
		if key == "billPartId" && body[key] == nil {
			continue
		}
		if _, err := uuid.Parse(shared.String(body[key])); err != nil {
			return nil, apperror.Bad(key + " must be a UUID")
		}
	}
	amount, err := shared.Money(body["amount"], false)
	if err != nil || !amount.IsPositive() {
		return nil, apperror.Bad("El monto debe ser mayor a cero")
	}
	var received, change any
	if body["receivedAmount"] != nil {
		n, err := shared.Money(body["receivedAmount"], false)
		if err != nil || n.LessThan(amount) {
			return nil, apperror.Bad("El efectivo recibido debe ser mayor o igual al monto aplicado")
		}
		received, change = n.String(), n.Sub(amount).String()
	}
	part := shared.String(body["billPartId"])
	if part != "" && body["productSelection"] != nil {
		return nil, apperror.Bad("Elige una parte existente o una selección nueva")
	}
	actor, order, session := actorID, routeID, shared.String(body["cashSessionId"])
	result, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (paymentChange, error) {
		out := paymentChange{order: order}
		if err := cash.LockSession(ctx, tx, session); err != nil {
			return out, err
		}
		o, err := lockOrder(ctx, tx, order)
		if err != nil {
			return out, err
		}
		if err = paymentReady(ctx, tx, o); err != nil {
			return out, err
		}
		var code string
		var active bool
		err = readPaymentMethod(ctx, tx, shared.String(body["paymentMethodId"]), &code, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, apperror.Missing("Metodo de pago no encontrado")
		}
		if err != nil {
			return out, err
		}
		if !active {
			return out, apperror.Conflict("El metodo de pago esta inactivo")
		}
		if code != "CASH" && received != nil {
			return out, apperror.Bad("El efectivo recibido solo corresponde a pagos en efectivo")
		}
		var totalRaw, paidRaw string
		var parts bool
		err = readOrderPaymentBalances(ctx, tx, order, &totalRaw, &paidRaw, &parts)
		if err != nil {
			return out, err
		}
		total, paid := decimal.RequireFromString(totalRaw), decimal.RequireFromString(paidRaw)
		pending := total.Sub(paid)
		if amount.GreaterThan(pending) {
			return out, apperror.Bad("El monto excede el saldo pendiente de " + pending.StringFixed(2))
		}
		if parts && part == "" && body["productSelection"] == nil {
			return out, apperror.Conflict("Selecciona una parte para cobrar este pedido")
		}
		if part != "" {
			var raw string
			err = readBillPartBalance(ctx, tx, part, order, &raw)
			if errors.Is(err, pgx.ErrNoRows) {
				return out, apperror.Missing("Parte no encontrada en este pedido")
			}
			if err != nil {
				return out, err
			}
			if amount.GreaterThan(decimal.RequireFromString(raw)) {
				return out, apperror.Bad("El monto supera el saldo de la parte")
			}
		}
		if raw := body["productSelection"]; raw != nil {
			selection, ok := raw.(map[string]any)
			if !ok {
				return out, apperror.Bad("Selección inválida")
			}
			var partTotal decimal.Decimal
			part, partTotal, err = allocatePart(ctx, tx, o, selection, actor)
			if err != nil {
				return out, err
			}
			expected, err := shared.Money(selection["expectedTotal"], false)
			if err != nil || !expected.Equal(partTotal) {
				return out, apperror.Conflict("Cambió el total de la selección. Actualiza la cuenta y revisa el importe")
			}
			if amount.GreaterThan(partTotal) {
				return out, apperror.Bad("El monto supera el total de la selección")
			}
		}
		var payment string
		err = insertPayment(ctx, tx, order, shared.String(body["paymentMethodId"]), amount.String(), received, change, body["reference"], body["notes"], actor, part, pending.Sub(amount).String(), session, &payment)
		if err != nil {
			return out, err
		}
		if code == "CASH" {
			if _, err = insertSaleMovement(ctx, tx, session, amount.String(), fmt.Sprintf("Pago en efectivo del pedido #%d", o.Number), payment, actor); err != nil {
				return out, err
			}
		}
		out.status = o.Status
		if amount.Equal(pending) {
			if _, err = markOrderPaid(ctx, tx, order, actor); err != nil {
				return out, err
			}
			out.tables, err = releaseOrderTables(ctx, tx, order)
			if err != nil {
				return out, err
			}
			out.status = "PAID"
		}
		if err = postgres.RecordAudit(ctx, tx, "PAYMENT", "Payment", payment, actor, fmt.Sprintf("Pago de %s en pedido #%d", amount.StringFixed(2), o.Number)); err != nil {
			return out, err
		}
		out.response, err = readPayment(ctx, tx, payment)
		return out, err
	})
	if err != nil {
		return nil, err
	}
	a.emitPayment(result)
	return result.response, nil
}

func (a *Service) emitPayment(result paymentChange) {
	a.events.Emit("order.status.changed", shared.Object{"orderId": result.order, "status": result.status}, auth.Operators)
	for _, table := range result.tables {
		a.events.Emit("table.status.changed", table, auth.Operators)
	}
}

func (a *Service) cancelPayment(ctx context.Context, body shared.Object, routeID string, actorID string) (any, error) {
	var err error
	reason := shared.Trim(body["reason"])
	if reason == "" || len(reason) > 500 {
		return nil, apperror.Bad("reason inválido")
	}
	id, actor := routeID, actorID
	result, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (paymentChange, error) {
		out := paymentChange{}
		var session, part *string
		var state, amount string
		err := readPaymentLinks(ctx, tx, id, &out.order, &session, &part)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, apperror.Missing("Pago no encontrado")
		}
		if err != nil {
			return out, err
		}
		if session != nil {
			if err = cash.LockSession(ctx, tx, *session); err != nil {
				return out, err
			}
		}
		o, err := lockOrder(ctx, tx, out.order)
		if err != nil {
			return out, err
		}
		err = lockPaymentState(ctx, tx, id, &state, &amount)
		if err != nil {
			return out, err
		}
		if state != "COMPLETED" {
			return out, apperror.Conflict("El pago ya no puede cancelarse")
		}
		out.status = o.Status
		if o.Status == "PAID" {
			tables, err := lockTablesForPaymentCancellation(ctx, tx, o.ID)
			if err != nil {
				return out, err
			}
			for _, table := range tables {
				if !table.Available {
					return out, apperror.Conflict("No se puede reabrir el pedido: una mesa ya no está disponible")
				}
				out.tables = append(out.tables, shared.Object{"tableId": table.ID, "status": "OCCUPIED", "orderId": o.ID})
			}
			var occupied bool
			err = orderTablesReassigned(ctx, tx, o.ID, &occupied)
			if err != nil {
				return out, err
			}
			if occupied {
				return out, apperror.Conflict("No se puede reabrir el pedido: una mesa ya no está disponible")
			}
			if _, err = reopenPaidOrder(ctx, tx, o.ID); err != nil {
				return out, err
			}
			if _, err = restoreOrderTables(ctx, tx, o.ID); err != nil {
				return out, err
			}
			out.status = "SENT"
		}
		if _, err = cancelPaymentRecord(ctx, tx, id); err != nil {
			return out, err
		}
		var partKey string
		if part != nil {
			partKey = "part:" + *part + ":%"
		}
		if _, err = cancelPaymentDocuments(ctx, tx, o.ID, "payment:"+id, partKey); err != nil {
			return out, err
		}
		if _, err = reverseCashMovement(ctx, tx, id, "Pago cancelado: "+reason, actor); err != nil {
			return out, err
		}
		if err = postgres.RecordAudit(ctx, tx, "CANCEL", "Payment", id, actor, fmt.Sprintf("Pago de %s cancelado en pedido #%d: %s", amount, o.Number, reason)); err != nil {
			return out, err
		}
		out.response, err = readPayment(ctx, tx, id)
		return out, err
	})
	if err != nil {
		return nil, err
	}
	a.emitPayment(result)
	return result.response, nil
}

func allocatePart(ctx context.Context, tx pgx.Tx, o orderState, body shared.Object, actor string) (string, decimal.Decimal, error) {
	zero := decimal.Zero
	if err := paymentReady(ctx, tx, o); err != nil {
		return "", zero, err
	}
	if name := shared.Trim(body["name"]); len(name) > 80 {
		return "", zero, apperror.Bad("name supera 80 caracteres")
	}
	list, ok := body["items"].([]any)
	if !ok || len(list) == 0 || len(list) > 100 {
		return "", zero, apperror.Bad("items debe contener de 1 a 100 líneas")
	}
	var cannot bool
	if err := hasUnassignedPayments(ctx, tx, o.ID, &cannot); err != nil {
		return "", zero, err
	}
	if cannot {
		return "", zero, apperror.Conflict("Anula los pagos generales antes de dividir la cuenta")
	}
	type allocation struct {
		item     string
		quantity int
		amount   decimal.Decimal
	}
	var allocations []allocation
	seen := map[string]bool{}
	total := zero
	for _, raw := range list {
		line, ok := raw.(map[string]any)
		if !ok {
			return "", zero, apperror.Bad("Línea inválida")
		}
		item := shared.String(line["orderItemId"])
		quantity := intValue(line["quantity"], 0)
		parsed, err := uuid.Parse(item)
		if err != nil || quantity < 1 || seen[parsed.String()] {
			return "", zero, apperror.Bad("Línea de cuenta inválida o repetida")
		}
		seen[parsed.String()] = true
		var remaining int
		var rawAmount string
		err = readUnassignedItem(ctx, tx, o.ID, item, &remaining, &rawAmount)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && quantity > remaining {
			return "", zero, apperror.Conflict("La cantidad supera el saldo del producto")
		}
		if err != nil {
			return "", zero, err
		}
		share := decimal.RequireFromString(rawAmount).Mul(decimal.NewFromInt(int64(quantity))).DivRound(decimal.NewFromInt(int64(remaining)), 2)
		if share.IsNegative() {
			return "", zero, apperror.Bad("El monto de una línea no puede ser negativo")
		}
		total = total.Add(share)
		allocations = append(allocations, allocation{item, quantity, share})
	}
	var id string
	if err := insertBillPart(ctx, tx, o.ID, shared.Trim(body["name"]), total.String(), &id); err != nil {
		return "", zero, err
	}
	for _, line := range allocations {
		if _, err := insertBillPartItem(ctx, tx, id, line.item, line.quantity, line.amount.String()); err != nil {
			return "", zero, err
		}
	}
	return id, total, postgres.RecordAudit(ctx, tx, "CREATE", "BillPart", id, actor, "División de cuenta")
}

func (a *Service) saveBillPart(ctx context.Context, body shared.Object, routeID string, actorID string) (any, error) {
	id := routeID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		o, err := lockOrder(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if _, _, err = allocatePart(ctx, tx, o, body, actorID); err != nil {
			return nil, err
		}
		return billParts(ctx, tx, id)
	})
}

func (a *Service) deleteBillPart(ctx context.Context, routeID string, routePartID string, actorID string) (any, error) {
	id, part := routeID, routePartID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		o, err := lockOrder(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if err = paymentReady(ctx, tx, o); err != nil {
			return nil, err
		}
		var linked bool
		if err = billPartHasPayments(ctx, tx, part, &linked); err != nil {
			return nil, err
		}
		if linked {
			return nil, apperror.Conflict("No se puede liberar una parte con pagos vigentes")
		}
		tag, err := removeBillPart(ctx, tx, part, id)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, apperror.Missing("Parte no encontrada en este pedido")
		}
		if err = postgres.RecordAudit(ctx, tx, "DELETE", "BillPart", part, actorID, "Parte liberada"); err != nil {
			return nil, err
		}
		return billParts(ctx, tx, id)
	})
}

func paymentReady(ctx context.Context, q postgres.Querier, o orderState) error {
	if o.Status == "PAID" {
		return apperror.Conflict("El pedido ya esta pagado")
	}
	if o.Status != "SENT" {
		return apperror.Conflict("El pedido no esta listo para recibir pagos")
	}
	var pending bool
	err := hasDraftOrderItems(ctx, q, o.ID, &pending)
	if err == nil && pending {
		return apperror.Conflict("Envía los productos nuevos a producción antes de cobrar o dividir la cuenta")
	}
	return err
}
