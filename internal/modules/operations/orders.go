package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/shared"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type orderState struct {
	ID, Kind, Status, Owner string
	Number                  int
}

func draft(s string) error {
	if s != "DRAFT" {
		return apperror.Conflict("Solo se puede modificar un pedido en borrador")
	}
	return nil
}

func uuidList(v any, max int) ([]string, error) {
	ids := []string{}
	if v == nil {
		return ids, nil
	}
	list, ok := v.([]any)
	if !ok || len(list) > max {
		return nil, apperror.Bad("Lista de identificadores inválida")
	}
	for _, val := range list {
		id, err := uuid.Parse(shared.String(val))
		if err != nil || shared.Contains(ids, id.String()) {
			return nil, apperror.Bad("Identificadores inválidos o repetidos")
		}
		ids = append(ids, id.String())
	}
	return ids, nil
}

func tableRule(kind string, count int) error {
	if !shared.Contains([]string{"DINE_IN", "TAKEAWAY", "DELIVERY"}, kind) {
		return apperror.Bad("Tipo de pedido inválido")
	}
	if kind == "DINE_IN" && count == 0 {
		return apperror.Bad("Un pedido en mesa requiere al menos una mesa")
	}
	if kind != "DINE_IN" && count > 0 {
		return apperror.Bad("Solo los pedidos en mesa pueden tener mesas")
	}
	return nil
}

func assignTables(ctx context.Context, q postgres.Querier, orderID string, ids []string) error {
	tables, err := lockTablesForOrder(ctx, q, ids)
	if err != nil {
		return err
	}
	if len(tables) != len(ids) {
		return apperror.Missing("Una o mas mesas no existen")
	}
	available := true
	for _, table := range tables {
		available = available && table.Active && table.Status == "AVAILABLE"
	}
	var taken bool
	if err := hasTablesInOpenOrders(ctx, q, ids, orderID, &taken); err != nil {
		return err
	}
	if !available || taken {
		return apperror.Conflict("Una o mas mesas no estan disponibles")
	}
	if _, err = deleteOrderTables(ctx, q, orderID); err != nil {
		return err
	}
	_, err = insertOrderTables(ctx, q, orderID, ids)
	return err
}

type orderChange struct {
	response            any
	id, status          string
	tables, jobs, items []shared.Object
}

func (a *Service) changeOrder(ctx context.Context, body shared.Object, routeID string, routeItemID string, user *auth.User, action string, required string) (any, error) {
	var err error
	if err = shared.ValidateFields(body, required); err != nil {
		return nil, err
	}
	if (action == "update" || action == "updateItem") && len(body) == 0 {
		return nil, apperror.Bad("Debe enviar al menos un campo para actualizar")
	}
	if (action == "cancel" || action == "cancelItem") && (len(shared.Trim(body["reason"])) > 500 || action == "cancelItem" && shared.Trim(body["reason"]) == "") {
		return nil, apperror.Bad("reason inválido")
	}
	actor, id, itemID := user, routeID, routeItemID
	result, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (orderChange, error) {
		out := orderChange{id: id}
		if action == "create" {
			kind := shared.String(body["type"])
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
			if _, err = lockOrderNumber(ctx, tx); err != nil {
				return out, err
			}
			err = insertOrder(ctx, tx, kind, body["customerName"], body["customerPhone"], body["notes"], actor.ID, &out.id)
			if err != nil {
				return out, err
			}
			if err = assignTables(ctx, tx, out.id, ids); err != nil {
				return out, err
			}
			if err = postgres.RecordAudit(ctx, tx, "CREATE", "Order", out.id, actor.ID, "Pedido "+out.id+" creado"); err != nil {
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
			return out, apperror.Conflict("El pedido ya esta cerrado")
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
				if v := shared.String(body["type"]); v != "" {
					kind = v
				}
				var count int
				if err = countOrderTables(ctx, tx, id, &count); err != nil {
					return out, err
				}
				if err = tableRule(kind, count); err != nil {
					return out, err
				}
				if _, err = writeOrder(ctx, tx, id, body); err != nil {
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
				return out, &apperror.Error{Status: 403, Message: "Solo puedes enviar tus propios pedidos"}
			}
			sent, err := sendOrder(ctx, tx, state, body["notes"], actor.ID)
			if err != nil {
				return out, err
			}
			out.status, out.tables, out.jobs = "SENT", sent.tables, sent.jobs
		case "cancel":
			if actor.Role == "WAITER" {
				if actor.ID != state.Owner {
					return out, &apperror.Error{Status: 403, Message: "Solo puedes cancelar tus propios borradores"}
				}
				if state.Status != "DRAFT" {
					return out, apperror.Conflict("Solo puedes cancelar pedidos que sigan en borrador")
				}
			}
			if err = unbilled(ctx, tx, id); err != nil {
				return out, err
			}
			if _, err = cancelOrderRecord(ctx, tx, id, actor.ID); err != nil {
				return out, err
			}
			if _, err = cancelAllOrderItems(ctx, tx, id, actor.ID, body["reason"]); err != nil {
				return out, err
			}
			out.jobs, err = cancelCommandJobs(ctx, tx, state)
			if err != nil {
				return out, err
			}
			out.tables, err = releaseOrderTables(ctx, tx, id)
			if err != nil {
				return out, err
			}
			if err = postgres.RecordAudit(ctx, tx, "CANCEL", "Order", id, actor.ID, fmt.Sprintf("Pedido #%d cancelado: %s", state.Number, shared.String(body["reason"]))); err != nil {
				return out, err
			}
			out.status = "CANCELLED"
		}
		out.response, err = orderDetail(ctx, tx, id)
		if err == nil && action == "cancel" {
			var value shared.Object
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
		a.events.Emit("order.sent", shared.Object{"orderId": id, "status": result.status}, auth.Operators)
	}
	if result.status == "CANCELLED" || action == "cancelItem" {
		a.events.Emit("order.status.changed", shared.Object{"orderId": id, "status": result.status}, auth.Operators)
	}
	for _, table := range result.tables {
		a.events.Emit("table.status.changed", table, auth.Operators)
	}
	for _, item := range result.items {
		a.events.Emit("order-item.status.changed", item, auth.Operators)
	}
	for _, job := range result.jobs {
		owner := shared.String(job["owner"])
		delete(job, "owner")
		a.events.Emit("print-job.status.changed", job, auth.Cashiers, owner)
	}
	if action == "send" && len(result.jobs) > 0 {
		a.events.WakeWorkers()
	}
	return result.response, nil
}

func asObject(v any) (shared.Object, error) {
	var result shared.Object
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
