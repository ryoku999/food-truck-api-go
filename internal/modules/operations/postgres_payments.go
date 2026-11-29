package operations

import (
	"context"

	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

const paymentView = `to_jsonb(p)-'paymentMethodId'-'userId'||jsonb_build_object(
 'orderNumber',o.number,'orderStatus',o.status,'amount',trim_scale(p.amount)::text,
 'receivedAmount',trim_scale(p."receivedAmount")::text,'changeAmount',trim_scale(p."changeAmount")::text,
 'pendingAfter',trim_scale(p."pendingAfter")::text,
 'paymentMethod',jsonb_build_object('id',m.id,'code',m.code,'name',m.name),
 'user',(SELECT ` + postgres.UserBrief + ` FROM users u WHERE u.id=p."userId"),
 'cashMovement',(SELECT to_jsonb(cm)-'paymentId'-'userId'-'createdAt'||jsonb_build_object('amount',trim_scale(cm.amount)::text)
 FROM cash_movements cm WHERE cm."paymentId"=p.id))`

const paymentJoin = ` FROM payments p JOIN payment_methods m ON m.id=p."paymentMethodId" JOIN orders o ON o.id=p."orderId"`

func (a *Service) payments(ctx context.Context, routeID string) (any, error) {
	return readOrderPayments(ctx, a.pool, routeID)
}

func readPayment(ctx context.Context, q postgres.Querier, id string) (any, error) {
	return readPaymentDetail(ctx, q, id)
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

func billParts(ctx context.Context, q postgres.Querier, id string) (any, error) {
	return postgres.ReadJSON(ctx, q, unassignedSQL+`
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

func hasDraftOrderItems(ctx context.Context, q postgres.Querier, id string, pending *bool) error {
	row, err := db.New(q).HasDraftOrderItems(ctx, id)
	if err != nil {
		return err
	}
	*pending = row
	return nil
}

func readPaymentMethod(ctx context.Context, q postgres.Querier, paymentMethodID string, code *string, active *bool) error {
	row, err := db.New(q).ReadPaymentMethod(ctx, paymentMethodID)
	if err != nil {
		return err
	}
	*code, *active = string(row.Code), row.Active
	return nil
}

func readOrderPaymentBalances(ctx context.Context, q postgres.Querier, orderID string, total *string, paid *string, hasParts *bool) error {
	row, err := db.New(q).ReadOrderPaymentBalances(ctx, orderID)
	if err != nil {
		return err
	}
	*total = row.OTotal
	*paid = row.Column2
	*hasParts = row.Exists
	return nil
}

func readBillPartBalance(ctx context.Context, q postgres.Querier, part string, order string, raw *string) error {
	row, err := db.New(q).ReadBillPartBalance(ctx, db.ReadBillPartBalanceParams{ArgPart: part, ArgOrder: order})
	if err != nil {
		return err
	}
	*raw = row
	return nil
}

func insertPayment(ctx context.Context, q postgres.Querier, orderID, methodID, amount string, received any, change any, reference any, notes any, actorID string, partID string, pending string, sessionID string, paymentID *string) error {
	params := db.InsertPaymentParams{OrderID: orderID, MethodID: methodID, Amount: amount, ActorID: actorID, PartID: partID, Pending: pending, SessionID: sessionID}
	if err := params.Received.Scan(received); err != nil {
		return err
	}
	if err := params.ChangeAmount.Scan(change); err != nil {
		return err
	}
	if err := params.Reference.Scan(reference); err != nil {
		return err
	}
	if err := params.PaymentNotes.Scan(notes); err != nil {
		return err
	}
	id, err := db.New(q).InsertPayment(ctx, params)
	if err != nil {
		return err
	}
	*paymentID = id
	return nil
}

func insertSaleMovement(ctx context.Context, q postgres.Querier, sessionID string, amount string, description string, paymentID string, actorID string) (pgconn.CommandTag, error) {
	return db.New(q).InsertSaleMovement(ctx, db.InsertSaleMovementParams{ArgSessionID: sessionID, ArgAmount: amount, ArgDescription: pgtype.Text{String: description, Valid: true}, ArgPaymentID: paymentID, ArgActorID: actorID})
}

func markOrderPaid(ctx context.Context, q postgres.Querier, order string, actor string) (pgconn.CommandTag, error) {
	return db.New(q).MarkOrderPaid(ctx, db.MarkOrderPaidParams{ArgActor: actor, ArgOrder: order})
}

func readPaymentLinks(ctx context.Context, q postgres.Querier, paymentID string, orderID *string, sessionID **string, partID **string) error {
	row, err := db.New(q).ReadPaymentLinks(ctx, paymentID)
	if err != nil {
		return err
	}
	*orderID = row.OrderId
	*sessionID = postgres.UUIDString(row.CashSessionId)
	*partID = postgres.UUIDString(row.BillPartId)
	return nil
}

func lockPaymentState(ctx context.Context, q postgres.Querier, id string, state *string, amount *string) error {
	row, err := db.New(q).LockPaymentState(ctx, id)
	if err != nil {
		return err
	}
	*state = string(row.Status)
	*amount = row.Amount
	return nil
}

func lockTablesForPaymentCancellation(ctx context.Context, q postgres.Querier, orderID string) ([]db.LockTablesForPaymentCancellationRow, error) {
	return db.New(q).LockTablesForPaymentCancellation(ctx, orderID)
}

func orderTablesReassigned(ctx context.Context, q postgres.Querier, id string, occupied *bool) error {
	row, err := db.New(q).OrderTablesReassigned(ctx, id)
	if err != nil {
		return err
	}
	*occupied = row
	return nil
}

func reopenPaidOrder(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).ReopenPaidOrder(ctx, id)
}

func restoreOrderTables(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).RestoreOrderTables(ctx, id)
}

func cancelPaymentRecord(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).CancelPaymentRecord(ctx, id)
}

func cancelPaymentDocuments(ctx context.Context, q postgres.Querier, orderID string, paymentKey string, partKey string) (pgconn.CommandTag, error) {
	return db.New(q).CancelPaymentDocuments(ctx, db.CancelPaymentDocumentsParams{ArgOrderID: orderID, ArgPaymentKey: pgtype.Text{String: paymentKey, Valid: true}, ArgPartKey: pgtype.Text{String: partKey, Valid: true}})
}

func reverseCashMovement(ctx context.Context, q postgres.Querier, paymentID string, description string, actorID string) (pgconn.CommandTag, error) {
	return db.New(q).ReverseCashMovement(ctx, db.ReverseCashMovementParams{ArgDescription: pgtype.Text{String: description, Valid: true}, ArgActorID: actorID, ArgPaymentID: paymentID})
}

func hasUnassignedPayments(ctx context.Context, q postgres.Querier, id string, cannot *bool) error {
	row, err := db.New(q).HasUnassignedPayments(ctx, id)
	if err != nil {
		return err
	}
	*cannot = row
	return nil
}

func readUnassignedItem(ctx context.Context, q postgres.Querier, orderID string, itemID string, remaining *int, amount *string) error {
	return q.QueryRow(ctx, unassignedSQL+` SELECT quantity,amount::text FROM unassigned WHERE id=$2`, orderID, itemID).Scan(remaining, amount)
}

func insertBillPart(ctx context.Context, q postgres.Querier, orderID string, name string, total string, partID *string) error {
	row, err := db.New(q).InsertBillPart(ctx, db.InsertBillPartParams{ArgOrderID: orderID, ArgName: name, ArgTotal: total})
	if err != nil {
		return err
	}
	*partID = row
	return nil
}

func insertBillPartItem(ctx context.Context, q postgres.Querier, partID string, itemID string, quantity int, amount string) (pgconn.CommandTag, error) {
	return db.New(q).InsertBillPartItem(ctx, db.InsertBillPartItemParams{ArgPartID: partID, ArgItemID: itemID, ArgQuantity: int32(quantity), ArgAmount: amount})
}

func billPartHasPayments(ctx context.Context, q postgres.Querier, part string, linked *bool) error {
	row, err := db.New(q).BillPartHasPayments(ctx, part)
	if err != nil {
		return err
	}
	*linked = row
	return nil
}

func removeBillPart(ctx context.Context, q postgres.Querier, part string, id string) (pgconn.CommandTag, error) {
	return db.New(q).RemoveBillPart(ctx, db.RemoveBillPartParams{ArgPart: part, ArgID: id})
}

func readOrderPayments(ctx context.Context, q postgres.Querier, orderID string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadOrderPayments(ctx, orderID))
}

func readPaymentDetail(ctx context.Context, q postgres.Querier, paymentID string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadPaymentDetail(ctx, paymentID))
}
