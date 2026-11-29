package operations

import (
	"context"
	"time"

	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type documentPayment struct {
	id, method, amount, person            string
	received, change, reference, partName *string
	paidAt                                time.Time
}

func documentPayments(ctx context.Context, q postgres.Querier, order, part string) ([]documentPayment, error) {
	rows, err := q.Query(ctx, `SELECT p.id::text,m.name,p.amount::text,coalesce(nullif(concat_ws(' ',u."firstName",u."lastName"),''),u.username,''),
 p."receivedAmount"::text,p."changeAmount"::text,p.reference,b.name,p."paidAt"
 FROM payments p JOIN payment_methods m ON m.id=p."paymentMethodId" LEFT JOIN users u ON u.id=p."userId" LEFT JOIN bill_parts b ON b.id=p."billPartId"
 WHERE p."orderId"=$1 AND p.status='COMPLETED' AND ($2='' OR p."billPartId"=NULLIF($2,'')::uuid) ORDER BY p."paidAt",p.id`, order, part)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []documentPayment
	for rows.Next() {
		var p documentPayment
		if err := rows.Scan(&p.id, &p.method, &p.amount, &p.person, &p.received, &p.change, &p.reference, &p.partName, &p.paidAt); err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func readBusinessLogoLocation(ctx context.Context, q postgres.Querier, businessID string, bucket *string, key *string, size **int) error {
	row, err := db.New(q).ReadBusinessLogoLocation(ctx, businessID)
	if err != nil {
		return err
	}
	*bucket = row.Bucket
	*key = row.ObjectKey
	*size = nil
	if row.Size.Valid {
		value := int(row.Size.Int32)
		*size = &value
	}
	return nil
}

func readPaymentOrder(ctx context.Context, q postgres.Querier, id string, order *string) error {
	row, err := db.New(q).ReadPaymentOrder(ctx, id)
	if err != nil {
		return err
	}
	*order = row
	return nil
}

func readTicketBusiness(ctx context.Context, q postgres.Querier, name *string, document **string, address **string, phone **string) error {
	row, err := db.New(q).ReadTicketBusiness(ctx)
	if err != nil {
		return err
	}
	*name = row.Name
	*document = nil
	if row.DocumentNumber.Valid {
		*document = &row.DocumentNumber.String
	}
	*address = nil
	if row.Address.Valid {
		*address = &row.Address.String
	}
	*phone = nil
	if row.Phone.Valid {
		*phone = &row.Phone.String
	}
	return nil
}

func readBillPartTitle(ctx context.Context, q postgres.Querier, partID string, orderID string, name *string, amount *string) error {
	row, err := db.New(q).ReadBillPartTitle(ctx, db.ReadBillPartTitleParams{ArgPartID: partID, ArgOrderID: orderID})
	if err != nil {
		return err
	}
	*name = row.Name
	*amount = row.Total
	return nil
}

func listBillPartLines(ctx context.Context, q postgres.Querier, partID string) ([]db.ListBillPartLinesRow, error) {
	return db.New(q).ListBillPartLines(ctx, partID)
}

func readPaymentRemainder(ctx context.Context, q postgres.Querier, id string, pending **string) error {
	return q.QueryRow(ctx, `SELECT "pendingAfter"::text FROM payments WHERE id=$1`, id).Scan(pending)
}

func findMatchingPrintJob(ctx context.Context, q postgres.Querier, key string, keyPrefix string, includeTracked bool) (any, error) {
	return postgres.JSONResult(db.New(q).FindMatchingPrintJob(ctx, db.FindMatchingPrintJobParams{ArgKey: pgtype.Text{String: key, Valid: true}, ArgIncludeTracked: includeTracked, ArgKeyPrefix: pgtype.Text{String: keyPrefix, Valid: true}}))
}

func readTicketNumber(ctx context.Context, q postgres.Querier, numberKey string, number *int) error {
	row, err := db.New(q).ReadTicketNumber(ctx, numberKey)
	if err != nil {
		return err
	}
	*number = int(row)
	return nil
}

func reserveTicketNumber(ctx context.Context, q postgres.Querier, numberKey string, number *int) error {
	row, err := db.New(q).ReserveTicketNumber(ctx, numberKey)
	if err != nil {
		return err
	}
	*number = int(row)
	return nil
}

func linkPrintJobItem(ctx context.Context, q postgres.Querier, jobID string, itemID string) (pgconn.CommandTag, error) {
	return db.New(q).LinkPrintJobItem(ctx, db.LinkPrintJobItemParams{ArgJobID: jobID, ArgItemID: itemID})
}

func readPrintedReceipt(ctx context.Context, q postgres.Querier, jobID string, orderID *string, kind *string, key *string, status *string, data *struct {
	Lines       []string "json:\"lines\""
	Header      int      "json:\"headerLines\""
	Fingerprint string   "json:\"paymentFingerprint\""
}) error {
	return q.QueryRow(ctx, `SELECT o.id::text,j.type,coalesce(j."documentKey",''),o.status,j.payload FROM print_jobs j JOIN orders o ON o.id=j."orderId"
 WHERE j.id=$1 AND j.status='PRINTED' AND j.type IN ('CUSTOMER_TICKET','PART_TICKET')`, jobID).Scan(orderID, kind, key, status, data)
}
