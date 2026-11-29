package operations

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5/pgtype"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const orderItemsJSON = `coalesce((SELECT jsonb_agg(to_jsonb(i)-'orderId'-'createdById'-'cancelledById'||jsonb_build_object(
 'unitPrice',trim_scale(i."unitPrice")::text,'modifiersPrice',trim_scale(i."modifiersPrice")::text,'subtotal',trim_scale(i.subtotal)::text,
 'roundNumber',CASE WHEN i."sentAt" IS NULL THEN NULL ELSE (SELECT count(DISTINCT ri."sentAt") FROM order_items ri WHERE ri."orderId"=o.id AND ri."sentAt"<=i."sentAt") END,
 'createdBy',(SELECT ` + postgres.UserBrief + ` FROM users u WHERE u.id=i."createdById"),
 'cancelledBy',(SELECT ` + postgres.UserBrief + ` FROM users u WHERE u.id=i."cancelledById"),
 'modifiers',coalesce((SELECT jsonb_agg(to_jsonb(m)-'orderItemId'-'createdAt'||jsonb_build_object('priceDelta',trim_scale(m."priceDelta")::text) ORDER BY m."createdAt",m.id) FROM order_item_modifiers m WHERE m."orderItemId"=i.id),'[]'::jsonb),
 'comboSelections',coalesce((SELECT jsonb_agg(to_jsonb(s)-'orderItemId'-'createdAt'||jsonb_build_object('additionalPrice',trim_scale(s."additionalPrice")::text) ORDER BY s."createdAt",s.id) FROM order_item_combo_selections s WHERE s."orderItemId"=i.id),'[]'::jsonb)
 ) ORDER BY i."createdAt",i.id) FROM order_items i WHERE i."orderId"=o.id),'[]'::jsonb)`

const orderView = `to_jsonb(o)-'createdById'-'closedById'||jsonb_build_object('subtotal',trim_scale(o.subtotal)::text,'discount',trim_scale(o.discount)::text,'total',trim_scale(o.total)::text,
 'createdBy',(SELECT ` + postgres.UserBrief + ` FROM users u WHERE u.id=o."createdById"),
 'closedBy',(SELECT ` + postgres.UserBrief + ` FROM users u WHERE u.id=o."closedById"),
 'tables',coalesce((SELECT jsonb_agg(jsonb_build_object('id',t.id,'number',t.number,'name',t.name,'joinedAt',ot."joinedAt",'diningArea',jsonb_build_object('id',da.id,'name',da.name)) ORDER BY ot."joinedAt",t.number)
 FROM order_tables ot JOIN "tables" t ON t.id=ot."tableId" JOIN dining_areas da ON da.id=t."diningAreaId" WHERE ot."orderId"=o.id),'[]'::jsonb),
 'items',` + orderItemsJSON + `)`

const paidTotal = `coalesce((SELECT sum(p.amount) FROM payments p WHERE p."orderId"=o.id AND p.status='COMPLETED'),0)`

func orderDetail(ctx context.Context, q postgres.Querier, id string) (any, error) {
	v, err := readOrderDetail(ctx, q, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.Missing("Pedido no encontrado")
	}
	return v, err
}

func (a *Service) orderSummary(ctx context.Context, routeID string) (any, error) {
	return readOrderSummary(ctx, a.pool, routeID)
}

func (a *Service) commandJobs(ctx context.Context, routeID string, user *auth.User) (any, error) {
	u := user
	return readOrderCommandJobs(ctx, a.pool, routeID, u.Role, u.ID)
}

func lockOrder(ctx context.Context, q postgres.Querier, id string) (orderState, error) {
	var s orderState
	s.ID = id
	err := lockOrderState(ctx, q, id, &s.Kind, &s.Status, &s.Owner, &s.Number)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, apperror.Missing("Pedido no encontrado")
	}
	return s, err
}

func unbilled(ctx context.Context, q postgres.Querier, id string) error {
	var billed bool
	err := hasOrderBilling(ctx, q, id, &billed)
	if err == nil && billed {
		return apperror.Conflict("Anula los pagos y libera las partes antes de cancelar productos o el pedido")
	}
	return err
}

func updateTotals(ctx context.Context, q postgres.Querier, id string) error {
	_, err := refreshOrderTotals(ctx, q, id)
	return err
}

func commandEvent(order orderState, id, printer, kind, status string) shared.Object {
	return shared.Object{"id": id, "printerId": printer, "orderId": order.ID, "type": kind, "status": status, "owner": order.Owner}
}
func commandEvents(ctx context.Context, q postgres.Querier, order orderState, item string) ([]shared.Object, error) {
	records, err := listCommandEvents(ctx, q, order.ID, item)
	if err != nil {
		return nil, err
	}
	var events []shared.Object
	for _, job := range records {
		events = append(events, commandEvent(order, job.ID, job.PrinterID, string(job.Type), string(job.Status)))
	}
	return events, nil
}
func cancelCommandJobs(ctx context.Context, q postgres.Querier, order orderState) ([]shared.Object, error) {
	records, err := cancelOrderCommandJobs(ctx, q, order.ID)
	if err != nil {
		return nil, err
	}
	var events []shared.Object
	for _, job := range records {
		events = append(events, commandEvent(order, job.ID, job.PrinterID, string(job.Type), string(job.Status)))
	}
	return events, nil
}

func lockTablesForOrder(ctx context.Context, q postgres.Querier, tableIDs []string) ([]db.LockTablesForOrderRow, error) {
	return db.New(q).LockTablesForOrder(ctx, tableIDs)
}

func hasTablesInOpenOrders(ctx context.Context, q postgres.Querier, ids []string, orderID string, taken *bool) error {
	row, err := db.New(q).HasTablesInOpenOrders(ctx, db.HasTablesInOpenOrdersParams{ArgIds: ids, ArgOrderID: orderID})
	if err != nil {
		return err
	}
	*taken = row
	return nil
}

func deleteOrderTables(ctx context.Context, q postgres.Querier, orderID string) (pgconn.CommandTag, error) {
	return db.New(q).DeleteOrderTables(ctx, orderID)
}

func insertOrderTables(ctx context.Context, q postgres.Querier, orderID string, ids []string) (pgconn.CommandTag, error) {
	return db.New(q).InsertOrderTables(ctx, db.InsertOrderTablesParams{ArgOrderID: orderID, ArgIds: ids})
}

func lockOrderNumber(ctx context.Context, q postgres.Querier) (pgconn.CommandTag, error) {
	return db.New(q).LockOrderNumber(ctx)
}

func insertOrder(ctx context.Context, q postgres.Querier, kind string, customerName any, customerPhone any, notes any, actorID string, orderID *string) error {
	var name, phone, orderNotes pgtype.Text
	if err := name.Scan(customerName); err != nil {
		return err
	}
	if err := phone.Scan(customerPhone); err != nil {
		return err
	}
	if err := orderNotes.Scan(notes); err != nil {
		return err
	}
	id, err := db.New(q).InsertOrder(ctx, db.InsertOrderParams{Kind: db.OrderType(kind), CustomerName: name, CustomerPhone: phone, OrderNotes: orderNotes, ActorID: actorID})
	if err != nil {
		return err
	}
	*orderID = id
	return nil
}

func writeOrder(ctx context.Context, q postgres.Querier, id string, body shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "orders", id, body, true)
}

func cancelOrderRecord(ctx context.Context, q postgres.Querier, orderID string, actorID string) (pgconn.CommandTag, error) {
	return db.New(q).CancelOrderRecord(ctx, db.CancelOrderRecordParams{ArgActorID: actorID, ArgOrderID: orderID})
}

func cancelAllOrderItems(ctx context.Context, q postgres.Querier, orderID string, actorID string, reason any) (pgconn.CommandTag, error) {
	var cancelReason pgtype.Text
	if err := cancelReason.Scan(reason); err != nil {
		return pgconn.CommandTag{}, err
	}
	return db.New(q).CancelAllOrderItems(ctx, db.CancelAllOrderItemsParams{OrderID: orderID, ActorID: actorID, Reason: cancelReason})
}

func cancelOrderCommandJobs(ctx context.Context, q postgres.Querier, orderID string) ([]db.CancelOrderCommandJobsRow, error) {
	return db.New(q).CancelOrderCommandJobs(ctx, orderID)
}

func releaseOccupiedTables(ctx context.Context, q postgres.Querier, orderID string) ([]string, error) {
	return db.New(q).ReleaseOccupiedTables(ctx, orderID)
}

func (a *Service) listOrders(ctx context.Context, params query.Values) (any, error) {
	page, size, order, err := params.Page("openedAt", "desc", "openedAt", "number", "total", "status")
	if err != nil {
		return nil, err
	}
	var f postgres.Filters
	for _, k := range []string{"status", "type", "createdById"} {
		if v := params.Get(k); v != "" {
			f.Add(v, `o.`+pgx.Identifier{k}.Sanitize()+`=$%d`)
		}
	}
	switch params.Get("view") {
	case "active":
		f.AddCondition(`o.status IN ('DRAFT','SENT')`)
	case "history":
		f.AddCondition(`o.status IN ('PAID','CANCELLED')`)
	case "":
	default:
		return nil, apperror.Bad("view must be one of the following values: active, history")
	}
	if v := params.Get("search"); v != "" {
		f.Add(v, `(strpos(lower(o."customerName"),lower($%[1]d))>0 OR strpos(o."customerPhone",$%[1]d)>0 OR o.number::text=$%[1]d)`)
	}
	if v := params.Get("tableId"); v != "" {
		f.Add(v, `EXISTS(SELECT 1 FROM order_tables ot WHERE ot."orderId"=o.id AND ot."tableId"=$%d)`)
	}
	if v := params.Get("from"); v != "" {
		f.Add(v, `o."openedAt">=$%d::timestamptz`)
	}
	if v := params.Get("to"); v != "" {
		f.Add(v, `o."openedAt"<=$%d::timestamptz`)
	}
	ticket, err := params.Int("ticketNumber", 0, 1, 2147483647)
	if err != nil {
		return nil, err
	}
	if ticket > 0 {
		f.Add(ticket, `EXISTS(SELECT 1 FROM payment_ticket_numbers n LEFT JOIN bill_parts b ON split_part(n.key,':',1)='part' AND split_part(n.key,':',2)=b.id::text
  WHERE n.number=$%d AND (b."orderId"=o.id OR split_part(n.key,':',1)='order' AND split_part(n.key,':',2)=o.id::text))`)
	}
	return postgres.Paginated(ctx, a.pool, f, page, size, `SELECT o.id,o.number,o.total,o.status,o."openedAt",`+orderView+` AS payload FROM orders o`, order)
}

func releaseOrderTables(ctx context.Context, q postgres.Querier, id string) ([]shared.Object, error) {
	ids, err := releaseOccupiedTables(ctx, q, id)
	if err != nil {
		return nil, err
	}
	var tables []shared.Object
	for _, tableID := range ids {
		tables = append(tables, shared.Object{"tableId": tableID, "status": "AVAILABLE", "orderId": nil})
	}
	return tables, nil
}

func readOrderDetail(ctx context.Context, q postgres.Querier, orderID string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadOrderDetail(ctx, orderID))
}

func readOrderSummary(ctx context.Context, q postgres.Querier, orderID string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadOrderSummary(ctx, orderID))
}

func readOrderCommandJobs(ctx context.Context, q postgres.Querier, orderID string, role string, userID string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadOrderCommandJobs(ctx, db.ReadOrderCommandJobsParams{ArgOrderID: orderID, ArgRole: role, ArgUserID: userID}))
}

func lockOrderState(ctx context.Context, q postgres.Querier, orderID string, kind *string, status *string, owner *string, number *int) error {
	row, err := db.New(q).LockOrderState(ctx, orderID)
	if err != nil {
		return err
	}
	*kind = string(row.Type)
	*status = string(row.Status)
	*owner = row.Column3
	*number = int(row.Number)
	return nil
}

func hasOrderBilling(ctx context.Context, q postgres.Querier, orderID string, billed *bool) error {
	row, err := db.New(q).HasOrderBilling(ctx, orderID)
	if err != nil {
		return err
	}
	*billed = row.Bool
	return nil
}

func refreshOrderTotals(ctx context.Context, q postgres.Querier, orderID string) (pgconn.CommandTag, error) {
	return db.New(q).RefreshOrderTotals(ctx, orderID)
}

func listCommandEvents(ctx context.Context, q postgres.Querier, orderID, itemID string) ([]db.ListCommandEventsRow, error) {
	return db.New(q).ListCommandEvents(ctx, db.ListCommandEventsParams{ArgOrderID: orderID, ArgItemID: itemID})
}
