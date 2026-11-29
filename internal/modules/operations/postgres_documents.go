package operations

import (
	"context"
	"encoding/json"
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
	rows, err := db.New(q).ListDocumentPayments(ctx, db.ListDocumentPaymentsParams{OrderID: order, PartID: part})
	if err != nil {
		return nil, err
	}
	var result []documentPayment
	for _, row := range rows {
		p := documentPayment{id: row.ID, method: row.Method, amount: row.Amount, person: row.Person, paidAt: row.PaidAt.Time}
		if row.Received != "" {
			p.received = &row.Received
		}
		if row.ChangeAmount != "" {
			p.change = &row.ChangeAmount
		}
		if row.Reference.Valid {
			p.reference = &row.Reference.String
		}
		if row.PartName.Valid {
			p.partName = &row.PartName.String
		}
		result = append(result, p)
	}
	return result, nil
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
	value, err := db.New(q).ReadPaymentRemainder(ctx, id)
	if err != nil {
		return err
	}
	*pending = nil
	if value != "" {
		*pending = &value
	}
	return nil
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
	row, err := db.New(q).ReadPrintedReceipt(ctx, jobID)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(row.Payload, data); err != nil {
		return err
	}
	*orderID, *kind, *key, *status = row.OrderID, string(row.Type), row.DocumentKey, string(row.Status)
	return nil
}
