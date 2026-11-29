package reports

import (
	"context"
	"time"

	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"

	"github.com/jackc/pgx/v5/pgtype"
)

const reportWindow = `WITH records AS (
 SELECT p."orderId",o."createdById",p."paidAt",p.status,p.amount,o.status AS order_status,
 m.id,m.code,m.name,u.username
 FROM payments p JOIN orders o ON o.id=p."orderId" JOIN payment_methods m ON m.id=p."paymentMethodId"
 LEFT JOIN users u ON u.id=o."createdById"
 WHERE p."paidAt">=$1 AND p."paidAt"<$2 AND p.status IN ('COMPLETED','CANCELLED','REFUNDED')
 )`

const countedPayment = `status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')`

const reportTotals = `jsonb_build_object(
 'collected',coalesce(sum(amount) FILTER(WHERE ` + countedPayment + `),0)::numeric(18,2)::text,
 'cancelled',coalesce(sum(amount) FILTER(WHERE status='CANCELLED'),0)::numeric(18,2)::text,
 'refunded',coalesce(sum(amount) FILTER(WHERE status='REFUNDED'),0)::numeric(18,2)::text,
 'paymentCount',count(*) FILTER(WHERE ` + countedPayment + `),
 'orderCount',count(DISTINCT "orderId") FILTER(WHERE ` + countedPayment + `))`

func readDashboardReport(ctx context.Context, q postgres.Querier, start, end time.Time) (any, error) {
	return postgres.JSONResult(db.New(q).ReadDashboardReport(ctx, db.ReadDashboardReportParams{ArgStart: pgtype.Timestamp{Time: start, Valid: true}, ArgEnd: pgtype.Timestamp{Time: end, Valid: true}}))
}

func readSalesReport(ctx context.Context, q postgres.Querier, start, end time.Time, groupBy string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadSalesReport(ctx, db.ReadSalesReportParams{ArgGroupBy: groupBy, ArgStart: pgtype.Timestamp{Time: start, Valid: true}, ArgEnd: pgtype.Timestamp{Time: end, Valid: true}}))
}

func readProductReport(ctx context.Context, q postgres.Querier, start, end time.Time, limit int) (any, error) {
	return postgres.JSONResult(db.New(q).ReadProductReport(ctx, db.ReadProductReportParams{ArgStart: pgtype.Timestamp{Time: start, Valid: true}, ArgEnd: pgtype.Timestamp{Time: end, Valid: true}, ArgLimit: int32(limit)}))
}

func readWaiterReport(ctx context.Context, q postgres.Querier, start, end time.Time) (any, error) {
	return postgres.JSONResult(db.New(q).ReadWaiterReport(ctx, db.ReadWaiterReportParams{ArgStart: pgtype.Timestamp{Time: start, Valid: true}, ArgEnd: pgtype.Timestamp{Time: end, Valid: true}}))
}

func readPaymentMethodReport(ctx context.Context, q postgres.Querier, start, end time.Time) (any, error) {
	return postgres.JSONResult(db.New(q).ReadPaymentMethodReport(ctx, db.ReadPaymentMethodReportParams{ArgStart: pgtype.Timestamp{Time: start, Valid: true}, ArgEnd: pgtype.Timestamp{Time: end, Valid: true}}))
}

func readCashSessionsReport(ctx context.Context, q postgres.Querier, start, end time.Time, registerID string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadCashSessionsReport(ctx, db.ReadCashSessionsReportParams{ArgStart: pgtype.Timestamp{Time: start, Valid: true}, ArgEnd: pgtype.Timestamp{Time: end, Valid: true}, ArgRegisterID: registerID}))
}
