package operations

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5/pgtype"
	"regexp"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"
	"food-truck-api-go/internal/shared"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const agentView = `jsonb_build_object('id',a.id,'name',a.name,'active',a.active,'lastSeenAt',a."lastSeenAt",'createdAt',a."createdAt",'updatedAt',a."updatedAt")`

const printReady = `p.active AND p.status='ACTIVE' AND a.active`

const printJoin = ` FROM printers p JOIN printer_agents a ON a.id=p."printerAgentId"`

const printView = `to_jsonb(j)||jsonb_build_object('printer',jsonb_build_object('name',p.name),
 'order',(SELECT jsonb_build_object('number',o.number,'type',o.type,
 'tables',coalesce((SELECT jsonb_agg(jsonb_build_object('table',jsonb_build_object('name',t.name,'number',t.number))) FROM order_tables l JOIN "tables" t ON t.id=l."tableId" WHERE l."orderId"=o.id),'[]'::jsonb)) FROM orders o WHERE o.id=j."orderId"))`

func (a *Service) agents(ctx context.Context) (any, error) {
	return readPrinterAgents(ctx, a.pool)
}

func (a *Service) printers(ctx context.Context, purpose string, printerAgentId string) (any, error) {
	return readPrinters(ctx, a.pool, purpose, printerAgentId)
}

func findPrinter(ctx context.Context, q postgres.Querier, printer, purpose string) (string, error) {
	if printer != "" {
		if _, err := uuid.Parse(printer); err != nil {
			return "", apperror.Bad("printerId must be a UUID")
		}
	}
	var id string
	err := findEligiblePrinter(ctx, q, printer, purpose, &id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", apperror.Missing("No hay una impresora activa asignada a un agente")
	}
	return id, err
}

var agentTokenPattern = regexp.MustCompile("(?i)^[a-f0-9]{64}$")

func authenticateAgent(ctx context.Context, q postgres.Querier, token string) (string, error) {
	if !agentTokenPattern.MatchString(token) {
		return "", apperror.Unauthorized("Unauthorized")
	}
	id, err := db.New(q).TouchActivePrinterAgent(ctx, shared.HashToken(token))
	if errors.Is(err, pgx.ErrNoRows) {
		return "", apperror.Unauthorized("Unauthorized")
	}
	return id, err
}

func (a *Service) findPrintJob(ctx context.Context, id string) (any, error) {
	return readPrintJob(ctx, a.pool, id)
}

func writePrinterAgent(ctx context.Context, q postgres.Querier, id string, b shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "printer_agents", id, b, true)
}

func readPrinterAgent(ctx context.Context, q postgres.Querier, id string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadPrinterAgent(ctx, id))
}

func lockPrinter(ctx context.Context, q postgres.Querier, id string) (any, error) {
	return postgres.JSONResult(db.New(q).LockPrinter(ctx, id))
}

func writePrinter(ctx context.Context, q postgres.Querier, id string, b shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "printers", id, b, true)
}

func readPrinter(ctx context.Context, q postgres.Querier, saved string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadPrinter(ctx, saved))
}

func lockPrinterHistory(ctx context.Context, q postgres.Querier, id string, name *string, jobs *bool) error {
	row, err := db.New(q).LockPrinterHistory(ctx, id)
	if err != nil {
		return err
	}
	*name = row.Name
	*jobs = row.Exists
	return nil
}

func deletePrinterRecord(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).DeletePrinterRecord(ctx, id)
}

func readPrintJobPage(ctx context.Context, q postgres.Querier, status string, orderID string, number int, ticket int, limit int, offset int) (any, error) {
	return postgres.JSONResult(db.New(q).ReadPrintJobPage(ctx, db.ReadPrintJobPageParams{ArgLimit: int32(limit), ArgOffset: int32(offset), ArgStatus: status, ArgOrderID: orderID, ArgNumber: int32(number), ArgTicket: int32(ticket)}))
}

func claimPendingPrintJob(ctx context.Context, q postgres.Querier, agentID string, jobID *string, printerID *string, orderID **string, kind *string, status *string, attempt *int, payload *json.RawMessage, printer *json.RawMessage, ownerID **string) error {
	row, err := db.New(q).ClaimPendingPrintJob(ctx, agentID)
	if err != nil {
		return err
	}
	*jobID = row.JID
	*printerID = row.JPrinterId
	*orderID = postgres.UUIDString(row.OrderId)
	*kind = string(row.Type)
	*status = string(row.Status)
	*attempt = int(row.Attempts)
	*payload = json.RawMessage(row.Payload)
	*printer = json.RawMessage(row.ToJsonb)
	*ownerID = postgres.UUIDString(row.CreatedById)
	return nil
}

func updatePrintJobResult(ctx context.Context, q postgres.Querier, jobID string, attempt int, agentID string, result string, failure any, savedID *string, printerID *string, orderID **string, kind *string, status *string, ownerID **string) error {
	var failureText pgtype.Text
	if err := failureText.Scan(failure); err != nil {
		return err
	}
	row, err := db.New(q).UpdatePrintJobResult(ctx, db.UpdatePrintJobResultParams{JobID: jobID, Attempt: int64(attempt), AgentID: agentID, Result: db.PrintJobStatus(result), Failure: failureText})
	if err != nil {
		return err
	}
	*savedID, *printerID, *orderID = row.ID, row.PrinterID, postgres.UUIDString(row.OrderId)
	*kind, *status, *ownerID = string(row.Type), string(row.Status), postgres.UUIDString(row.OwnerID)
	return nil
}

func hasRecordedPrintResult(ctx context.Context, q postgres.Querier, id string, attempt int, agent string, status string, same *bool) error {
	row, err := db.New(q).HasRecordedPrintResult(ctx, db.HasRecordedPrintResultParams{ArgID: id, ArgAttempt: int32(attempt), ArgAgent: agent, ArgStatus: db.PrintJobStatus(status)})
	if err != nil {
		return err
	}
	*same = row
	return nil
}

func findRetryablePrebill(ctx context.Context, q postgres.Querier, id string, existing *string) error {
	row, err := db.New(q).FindRetryablePrebill(ctx, id)
	if err != nil {
		return err
	}
	*existing = row
	return nil
}

func listEligibleRetryPrinters(ctx context.Context, q postgres.Querier, existing string) (any, error) {
	return postgres.JSONResult(db.New(q).ListEligibleRetryPrinters(ctx, existing))
}

func lockRetryPrintJob(ctx context.Context, q postgres.Querier, jobID string, savedID *string, printerID *string, orderID **string, kind *string, status *string, errorText *string, ownerID **string) error {
	row, err := db.New(q).LockRetryPrintJob(ctx, jobID)
	if err != nil {
		return err
	}
	*savedID = row.JID
	*printerID = row.JPrinterId
	*orderID = postgres.UUIDString(row.OrderId)
	*kind = string(row.Type)
	*status = string(row.Status)
	*errorText = row.Error
	*ownerID = postgres.UUIDString(row.CreatedById)
	return nil
}

func resetRetryPrintJob(ctx context.Context, q postgres.Querier, id string, printer string) (any, error) {
	return postgres.JSONResult(db.New(q).ResetRetryPrintJob(ctx, db.ResetRetryPrintJobParams{ArgPrinter: printer, ArgID: id}))
}

func readCommandPayload(ctx context.Context, q postgres.Querier, jobID string, payload *commandPayload) error {
	data, err := db.New(q).ReadCommandPayload(ctx, jobID)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, payload)
}

func insertPrintJob(ctx context.Context, q postgres.Querier, jobID string, key string, printerID string, orderID string, kind string, payload any) (any, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return postgres.JSONResult(db.New(q).InsertPrintJob(ctx, db.InsertPrintJobParams{JobID: jobID, DocumentKey: key, PrinterID: printerID, OrderID: orderID, Kind: db.PrintJobType(kind), JobPayload: data}))
}

func insertJob(ctx context.Context, q postgres.Querier, id, key, printer, order, kind, actor string, payload any) (any, error) {
	v, err := insertPrintJob(ctx, q, id, key, printer, order, kind, payload)
	if err != nil {
		return nil, err
	}
	return v, postgres.RecordAudit(ctx, q, "PRINT", "PrintJob", id, actor, kind)
}

func readPrinterAgents(ctx context.Context, q postgres.Querier) (any, error) {
	return postgres.JSONResult(db.New(q).ReadPrinterAgents(ctx))
}

func readPrinters(ctx context.Context, q postgres.Querier, purpose string, agentID string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadPrinters(ctx, db.ReadPrintersParams{ArgPurpose: purpose, ArgAgentID: agentID}))
}

func findEligiblePrinter(ctx context.Context, q postgres.Querier, printerID string, purpose string, chosen *string) error {
	row, err := db.New(q).FindEligiblePrinter(ctx, db.FindEligiblePrinterParams{ArgPrinterID: printerID, ArgPurpose: purpose})
	if err != nil {
		return err
	}
	*chosen = row
	return nil
}

func readPrintJob(ctx context.Context, q postgres.Querier, jobID string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadPrintJob(ctx, jobID))
}
