package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const userBrief = `jsonb_build_object('id',u.id,'username',u.username)`
const orderItemsJSON = `coalesce((SELECT jsonb_agg(to_jsonb(i)-'orderId'-'createdById'-'cancelledById'||jsonb_build_object(
 'unitPrice',trim_scale(i."unitPrice")::text,'modifiersPrice',trim_scale(i."modifiersPrice")::text,'subtotal',trim_scale(i.subtotal)::text,
 'roundNumber',CASE WHEN i."sentAt" IS NULL THEN NULL ELSE (SELECT count(DISTINCT ri."sentAt") FROM order_items ri WHERE ri."orderId"=o.id AND ri."sentAt"<=i."sentAt") END,
 'createdBy',(SELECT ` + userBrief + ` FROM users u WHERE u.id=i."createdById"),
 'cancelledBy',(SELECT ` + userBrief + ` FROM users u WHERE u.id=i."cancelledById"),
 'modifiers',coalesce((SELECT jsonb_agg(to_jsonb(m)-'orderItemId'-'createdAt'||jsonb_build_object('priceDelta',trim_scale(m."priceDelta")::text) ORDER BY m."createdAt",m.id) FROM order_item_modifiers m WHERE m."orderItemId"=i.id),'[]'::jsonb),
 'comboSelections',coalesce((SELECT jsonb_agg(to_jsonb(s)-'orderItemId'-'createdAt'||jsonb_build_object('additionalPrice',trim_scale(s."additionalPrice")::text) ORDER BY s."createdAt",s.id) FROM order_item_combo_selections s WHERE s."orderItemId"=i.id),'[]'::jsonb)
 ) ORDER BY i."createdAt",i.id) FROM order_items i WHERE i."orderId"=o.id),'[]'::jsonb)`
const orderView = `to_jsonb(o)-'createdById'-'closedById'||jsonb_build_object('subtotal',trim_scale(o.subtotal)::text,'discount',trim_scale(o.discount)::text,'total',trim_scale(o.total)::text,
 'createdBy',(SELECT ` + userBrief + ` FROM users u WHERE u.id=o."createdById"),
 'closedBy',(SELECT ` + userBrief + ` FROM users u WHERE u.id=o."closedById"),
 'tables',coalesce((SELECT jsonb_agg(jsonb_build_object('id',t.id,'number',t.number,'name',t.name,'joinedAt',ot."joinedAt",'diningArea',jsonb_build_object('id',da.id,'name',da.name)) ORDER BY ot."joinedAt",t.number)
 FROM order_tables ot JOIN "tables" t ON t.id=ot."tableId" JOIN dining_areas da ON da.id=t."diningAreaId" WHERE ot."orderId"=o.id),'[]'::jsonb),
 'items',` + orderItemsJSON + `)`
const paidTotal = `coalesce((SELECT sum(p.amount) FROM payments p WHERE p."orderId"=o.id AND p.status='COMPLETED'),0)`

func (a *application) orderRoutes(r fiber.Router) {
	route(r, "GET", "/orders", 200, a.orders, a.auth(operators))
	route(r, "GET", "/orders/:id", 200, func(c fiber.Ctx) (any, error) { return orderDetail(c.Context(), a.pool, c.Params("id")) }, a.auth(operators))
	route(r, "GET", "/orders/:id/summary", 200, a.orderSummary, a.auth(operators))
	route(r, "GET", "/orders/:id/command-print-jobs", 200, a.commandJobs, a.auth(operators))
	for _, s := range []struct {
		method, path, action, roles string
		status                      int
	}{
		{"POST", "/orders", "create", waiters, 201}, {"PATCH", "/orders/:id", "update", waiters, 200},
		{"POST", "/orders/:id/tables", "tables", operators, 201}, {"POST", "/orders/:id/send", "send", waiters, 201},
		{"POST", "/orders/:id/cancel", "cancel", operators, 201}, {"POST", "/orders/:id/items", "addItem", waiters, 201},
		{"PATCH", "/orders/:id/items/:itemId", "updateItem", waiters, 200},
		{"DELETE", "/orders/:id/items/:itemId", "removeItem", waiters, 200},
		{"POST", "/orders/:id/items/:itemId/cancel", "cancelItem", cashiers, 201},
	} {
		route(r, s.method, s.path, s.status, func(c fiber.Ctx) (any, error) { return a.changeOrder(c, s.action) }, a.auth(s.roles))
	}
}

func orderDetail(ctx context.Context, q querier, id string) (any, error) {
	v, err := readJSON(ctx, q, `SELECT `+orderView+` FROM orders o WHERE id=$1`, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("Pedido no encontrado")
	}
	return v, err
}
func (a *application) orders(c fiber.Ctx) (any, error) {
	page, size, order, err := pageData(c, "openedAt", "desc", "openedAt", "number", "total", "status")
	if err != nil {
		return nil, err
	}
	var f filters
	for _, k := range []string{"status", "type", "createdById"} {
		if v := c.Query(k); v != "" {
			f.add(v, `o.`+pgx.Identifier{k}.Sanitize()+`=$%d`)
		}
	}
	switch c.Query("view") {
	case "active":
		f.conditions = append(f.conditions, `o.status IN ('DRAFT','SENT')`)
	case "history":
		f.conditions = append(f.conditions, `o.status IN ('PAID','CANCELLED')`)
	case "":
	default:
		return nil, bad("view must be one of the following values: active, history")
	}
	if v := c.Query("search"); v != "" {
		f.add(v, `(strpos(lower(o."customerName"),lower($%[1]d))>0 OR strpos(o."customerPhone",$%[1]d)>0 OR o.number::text=$%[1]d)`)
	}
	if v := c.Query("tableId"); v != "" {
		f.add(v, `EXISTS(SELECT 1 FROM order_tables ot WHERE ot."orderId"=o.id AND ot."tableId"=$%d)`)
	}
	if v := c.Query("from"); v != "" {
		f.add(v, `o."openedAt">=$%d::timestamptz`)
	}
	if v := c.Query("to"); v != "" {
		f.add(v, `o."openedAt"<=$%d::timestamptz`)
	}
	ticket, err := queryInt(c, "ticketNumber", 0, 1, 2147483647)
	if err != nil {
		return nil, err
	}
	if ticket > 0 {
		f.add(ticket, `EXISTS(SELECT 1 FROM payment_ticket_numbers n LEFT JOIN bill_parts b ON split_part(n.key,':',1)='part' AND split_part(n.key,':',2)=b.id::text
  WHERE n.number=$%d AND (b."orderId"=o.id OR split_part(n.key,':',1)='order' AND split_part(n.key,':',2)=o.id::text))`)
	}
	return paginated(c.Context(), a.pool, f, page, size, `SELECT o.id,o.number,o.total,o.status,o."openedAt",`+orderView+` AS payload FROM orders o`, order)
}
func (a *application) orderSummary(c fiber.Ctx) (any, error) {
	return readJSON(c.Context(), a.pool, `SELECT jsonb_build_object('id',o.id,'number',o.number,'status',o.status,'subtotal',trim_scale(o.subtotal)::text,
 'total',trim_scale(o.total)::text,'discount',trim_scale(o.discount)::text,'paid',trim_scale(`+paidTotal+`)::text,'pending',trim_scale(o.total-`+paidTotal+`)::text,
 'itemCount',(SELECT count(*) FROM order_items i WHERE i."orderId"=o.id),
 'cancelledItemCount',(SELECT count(*) FROM order_items i WHERE i."orderId"=o.id AND i.status='CANCELLED')) FROM orders o WHERE o.id=$1`, c.Params("id"))
}
func (a *application) commandJobs(c fiber.Ctx) (any, error) {
	u := currentUser(c)
	return readJSON(c.Context(), a.pool, `SELECT coalesce((SELECT jsonb_agg(jsonb_build_object('id',j.id,'type',j.type,'status',j.status,'roundNumber',j.payload->'roundNumber') ORDER BY j."createdAt" DESC,j.id DESC)
 FROM print_jobs j WHERE j."orderId"=o.id AND j.type IN ('KITCHEN_COMMAND','BAR_COMMAND')),'[]'::jsonb)
 FROM orders o WHERE o.id=$1 AND ($2<>'WAITER' OR o."createdById"=$3)`, c.Params("id"), u.Role, u.ID)
}

type orderState struct {
	ID, Kind, Status, Owner string
	Number                  int
}

func lockOrder(ctx context.Context, q querier, id string) (orderState, error) {
	var s orderState
	s.ID = id
	err := q.QueryRow(ctx, `SELECT type,status,coalesce("createdById"::text,''),number FROM orders WHERE id=$1 FOR UPDATE`, id).Scan(&s.Kind, &s.Status, &s.Owner, &s.Number)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, missing("Pedido no encontrado")
	}
	return s, err
}
func draft(s string) error {
	if s != "DRAFT" {
		return conflict("Solo se puede modificar un pedido en borrador")
	}
	return nil
}
func unbilled(ctx context.Context, q querier, id string) error {
	var billed bool
	err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bill_parts WHERE "orderId"=$1) OR EXISTS(SELECT 1 FROM payments WHERE "orderId"=$1 AND status='COMPLETED')`, id).Scan(&billed)
	if err == nil && billed {
		return conflict("Anula los pagos y libera las partes antes de cancelar productos o el pedido")
	}
	return err
}
func uuidList(v any, max int) ([]string, error) {
	ids := []string{}
	if v == nil {
		return ids, nil
	}
	list, ok := v.([]any)
	if !ok || len(list) > max {
		return nil, bad("Lista de identificadores inválida")
	}
	for _, val := range list {
		id, err := uuid.Parse(str(val))
		if err != nil || has(ids, id.String()) {
			return nil, bad("Identificadores inválidos o repetidos")
		}
		ids = append(ids, id.String())
	}
	return ids, nil
}
func tableRule(kind string, count int) error {
	if !has([]string{"DINE_IN", "TAKEAWAY", "DELIVERY"}, kind) {
		return bad("Tipo de pedido inválido")
	}
	if kind == "DINE_IN" && count == 0 {
		return bad("Un pedido en mesa requiere al menos una mesa")
	}
	if kind != "DINE_IN" && count > 0 {
		return bad("Solo los pedidos en mesa pueden tener mesas")
	}
	return nil
}
func assignTables(ctx context.Context, q querier, orderID string, ids []string) error {
	rows, err := q.Query(ctx, `SELECT t.id::text,t.active,t.status FROM "tables" t WHERE t.id=ANY($1::text[]::uuid[]) ORDER BY t.id FOR UPDATE`, ids)
	if err != nil {
		return err
	}
	count := 0
	available := true
	for rows.Next() {
		var id, status string
		var active bool
		if err := rows.Scan(&id, &active, &status); err != nil {
			rows.Close()
			return err
		}
		count++
		available = available && active && status == "AVAILABLE"
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(ids) {
		return missing("Una o mas mesas no existen")
	}
	var taken bool
	if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM order_tables ot JOIN orders o ON o.id=ot."orderId"
  WHERE ot."tableId"=ANY($1::text[]::uuid[]) AND o.id<>$2 AND o.status IN ('DRAFT','SENT'))`, ids, orderID).Scan(&taken); err != nil {
		return err
	}
	if !available || taken {
		return conflict("Una o mas mesas no estan disponibles")
	}
	if _, err = q.Exec(ctx, `DELETE FROM order_tables WHERE "orderId"=$1`, orderID); err != nil {
		return err
	}
	_, err = q.Exec(ctx, `INSERT INTO order_tables ("orderId","tableId") SELECT $1,x FROM unnest($2::text[]::uuid[]) AS x`, orderID, ids)
	return err
}
func updateTotals(ctx context.Context, q querier, id string) error {
	_, err := q.Exec(ctx, `UPDATE orders o SET subtotal=s.amount,total=greatest(0,s.amount-o.discount),"updatedAt"=CURRENT_TIMESTAMP
 FROM (SELECT coalesce(sum(subtotal),0) AS amount FROM order_items WHERE "orderId"=$1 AND status<>'CANCELLED') s WHERE o.id=$1`, id)
	return err
}

type orderChange struct {
	response            any
	id, status          string
	tables, jobs, items []object
}

func (a *application) changeOrder(c fiber.Ctx, action string) (any, error) {
	keys := map[string]string{
		"create": "type tableIds customerName customerPhone notes", "update": "type customerName customerPhone notes", "tables": "tableIds",
		"send": "notes", "cancel": "reason", "addItem": "productId productVariantId modifierOptionIds comboSelections quantity notes",
		"updateItem": "productVariantId modifierOptionIds comboSelections quantity notes", "cancelItem": "reason quantity",
	}
	required := map[string]string{"tables": "tableIds", "cancel": "reason", "cancelItem": "reason", "addItem": "productId quantity"}
	body, err := requestBody(c, strings.Fields(keys[action])...)
	if err != nil {
		return nil, err
	}
	if err = validateCatalog(body, required[action]); err != nil {
		return nil, err
	}
	if (action == "update" || action == "updateItem") && len(body) == 0 {
		return nil, bad("Debe enviar al menos un campo para actualizar")
	}
	if (action == "cancel" || action == "cancelItem") && (len(trim(body["reason"])) > 500 || action == "cancelItem" && trim(body["reason"]) == "") {
		return nil, bad("reason inválido")
	}
	ctx, actor, id, itemID := c.Context(), currentUser(c), c.Params("id"), c.Params("itemId")
	result, err := inTx(ctx, a, func(tx pgx.Tx) (orderChange, error) {
		out := orderChange{id: id}
		if action == "create" {
			kind := str(body["type"])
			if kind == "" {
				kind = "DINE_IN"
			}
			ids, err := uuidList(body["tableIds"], 20)
			if err != nil {
				return out, err
			}
			if err = tableRule(kind, len(ids)); err != nil {
				return out, err
			}
			if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(190341, 1)`); err != nil {
				return out, err
			}
			err = tx.QueryRow(ctx, `INSERT INTO orders (number,type,"customerName","customerPhone",notes,"createdById")
    SELECT coalesce(max(number),0)+1,$1,$2,$3,$4,$5 FROM orders RETURNING id::text`, kind, body["customerName"], body["customerPhone"], body["notes"], actor.ID).Scan(&out.id)
			if err != nil {
				return out, err
			}
			if err = assignTables(ctx, tx, out.id, ids); err != nil {
				return out, err
			}
			if err = audit(ctx, tx, "CREATE", "Order", out.id, actor.ID, "Pedido "+out.id+" creado"); err != nil {
				return out, err
			}
			out.response, err = orderDetail(ctx, tx, out.id)
			return out, err
		}
		state, err := lockOrder(ctx, tx, id)
		if err != nil {
			return out, err
		}
		if state.Status == "PAID" || state.Status == "CANCELLED" {
			return out, conflict("El pedido ya esta cerrado")
		}
		switch action {
		case "update", "tables":
			if err = draft(state.Status); err != nil {
				return out, err
			}
			if action == "tables" {
				ids, err := uuidList(body["tableIds"], 20)
				if err != nil {
					return out, err
				}
				if err = tableRule(state.Kind, len(ids)); err != nil {
					return out, err
				}
				if err = assignTables(ctx, tx, id, ids); err != nil {
					return out, err
				}
			} else {
				kind := state.Kind
				if v := str(body["type"]); v != "" {
					kind = v
				}
				var count int
				if err = tx.QueryRow(ctx, `SELECT count(*) FROM order_tables WHERE "orderId"=$1`, id).Scan(&count); err != nil {
					return out, err
				}
				if err = tableRule(kind, count); err != nil {
					return out, err
				}
				if _, err = writeCatalog(ctx, tx, "orders", id, body, true); err != nil {
					return out, err
				}
			}
		case "addItem", "updateItem", "removeItem", "cancelItem":
			if out.items, err = a.changeItem(ctx, tx, state, actor.ID, itemID, action, body); err != nil {
				return out, err
			}
			if action == "cancelItem" {
				out.status = state.Status
				out.jobs, err = commandEvents(ctx, tx, state, itemID)
				if err != nil {
					return out, err
				}
			}
		case "send":
			if actor.Role == "WAITER" && actor.ID != state.Owner {
				return out, &apiError{status: 403, message: "Solo puedes enviar tus propios pedidos"}
			}
			sent, err := sendOrder(ctx, tx, state, body["notes"], actor.ID)
			if err != nil {
				return out, err
			}
			out.status, out.tables, out.jobs = "SENT", sent.tables, sent.jobs
		case "cancel":
			if actor.Role == "WAITER" {
				if actor.ID != state.Owner {
					return out, &apiError{status: 403, message: "Solo puedes cancelar tus propios borradores"}
				}
				if state.Status != "DRAFT" {
					return out, conflict("Solo puedes cancelar pedidos que sigan en borrador")
				}
			}
			if err = unbilled(ctx, tx, id); err != nil {
				return out, err
			}
			if _, err = tx.Exec(ctx, `UPDATE orders SET status='CANCELLED',"closedAt"=CURRENT_TIMESTAMP,"closedById"=$2,"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`, id, actor.ID); err != nil {
				return out, err
			}
			if _, err = tx.Exec(ctx, `UPDATE order_items SET status='CANCELLED',"cancelledAt"=CURRENT_TIMESTAMP,"cancelledById"=$2,"cancellationReason"=$3,"updatedAt"=CURRENT_TIMESTAMP WHERE "orderId"=$1 AND status<>'CANCELLED'`, id, actor.ID, body["reason"]); err != nil {
				return out, err
			}
			rows, err := tx.Query(ctx, `UPDATE print_jobs SET status='CANCELLED' WHERE "orderId"=$1 AND type IN ('KITCHEN_COMMAND','BAR_COMMAND') AND (status='PENDING' OR status='FAILED' AND error LIKE 'RETRYABLE: %') RETURNING id::text,"printerId"::text,type,status`, id)
			if err != nil {
				return out, err
			}
			out.jobs, err = scanCommandEvents(rows, state)
			if err != nil {
				return out, err
			}
			out.tables, err = releaseOrderTables(ctx, tx, id)
			if err != nil {
				return out, err
			}
			if err = audit(ctx, tx, "CANCEL", "Order", id, actor.ID, fmt.Sprintf("Pedido #%d cancelado: %s", state.Number, str(body["reason"]))); err != nil {
				return out, err
			}
			out.status = "CANCELLED"
		}
		out.response, err = orderDetail(ctx, tx, id)
		if err == nil && action == "cancel" {
			var value object
			value, err = asObject(out.response)
			if err == nil {
				for _, item := range objects(value["items"]) {
					out.items = append(out.items, item.(map[string]any))
				}
			}
		}
		return out, err
	})
	if err != nil {
		return nil, err
	}
	if result.status == "SENT" {
		a.emit("order.sent", object{"orderId": id, "status": result.status}, operators)
	}
	if result.status == "CANCELLED" || action == "cancelItem" {
		a.emit("order.status.changed", object{"orderId": id, "status": result.status}, operators)
	}
	for _, table := range result.tables {
		a.emit("table.status.changed", table, operators)
	}
	for _, item := range result.items {
		a.emit("order-item.status.changed", item, operators)
	}
	for _, job := range result.jobs {
		owner := str(job["owner"])
		delete(job, "owner")
		a.emit("print-job.status.changed", job, cashiers, owner)
	}
	if action == "send" && len(result.jobs) > 0 {
		a.wakeWorkers()
	}
	return result.response, nil
}

func scanCommandEvents(rows pgx.Rows, o orderState) ([]object, error) {
	defer rows.Close()
	var jobs []object
	for rows.Next() {
		var id, printer, kind, status string
		if err := rows.Scan(&id, &printer, &kind, &status); err != nil {
			return nil, err
		}
		jobs = append(jobs, object{"id": id, "printerId": printer, "orderId": o.ID, "type": kind, "status": status, "owner": o.Owner})
	}
	return jobs, rows.Err()
}

func commandEvents(ctx context.Context, q querier, o orderState, item string) ([]object, error) {
	rows, err := q.Query(ctx, `SELECT j.id::text,j."printerId"::text,j.type,j.status
		FROM print_jobs j JOIN print_job_items l ON l."printJobId"=j.id
		WHERE j."orderId"=$1 AND l."orderItemId"=$2 AND j.type IN ('KITCHEN_COMMAND','BAR_COMMAND')`, o.ID, item)
	if err != nil {
		return nil, err
	}
	return scanCommandEvents(rows, o)
}

func releaseOrderTables(ctx context.Context, q querier, id string) ([]object, error) {
	rows, err := q.Query(ctx, `UPDATE "tables" t SET status='AVAILABLE',"updatedAt"=CURRENT_TIMESTAMP
 FROM order_tables ot WHERE ot."orderId"=$1 AND ot."tableId"=t.id AND t.active RETURNING t.id::text`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []object
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return nil, err
		}
		tables = append(tables, object{"tableId": table, "status": "AVAILABLE", "orderId": id})
	}
	return tables, rows.Err()
}

func asObject(v any) (object, error) {
	var result object
	raw, ok := v.(json.RawMessage)
	if !ok {
		m, ok := v.(map[string]any)
		if !ok {
			return nil, errors.New("respuesta SQL inválida")
		}
		return m, nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	err := dec.Decode(&result)
	return result, err
}

var lima, _ = time.LoadLocation("America/Lima")
