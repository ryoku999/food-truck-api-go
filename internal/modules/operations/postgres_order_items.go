package operations

import (
	"context"
	"encoding/json"
	"time"

	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func lockOrderItem(ctx context.Context, q postgres.Querier, itemID string, orderID string, status *string, productID *string, variantID **string, quantity *int, notes **string) error {
	row, err := db.New(q).LockOrderItem(ctx, db.LockOrderItemParams{ArgItemID: itemID, ArgOrderID: orderID})
	if err != nil {
		return err
	}
	*status = string(row.Status)
	*productID = row.Column2
	*variantID = postgres.UUIDString(row.ProductVariantId)
	*quantity = int(row.Quantity)
	*notes = nil
	if row.Notes.Valid {
		*notes = &row.Notes.String
	}
	return nil
}

func deleteOrderItem(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).DeleteOrderItem(ctx, id)
}

func splitCancelledItem(ctx context.Context, q postgres.Querier, id string, count int, actor string, reason string, cancelled *string) error {
	row, err := db.New(q).SplitCancelledItem(ctx, db.SplitCancelledItemParams{ArgCount: int32(count), ArgActor: actor, ArgReason: pgtype.Text{String: reason, Valid: true}, ArgID: id})
	if err != nil {
		return err
	}
	*cancelled = row
	return nil
}

func cancelOrderItem(ctx context.Context, q postgres.Querier, id string, actor string, reason string) (pgconn.CommandTag, error) {
	return db.New(q).CancelOrderItem(ctx, db.CancelOrderItemParams{ArgActor: actor, ArgReason: pgtype.Text{String: reason, Valid: true}, ArgID: id})
}

func updateItemQuantity(ctx context.Context, q postgres.Querier, itemID string, quantity int, notes any) (pgconn.CommandTag, error) {
	return q.Exec(ctx, `UPDATE order_items SET quantity=$2,notes=$3,subtotal=("unitPrice"+"modifiersPrice")*$2,"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`, itemID, quantity, notes)
}

func readItemModifierIDs(ctx context.Context, q postgres.Querier, id string, selected *json.RawMessage) error {
	row, err := db.New(q).ReadItemModifierIDs(ctx, id)
	if err != nil {
		return err
	}
	*selected = json.RawMessage(row)
	return nil
}

func readItemComboSelections(ctx context.Context, q postgres.Querier, id string, selected *json.RawMessage) error {
	row, err := db.New(q).ReadItemComboSelections(ctx, id)
	if err != nil {
		return err
	}
	*selected = json.RawMessage(row)
	return nil
}

func readItemProduct(ctx context.Context, q postgres.Querier, productID string, name *string, price *string, area *string, available *bool) error {
	row, err := db.New(q).ReadItemProduct(ctx, productID)
	if err != nil {
		return err
	}
	*name = row.Name
	*price = row.PBasePrice
	*area = row.Column3
	*available = row.Column4.Bool
	return nil
}

func readItemVariant(ctx context.Context, q postgres.Querier, variantID string, productID string, name **string, price *string, available *bool) error {
	row, err := db.New(q).ReadItemVariant(ctx, db.ReadItemVariantParams{ArgVariantID: variantID, ArgProductID: productID})
	if err != nil {
		return err
	}
	*name = &row.Name
	*price = row.Price
	*available = row.Column3.Bool
	return nil
}

func listSelectedModifiers(ctx context.Context, q postgres.Querier, productID string, optionIDs []string) ([]db.ListSelectedModifiersRow, error) {
	return db.New(q).ListSelectedModifiers(ctx, db.ListSelectedModifiersParams{ArgProductID: productID, ArgOptionIDs: optionIDs})
}

func validateModifierCounts(ctx context.Context, q postgres.Querier, product string, ids []string, valid *bool) error {
	row, err := db.New(q).ValidateModifierCounts(ctx, db.ValidateModifierCountsParams{ArgIds: ids, ArgProduct: product})
	if err != nil {
		return err
	}
	*valid = row
	return nil
}

func listProductComboGroups(ctx context.Context, q postgres.Querier, productID string) ([]db.ListProductComboGroupsRow, error) {
	return db.New(q).ListProductComboGroups(ctx, productID)
}

func listSelectedComboItems(ctx context.Context, q postgres.Querier, groupID string, optionIDs []string) ([]db.ListSelectedComboItemsRow, error) {
	return db.New(q).ListSelectedComboItems(ctx, db.ListSelectedComboItemsParams{ArgGroupID: groupID, ArgOptionIDs: optionIDs})
}

func writeOrderItem(ctx context.Context, q postgres.Querier, id string, b shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "order_items", id, b, true)
}

func deleteItemModifiers(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).DeleteItemModifiers(ctx, id)
}

func deleteItemCombos(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).DeleteItemCombos(ctx, id)
}

func insertItemModifier(ctx context.Context, q postgres.Querier, itemID string, optionID string, group string, option string, price string) (pgconn.CommandTag, error) {
	return db.New(q).InsertItemModifier(ctx, db.InsertItemModifierParams{ArgItemID: itemID, ArgOptionID: optionID, ArgGroup: group, ArgOption: option, ArgPrice: price})
}

func insertItemComboSelection(ctx context.Context, q postgres.Querier, itemID string, comboItemID string, group string, product string, price string) (pgconn.CommandTag, error) {
	return db.New(q).InsertItemComboSelection(ctx, db.InsertItemComboSelectionParams{ArgItemID: itemID, ArgComboItemID: comboItemID, ArgGroup: group, ArgProduct: product, ArgPrice: price})
}

func checkDraftItemAvailability(ctx context.Context, q postgres.Querier, id string, count *int, available *bool) error {
	row, err := db.New(q).CheckDraftItemAvailability(ctx, id)
	if err != nil {
		return err
	}
	*count = int(row.Count)
	*available = row.Column2
	return nil
}

func countOrderTables(ctx context.Context, q postgres.Querier, orderID string, count *int) error {
	row, err := db.New(q).CountOrderTables(ctx, orderID)
	if err != nil {
		return err
	}
	*count = int(row)
	return nil
}

func nextOrderRound(ctx context.Context, q postgres.Querier, id string, sent *time.Time, round *int) error {
	row, err := db.New(q).NextOrderRound(ctx, id)
	if err != nil {
		return err
	}
	*sent = row.Column1.Time
	*round = int(row.Column2)
	return nil
}

func markDraftItemsSent(ctx context.Context, q postgres.Querier, id string, sent time.Time) (pgconn.CommandTag, error) {
	return db.New(q).MarkDraftItemsSent(ctx, db.MarkDraftItemsSentParams{ArgSent: pgtype.Timestamp{Time: sent, Valid: true}, ArgID: id})
}

func markOrderSent(ctx context.Context, q postgres.Querier, id string, sent time.Time, notes any) (pgconn.CommandTag, error) {
	return q.Exec(ctx, `UPDATE orders SET status='SENT',"sentAt"=coalesce("sentAt",$2),notes=coalesce($3,notes),"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`, id, sent, notes)
}

func occupyOrderTables(ctx context.Context, q postgres.Querier, orderID string) ([]string, error) {
	return db.New(q).OccupyOrderTables(ctx, orderID)
}

func listSelectedComboAreas(ctx context.Context, q postgres.Querier, orderID string, sentAt time.Time) ([]db.ListSelectedComboAreasRow, error) {
	return db.New(q).ListSelectedComboAreas(ctx, db.ListSelectedComboAreasParams{ArgOrderID: orderID, ArgSentAt: pgtype.Timestamp{Time: sentAt, Valid: true}})
}

func listCommandPrinters(ctx context.Context, q postgres.Querier, printerIDs *[]string) error {
	row, err := db.New(q).ListCommandPrinters(ctx)
	if err != nil {
		return err
	}
	*printerIDs = row
	return nil
}

func insertCommandJob(ctx context.Context, q postgres.Querier, documentKey string, printerID string, orderID string, kind string, payload commandPayload, jobID *string) error {
	return q.QueryRow(ctx, `INSERT INTO print_jobs ("documentKey","printerId","orderId",type,payload) VALUES ($1,$2,$3,$4,$5) RETURNING id::text`, documentKey, printerID, orderID, kind, payload).Scan(jobID)
}

func lockJobsForItem(ctx context.Context, q postgres.Querier, itemID string) ([]db.LockJobsForItemRow, error) {
	return db.New(q).LockJobsForItem(ctx, itemID)
}

func readCommandItemQuantity(ctx context.Context, q postgres.Querier, itemID string, quantity *int, active *bool) error {
	row, err := db.New(q).ReadCommandItemQuantity(ctx, itemID)
	if err != nil {
		return err
	}
	*quantity = int(row.Quantity)
	*active = row.Column2
	return nil
}

func cancelPrintJob(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).CancelPrintJob(ctx, id)
}

func writeCommandPayload(ctx context.Context, q postgres.Querier, jobID string, payload commandPayload) (pgconn.CommandTag, error) {
	return q.Exec(ctx, `UPDATE print_jobs SET payload=$2 WHERE id=$1`, jobID, payload)
}

func copyCancelledItemDetails(ctx context.Context, q postgres.Querier, itemID, cancelledID string, count int) error {
	if err := db.New(q).CopyItemModifiers(ctx, db.CopyItemModifiersParams{ArgCancelledID: cancelledID, ArgItemID: itemID}); err != nil {
		return err
	}
	if err := db.New(q).CopyItemComboSelections(ctx, db.CopyItemComboSelectionsParams{ArgCancelledID: cancelledID, ArgItemID: itemID}); err != nil {
		return err
	}
	return db.New(q).DecreaseOrderItemQuantity(ctx, db.DecreaseOrderItemQuantityParams{ArgCount: int32(count), ArgItemID: itemID})
}

func readPendingCommands(ctx context.Context, q postgres.Querier, item string) (map[string]commandPayload, error) {
	jobs, err := lockJobsForItem(ctx, q, item)
	if err != nil {
		return nil, err
	}
	pending := make(map[string]commandPayload, len(jobs))
	for _, job := range jobs {
		var payload commandPayload
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return nil, err
		}
		pending[job.ID] = payload
	}
	return pending, nil
}
