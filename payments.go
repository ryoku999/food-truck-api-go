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

const paymentView = `to_jsonb(p)-'paymentMethodId'-'userId'||jsonb_build_object(
 'orderNumber',o.number,'orderStatus',o.status,'amount',trim_scale(p.amount)::text,
 'receivedAmount',trim_scale(p."receivedAmount")::text,'changeAmount',trim_scale(p."changeAmount")::text,
 'pendingAfter',trim_scale(p."pendingAfter")::text,
 'paymentMethod',jsonb_build_object('id',m.id,'code',m.code,'name',m.name),
 'user',(SELECT ` + userBrief + ` FROM users u WHERE u.id=p."userId"),
 'cashMovement',(SELECT to_jsonb(cm)-'paymentId'-'userId'-'createdAt'||jsonb_build_object('amount',trim_scale(cm.amount)::text)
 FROM cash_movements cm WHERE cm."paymentId"=p.id))`
const paymentJoin = ` FROM payments p JOIN payment_methods m ON m.id=p."paymentMethodId" JOIN orders o ON o.id=p."orderId"`

func (a *application) paymentRoutes(r fiber.Router) {
	route(r, "GET", "/orders/:id/payments", 200, a.payments, a.auth(cashiers))
	route(r, "POST", "/orders/:id/payments", 201, a.createPayment, a.auth(cashiers))
	route(r, "POST", "/payments/:id/cancel", 201, a.cancelPayment, a.auth(managers))
	route(r, "GET", "/orders/:id/bill-parts", 200, func(c fiber.Ctx) (any, error) { return billParts(c.Context(), a.pool, c.Params("id")) }, a.auth(cashiers))
	route(r, "POST", "/orders/:id/bill-parts", 201, a.saveBillPart, a.auth(cashiers))
	route(r, "DELETE", "/orders/:id/bill-parts/:partId", 200, a.deleteBillPart, a.auth(cashiers))
	a.cashRoutes(r)
}

func (a *application) payments(c fiber.Ctx) (any, error) {
	return readJSON(c.Context(), a.pool, `SELECT jsonb_build_object('items',
 coalesce((SELECT jsonb_agg(`+paymentView+` ORDER BY p."paidAt" DESC,p.id)`+paymentJoin+` WHERE p."orderId"=ord.id),'[]'::jsonb),
 'summary',jsonb_build_object('orderTotal',trim_scale(ord.total)::text,'paid',trim_scale(s.paid)::text,'pending',trim_scale(ord.total-s.paid)::text))
 FROM orders ord CROSS JOIN LATERAL(SELECT coalesce(sum(amount),0) AS paid FROM payments WHERE "orderId"=ord.id AND status='COMPLETED') s WHERE ord.id=$1`, c.Params("id"))
}
func readPayment(ctx context.Context, q querier, id string) (any, error) {
	return readJSON(ctx, q, `SELECT `+paymentView+paymentJoin+` WHERE p.id=$1`, id)
}
func paymentReady(ctx context.Context, q querier, o orderState) error {
	if o.Status == "PAID" {
		return conflict("El pedido ya esta pagado")
	}
	if o.Status != "SENT" {
		return conflict("El pedido no esta listo para recibir pagos")
	}
	var pending bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM order_items WHERE "orderId"=$1 AND status='DRAFT')`, o.ID).Scan(&pending)
	if err == nil && pending {
		return conflict("Envía los productos nuevos a producción antes de cobrar o dividir la cuenta")
	}
	return err
}

type paymentChange struct {
	response      any
	order, status string
	tables        []object
}

func (a *application) createPayment(c fiber.Ctx) (any, error) {
	body, err := requestBody(c, "paymentMethodId", "amount", "receivedAmount", "reference", "notes", "cashSessionId", "billPartId", "productSelection")
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"paymentMethodId", "cashSessionId", "billPartId"} {
		if key == "billPartId" && body[key] == nil {
			continue
		}
		if _, err := uuid.Parse(str(body[key])); err != nil {
			return nil, bad(key + " must be a UUID")
		}
	}
	amount, err := money(body["amount"], false)
	if err != nil || !amount.IsPositive() {
		return nil, bad("El monto debe ser mayor a cero")
	}
	var received, change any
	if body["receivedAmount"] != nil {
		n, err := money(body["receivedAmount"], false)
		if err != nil || n.LessThan(amount) {
			return nil, bad("El efectivo recibido debe ser mayor o igual al monto aplicado")
		}
		received, change = n.String(), n.Sub(amount).String()
	}
	part := str(body["billPartId"])
	if part != "" && body["productSelection"] != nil {
		return nil, bad("Elige una parte existente o una selección nueva")
	}
	ctx, actor, order, session := c.Context(), currentUser(c).ID, c.Params("id"), str(body["cashSessionId"])
	result, err := inTx(ctx, a, func(tx pgx.Tx) (paymentChange, error) {
		out := paymentChange{order: order}
		if err := lockCash(ctx, tx, session); err != nil {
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
		err = tx.QueryRow(ctx, `SELECT code,active FROM payment_methods WHERE id=$1`, body["paymentMethodId"]).Scan(&code, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, missing("Metodo de pago no encontrado")
		}
		if err != nil {
			return out, err
		}
		if !active {
			return out, conflict("El metodo de pago esta inactivo")
		}
		if code != "CASH" && received != nil {
			return out, bad("El efectivo recibido solo corresponde a pagos en efectivo")
		}
		var totalRaw, paidRaw string
		var parts bool
		err = tx.QueryRow(ctx, `SELECT o.total::text,(`+paidTotal+`)::text,EXISTS(SELECT 1 FROM bill_parts WHERE "orderId"=o.id) FROM orders o WHERE o.id=$1`, order).Scan(&totalRaw, &paidRaw, &parts)
		if err != nil {
			return out, err
		}
		total, paid := decimal.RequireFromString(totalRaw), decimal.RequireFromString(paidRaw)
		pending := total.Sub(paid)
		if amount.GreaterThan(pending) {
			return out, bad("El monto excede el saldo pendiente de " + pending.StringFixed(2))
		}
		if parts && part == "" && body["productSelection"] == nil {
			return out, conflict("Selecciona una parte para cobrar este pedido")
		}
		if part != "" {
			var raw string
			err = tx.QueryRow(ctx, `SELECT (b.total-coalesce((SELECT sum(p.amount) FROM payments p WHERE p."billPartId"=b.id AND status='COMPLETED'),0))::text
    FROM bill_parts b WHERE b.id=$1 AND b."orderId"=$2`, part, order).Scan(&raw)
			if errors.Is(err, pgx.ErrNoRows) {
				return out, missing("Parte no encontrada en este pedido")
			}
			if err != nil {
				return out, err
			}
			if amount.GreaterThan(decimal.RequireFromString(raw)) {
				return out, bad("El monto supera el saldo de la parte")
			}
		}
		if raw := body["productSelection"]; raw != nil {
			selection, ok := raw.(map[string]any)
			if !ok {
				return out, bad("Selección inválida")
			}
			var partTotal decimal.Decimal
			part, partTotal, err = allocatePart(ctx, tx, o, selection, actor)
			if err != nil {
				return out, err
			}
			expected, err := money(selection["expectedTotal"], false)
			if err != nil || !expected.Equal(partTotal) {
				return out, conflict("Cambió el total de la selección. Actualiza la cuenta y revisa el importe")
			}
			if amount.GreaterThan(partTotal) {
				return out, bad("El monto supera el total de la selección")
			}
		}
		var payment string
		err = tx.QueryRow(ctx, `INSERT INTO payments ("orderId","paymentMethodId",amount,"receivedAmount","changeAmount",reference,notes,"userId","billPartId","pendingAfter","cashSessionId")
   VALUES ($1,$2,$3::text::numeric,$4::text::numeric,$5::text::numeric,$6,$7,$8,NULLIF($9,'')::uuid,$10::text::numeric,$11) RETURNING id::text`,
			order, body["paymentMethodId"], amount.String(), received, change, body["reference"], body["notes"], actor, part, pending.Sub(amount).String(), session).Scan(&payment)
		if err != nil {
			return out, err
		}
		if code == "CASH" {
			if _, err = tx.Exec(ctx, `INSERT INTO cash_movements ("cashSessionId",type,amount,description,"paymentId","userId")
    VALUES ($1,'SALE',$2::text::numeric,$3,$4,$5)`, session, amount.String(), fmt.Sprintf("Pago en efectivo del pedido #%d", o.Number), payment, actor); err != nil {
				return out, err
			}
		}
		out.status = o.Status
		if amount.Equal(pending) {
			if _, err = tx.Exec(ctx, `UPDATE orders SET status='PAID',"paidAt"=CURRENT_TIMESTAMP,"closedAt"=CURRENT_TIMESTAMP,"closedById"=$2,"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`, order, actor); err != nil {
				return out, err
			}
			out.tables, err = releaseOrderTables(ctx, tx, order)
			if err != nil {
				return out, err
			}
			out.status = "PAID"
		}
		if err = audit(ctx, tx, "PAYMENT", "Payment", payment, actor, fmt.Sprintf("Pago de %s en pedido #%d", amount.StringFixed(2), o.Number)); err != nil {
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
func (a *application) emitPayment(result paymentChange) {
	a.emit("order.status.changed", object{"orderId": result.order, "status": result.status}, operators)
	for _, table := range result.tables {
		a.emit("table.status.changed", table, operators)
	}
}
func (a *application) cancelPayment(c fiber.Ctx) (any, error) {
	body, err := requestBody(c, "reason")
	if err != nil {
		return nil, err
	}
	reason := trim(body["reason"])
	if reason == "" || len(reason) > 500 {
		return nil, bad("reason inválido")
	}
	ctx, id, actor := c.Context(), c.Params("id"), currentUser(c).ID
	result, err := inTx(ctx, a, func(tx pgx.Tx) (paymentChange, error) {
		out := paymentChange{}
		var session, part *string
		var state, amount string
		err := tx.QueryRow(ctx, `SELECT "orderId"::text,"cashSessionId"::text,"billPartId"::text FROM payments WHERE id=$1`, id).Scan(&out.order, &session, &part)
		if errors.Is(err, pgx.ErrNoRows) {
			return out, missing("Pago no encontrado")
		}
		if err != nil {
			return out, err
		}
		if session != nil {
			if err = lockCash(ctx, tx, *session); err != nil {
				return out, err
			}
		}
		o, err := lockOrder(ctx, tx, out.order)
		if err != nil {
			return out, err
		}
		err = tx.QueryRow(ctx, `SELECT status,amount::text FROM payments WHERE id=$1 FOR UPDATE`, id).Scan(&state, &amount)
		if err != nil {
			return out, err
		}
		if state != "COMPLETED" {
			return out, conflict("El pago ya no puede cancelarse")
		}
		out.status = o.Status
		if o.Status == "PAID" {
			rows, err := tx.Query(ctx, `SELECT t.id::text,t.active AND t.status<>'DISABLED' FROM "tables" t JOIN order_tables l ON l."tableId"=t.id
    WHERE l."orderId"=$1 ORDER BY t.id FOR UPDATE OF t`, o.ID)
			if err != nil {
				return out, err
			}
			for rows.Next() {
				var table string
				var valid bool
				if err := rows.Scan(&table, &valid); err != nil {
					rows.Close()
					return out, err
				}
				if !valid {
					rows.Close()
					return out, conflict("No se puede reabrir el pedido: una mesa ya no está disponible")
				}
				out.tables = append(out.tables, object{"tableId": table, "status": "OCCUPIED", "orderId": o.ID})
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return out, err
			}
			var occupied bool
			err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM order_tables original JOIN order_tables other USING ("tableId")
    JOIN orders o ON o.id=other."orderId" WHERE original."orderId"=$1 AND o.id<>$1 AND o.status IN ('DRAFT','SENT'))`, o.ID).Scan(&occupied)
			if err != nil {
				return out, err
			}
			if occupied {
				return out, conflict("No se puede reabrir el pedido: una mesa ya no está disponible")
			}
			if _, err = tx.Exec(ctx, `UPDATE orders SET status='SENT',"paidAt"=NULL,"closedAt"=NULL,"closedById"=NULL,"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`, o.ID); err != nil {
				return out, err
			}
			if _, err = tx.Exec(ctx, `UPDATE "tables" t SET status='OCCUPIED',"updatedAt"=CURRENT_TIMESTAMP FROM order_tables l WHERE l."orderId"=$1 AND l."tableId"=t.id`, o.ID); err != nil {
				return out, err
			}
			out.status = "SENT"
		}
		if _, err = tx.Exec(ctx, `UPDATE payments SET status='CANCELLED',"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`, id); err != nil {
			return out, err
		}
		var partKey string
		if part != nil {
			partKey = "part:" + *part + ":%"
		}
		if _, err = tx.Exec(ctx, `UPDATE print_jobs SET status='CANCELLED',error='Pago anulado' WHERE "orderId"=$1 AND status IN ('PENDING','FAILED') AND
   (type='CUSTOMER_TICKET' OR "documentKey"=$2 OR "documentKey" LIKE $3)`, o.ID, "payment:"+id, partKey); err != nil {
			return out, err
		}
		if _, err = tx.Exec(ctx, `UPDATE cash_movements SET type='ADJUSTMENT',amount=0,description=$2,"userId"=$3 WHERE "paymentId"=$1`, id, "Pago cancelado: "+reason, actor); err != nil {
			return out, err
		}
		if err = audit(ctx, tx, "CANCEL", "Payment", id, actor, fmt.Sprintf("Pago de %s cancelado en pedido #%d: %s", amount, o.Number, reason)); err != nil {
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

const unassignedSQL = `WITH apportioned AS (
 SELECT i.*,CASE WHEN sum(i.subtotal) OVER ()=0 THEN 0 ELSE
 round(o.total*sum(i.subtotal) OVER (ORDER BY i."createdAt",i.id)/sum(i.subtotal) OVER (),2) END AS cumulative
 FROM order_items i JOIN orders o ON o.id=i."orderId" WHERE o.id=$1 AND i.status='SENT'
 ), unassigned AS (
 SELECT i.id,i."productNameSnapshot" AS name,i."variantNameSnapshot" AS variant,
 i.quantity-coalesce(a.quantity,0) AS quantity,i.cumulative-lag(i.cumulative,1,0) OVER (ORDER BY i."createdAt",i.id)-coalesce(a.amount,0) AS amount,i."createdAt"
 FROM apportioned i LEFT JOIN LATERAL(SELECT sum(quantity) AS quantity,sum(amount) AS amount FROM bill_part_items WHERE "orderItemId"=i.id) a ON true
 )`

func billParts(ctx context.Context, q querier, id string) (any, error) {
	return readJSON(ctx, q, unassignedSQL+`
 SELECT jsonb_build_object('canSplit',o.status='SENT' AND NOT EXISTS (SELECT 1 FROM payments p WHERE p."orderId"=o.id AND p.status='COMPLETED' AND p."billPartId" IS NULL),
 'unassignedAmount',cast(coalesce((SELECT sum(amount) FROM unassigned),0) AS numeric(10,2))::text,
 'available',coalesce((SELECT jsonb_agg(jsonb_build_object('id',id,'name',name,'variant',variant,
  'remainingQuantity',quantity,'remainingAmount',cast(amount AS numeric(10,2))::text) ORDER BY "createdAt",id) FROM unassigned WHERE quantity>0),'[]'::jsonb),
 'parts',coalesce((SELECT jsonb_agg(jsonb_build_object('id',b.id,'name',b.name,'total',b.total::text,'paid',paid.amount::numeric(10,2)::text,
  'pending',(b.total-paid.amount)::numeric(10,2)::text,'removable',paid.removable,
  'items',coalesce((SELECT jsonb_agg(to_jsonb(l)-'billPartId'||jsonb_build_object('amount',l.amount::text,'name',i."productNameSnapshot",'variant',i."variantNameSnapshot"))
   FROM bill_part_items l JOIN order_items i ON i.id=l."orderItemId" WHERE l."billPartId"=b.id),'[]'::jsonb)) ORDER BY b."createdAt",b.id)
  FROM bill_parts b CROSS JOIN LATERAL(SELECT coalesce(sum(amount) FILTER(WHERE status='COMPLETED'),0) AS amount,
   coalesce(bool_and(status='CANCELLED'),true) AS removable FROM payments WHERE "billPartId"=b.id) paid WHERE b."orderId"=o.id),'[]'::jsonb))
 FROM orders o WHERE o.id=$1`, id)
}

func allocatePart(ctx context.Context, tx pgx.Tx, o orderState, body object, actor string) (string, decimal.Decimal, error) {
	zero := decimal.Zero
	if err := paymentReady(ctx, tx, o); err != nil {
		return "", zero, err
	}
	if name := trim(body["name"]); len(name) > 80 {
		return "", zero, bad("name supera 80 caracteres")
	}
	list, ok := body["items"].([]any)
	if !ok || len(list) == 0 || len(list) > 100 {
		return "", zero, bad("items debe contener de 1 a 100 líneas")
	}
	var cannot bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM payments WHERE "orderId"=$1 AND status='COMPLETED' AND "billPartId" IS NULL)`, o.ID).Scan(&cannot); err != nil {
		return "", zero, err
	}
	if cannot {
		return "", zero, conflict("Anula los pagos generales antes de dividir la cuenta")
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
			return "", zero, bad("Línea inválida")
		}
		item := str(line["orderItemId"])
		quantity := intValue(line["quantity"], 0)
		parsed, err := uuid.Parse(item)
		if err != nil || quantity < 1 || seen[parsed.String()] {
			return "", zero, bad("Línea de cuenta inválida o repetida")
		}
		seen[parsed.String()] = true
		var remaining int
		var rawAmount string
		err = tx.QueryRow(ctx, unassignedSQL+` SELECT quantity,amount::text FROM unassigned WHERE id=$2`, o.ID, item).Scan(&remaining, &rawAmount)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && quantity > remaining {
			return "", zero, conflict("La cantidad supera el saldo del producto")
		}
		if err != nil {
			return "", zero, err
		}
		share := decimal.RequireFromString(rawAmount).Mul(decimal.NewFromInt(int64(quantity))).DivRound(decimal.NewFromInt(int64(remaining)), 2)
		if share.IsNegative() {
			return "", zero, bad("El monto de una línea no puede ser negativo")
		}
		total = total.Add(share)
		allocations = append(allocations, allocation{item, quantity, share})
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO bill_parts ("orderId",name,total)
  SELECT $1,coalesce(nullif($2,''),'Parte '||(count(*)+1)::text),$3::text::numeric FROM bill_parts WHERE "orderId"=$1 RETURNING id::text`, o.ID, trim(body["name"]), total.String()).Scan(&id); err != nil {
		return "", zero, err
	}
	for _, line := range allocations {
		if _, err := tx.Exec(ctx, `INSERT INTO bill_part_items ("billPartId","orderItemId",quantity,amount) VALUES ($1,$2,$3,$4::text::numeric)`, id, line.item, line.quantity, line.amount.String()); err != nil {
			return "", zero, err
		}
	}
	return id, total, audit(ctx, tx, "CREATE", "BillPart", id, actor, "División de cuenta")
}
func (a *application) saveBillPart(c fiber.Ctx) (any, error) {
	body, err := requestBody(c, "name", "items")
	if err != nil {
		return nil, err
	}
	ctx, id := c.Context(), c.Params("id")
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		o, err := lockOrder(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if _, _, err = allocatePart(ctx, tx, o, body, currentUser(c).ID); err != nil {
			return nil, err
		}
		return billParts(ctx, tx, id)
	})
}
func (a *application) deleteBillPart(c fiber.Ctx) (any, error) {
	ctx, id, part := c.Context(), c.Params("id"), c.Params("partId")
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		o, err := lockOrder(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if err = paymentReady(ctx, tx, o); err != nil {
			return nil, err
		}
		var linked bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM payments WHERE "billPartId"=$1 AND status<>'CANCELLED')`, part).Scan(&linked); err != nil {
			return nil, err
		}
		if linked {
			return nil, conflict("No se puede liberar una parte con pagos vigentes")
		}
		tag, err := tx.Exec(ctx, `DELETE FROM bill_parts WHERE id=$1 AND "orderId"=$2`, part, id)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, missing("Parte no encontrada en este pedido")
		}
		if err = audit(ctx, tx, "DELETE", "BillPart", part, currentUser(c).ID, "Parte liberada"); err != nil {
			return nil, err
		}
		return billParts(ctx, tx, id)
	})
}

func validReason(s string) bool { return strings.TrimSpace(s) != "" && len(s) <= 500 }
