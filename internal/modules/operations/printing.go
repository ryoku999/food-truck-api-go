package operations

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func agentToken() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

func (a *Service) saveAgent(ctx context.Context, b shared.Object, routeID string) (any, error) {
	var err error
	id := routeID
	required := ""
	if id == "" {
		required = "name"
	}
	if err = shared.ValidateFields(b, required); err != nil {
		return nil, err
	}
	var token string
	if id == "" {
		token, err = agentToken()
		if err != nil {
			return nil, err
		}
		b["tokenHash"] = shared.HashToken(token)
	}
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		id, err := writePrinterAgent(ctx, tx, id, b)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperror.Missing("Agente no encontrado")
		}
		if err != nil {
			return nil, err
		}
		v, err := readPrinterAgent(ctx, tx, id)
		if err != nil || token == "" {
			return v, err
		}
		o, err := asObject(v)
		if err != nil {
			return nil, err
		}
		o["token"] = token
		return o, nil
	})
}

func (a *Service) rotateAgent(ctx context.Context, routeID string) (any, error) {
	token, err := agentToken()
	if err != nil {
		return nil, err
	}
	id, err := writePrinterAgent(ctx, a.pool, routeID, shared.Object{"tokenHash": shared.HashToken(token), "lastSeenAt": nil})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.Missing("Agente no encontrado")
	}
	return shared.Object{"id": id, "token": token}, err
}

func (a *Service) savePrinter(ctx context.Context, b shared.Object, routeID string) (any, error) {
	var err error
	if err = shared.ValidateFields(b, ""); err != nil {
		return nil, err
	}
	id := routeID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		values := shared.Object{"active": true, "port": json.Number("9100"), "fallbackEnabled": false}
		if id != "" {
			v, err := lockPrinter(ctx, tx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, apperror.Missing("Impresora no encontrada")
			}
			if err != nil {
				return nil, err
			}
			values, err = asObject(v)
			if err != nil {
				return nil, err
			}
		}
		for _, k := range []string{"name", "purpose", "connectionType", "fallbackEnabled", "host", "port", "systemName", "active"} {
			if b[k] != nil {
				values[k] = b[k]
			}
		}
		kind, host, system := shared.String(values["connectionType"]), shared.Trim(values["host"]), shared.Trim(values["systemName"])
		fallback, ok := values["fallbackEnabled"].(bool)
		if !ok {
			return nil, apperror.Bad("fallbackEnabled must be a boolean value")
		}
		if shared.Trim(values["name"]) == "" || !shared.Contains([]string{"CASHIER", "GENERAL", "KITCHEN", "BAR"}, shared.String(values["purpose"])) || !shared.Contains([]string{"NETWORK_TCP", "SYSTEM_PRINTER"}, kind) {
			return nil, apperror.Bad("Indique nombre, propósito y tipo de conexión")
		}
		useNetwork, useSystem := kind == "NETWORK_TCP" || fallback, kind == "SYSTEM_PRINTER" || fallback
		if useNetwork && (host == "" || strings.ContainsAny(host, " /\t\r\n")) || useSystem && (system == "" || strings.HasPrefix(system, "-")) {
			return nil, apperror.Bad("Destino de impresión inválido")
		}
		b["name"], b["purpose"], b["connectionType"], b["fallbackEnabled"], b["active"] = shared.Trim(values["name"]), values["purpose"], kind, fallback, values["active"]
		b["status"] = "ACTIVE"
		if b["active"] == false {
			b["status"] = "INACTIVE"
		}
		b["host"], b["port"], b["systemName"] = nil, nil, nil
		if useNetwork {
			port := intValue(values["port"], 9100)
			if port < 1 || port > 65535 {
				return nil, apperror.Bad("Puerto inválido")
			}
			b["host"], b["port"] = host, port
		}
		if useSystem {
			b["systemName"] = system
		}
		if w := b["paperWidth"]; w != nil && !shared.Contains([]string{"58", "80"}, fmt.Sprint(w)) {
			return nil, apperror.Bad("paperWidth debe ser 58 u 80")
		}
		saved, err := writePrinter(ctx, tx, id, b)
		if err != nil {
			return nil, err
		}
		return readPrinter(ctx, tx, saved)
	})
}

func (a *Service) deletePrinter(ctx context.Context, routeID string, actorID string) (any, error) {
	id := routeID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		var name string
		var jobs bool
		err := lockPrinterHistory(ctx, tx, id, &name, &jobs)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperror.Missing("Impresora no encontrada")
		}
		if err != nil {
			return nil, err
		}
		if jobs {
			return nil, apperror.Conflict("No se puede borrar una impresora con trabajos históricos; desactívala para conservar el historial")
		}
		if _, err = deletePrinterRecord(ctx, tx, id); err != nil {
			return nil, err
		}
		return shared.Object{"id": id, "deleted": true}, postgres.RecordAudit(ctx, tx, "DELETE", "Printer", id, actorID, "Impresora eliminada: "+name)
	})
}

func (a *Service) listPrintJobs(ctx context.Context, params query.Values) (any, error) {
	limit, err := params.Int("limit", 30, 1, 100)
	if err != nil {
		return nil, err
	}
	offset, err := params.Int("offset", 0, 0, 10000000)
	if err != nil {
		return nil, err
	}
	number, err := params.Int("orderNumber", 0, 1, 2147483647)
	if err != nil {
		return nil, err
	}
	ticket, err := params.Int("ticketNumber", 0, 1, 2147483647)
	if err != nil {
		return nil, err
	}
	return readPrintJobPage(ctx, a.pool, params.Get("status"), params.Get("orderId"), number, ticket, limit, offset)
}

func bearer(header string) string {
	scheme, token, ok := strings.Cut(header, " ")
	if ok && strings.EqualFold(scheme, "Bearer") {
		return token
	}
	return ""
}

type printEvent struct {
	ID, Printer, Kind, Status string
	Order, Owner              *string
}

func (a *Service) printEvent(e printEvent) {
	if e.ID == "" {
		return
	}
	var owner string
	if e.Owner != nil && (e.Kind == "KITCHEN_COMMAND" || e.Kind == "BAR_COMMAND") {
		owner = *e.Owner
	}
	a.events.Emit("print-job.status.changed", shared.Object{"id": e.ID, "printerId": e.Printer, "orderId": e.Order, "type": e.Kind, "status": e.Status}, auth.Cashiers, owner)
}

func (a *Service) claimPrint(ctx context.Context, authorization string) (any, error) {
	token := bearer(authorization)
	var event printEvent
	var payload, printer json.RawMessage
	var attempt int
	found, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (bool, error) {
		agent, err := authenticateAgent(ctx, tx, token)
		if err != nil {
			return false, err
		}
		err = claimPendingPrintJob(ctx, tx, agent, &event.ID, &event.Printer, &event.Order, &event.Kind, &event.Status, &attempt, &payload, &printer, &event.Owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return shared.Object{"job": nil}, nil
	}
	a.printEvent(event)
	job := shared.Object{"id": event.ID, "attempt": attempt, "payload": payload, "printer": printer}
	if shared.Contains([]string{"PREBILL", "CUSTOMER_TICKET", "PART_TICKET"}, event.Kind) {
		if logo, _ := a.businessLogoData(ctx); len(logo) > 0 {
			job["logoImage"] = logo
		}
	}
	if event.Kind == "CUSTOMER_TICKET" || event.Kind == "PART_TICKET" {
		data, err := asObject(payload)
		if err == nil && shared.String(data["paymentFingerprint"]) != "" {
			if u := receiptURL(event.ID); u != "" {
				job["receiptUrl"] = u
			}
		}
	}
	return shared.Object{"job": job}, nil
}

func (a *Service) printResult(ctx context.Context, b shared.Object, routeID string, authorization string) (any, error) {
	var err error
	status, attempt := shared.String(b["status"]), intValue(b["attempt"], 0)
	if attempt < 1 || !shared.Contains([]string{"PRINTED", "FAILED"}, status) {
		return nil, apperror.Bad("Resultado de impresión inválido")
	}
	var failure any
	if status == "FAILED" {
		prefix := "UNCERTAIN: "
		if b["safeToRetry"] == true {
			prefix = "RETRYABLE: "
		}
		reason := shared.String(b["error"])
		if reason == "" {
			reason = "Error de impresión"
		}
		if len(reason) > 1000 {
			return nil, apperror.Bad("error supera el límite permitido")
		}
		failure = prefix + reason
	}
	id, token := routeID, bearer(authorization)
	event, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (printEvent, error) {
		var e printEvent
		agent, err := authenticateAgent(ctx, tx, token)
		if err != nil {
			return e, err
		}
		err = updatePrintJobResult(ctx, tx, id, attempt, agent, status, failure, &e.ID, &e.Printer, &e.Order, &e.Kind, &e.Status, &e.Owner)
		if !errors.Is(err, pgx.ErrNoRows) {
			return e, err
		}
		var same bool
		err = hasRecordedPrintResult(ctx, tx, id, attempt, agent, status, &same)
		if err == nil && !same {
			return e, apperror.Conflict("Intento de impresión no vigente")
		}
		return e, err
	})
	if err != nil {
		return nil, err
	}
	a.printEvent(event)
	return shared.Object{"ok": true}, nil
}

func (a *Service) retryPrinters(ctx context.Context, routeID string) (any, error) {
	id := routeID
	var existing string
	err := findRetryablePrebill(ctx, a.pool, id, &existing)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.Conflict("La precuenta no admite un reintento seguro")
	}
	if err != nil {
		return nil, err
	}
	return listEligibleRetryPrinters(ctx, a.pool, existing)
}

func (a *Service) retryPrint(ctx context.Context, b shared.Object, routeID string, actorID string) (any, error) {
	var err error
	next := shared.String(b["printerId"])
	id := routeID
	var event printEvent
	result, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		var errorText string
		err := lockRetryPrintJob(ctx, tx, id, &event.ID, &event.Printer, &event.Order, &event.Kind, &event.Status, &errorText, &event.Owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperror.Conflict("El trabajo no está pendiente de recuperación")
		}
		if err != nil {
			return nil, err
		}
		command := shared.Contains([]string{"KITCHEN_COMMAND", "BAR_COMMAND"}, event.Kind)
		confirmed := command && b["confirmedMissingPaper"] == true && strings.HasPrefix(errorText, "UNCERTAIN: ")
		if !confirmed && !strings.HasPrefix(errorText, "RETRYABLE: ") {
			return nil, apperror.Conflict("El trabajo no admite un reintento seguro")
		}
		printer := event.Printer
		purpose := ""
		if next != "" {
			if event.Kind != "PREBILL" || next == printer {
				return nil, apperror.Bad("Selecciona otra impresora para la precuenta")
			}
			printer = next
			purpose = "CASHIER"
		}
		if _, err = findPrinter(ctx, tx, printer, purpose); err != nil {
			return nil, apperror.Conflict("La impresora elegida no está disponible")
		}
		if command {
			changed, err := rebuildCommand(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if !changed {
				return nil, apperror.Conflict("La comanda ya no tiene productos por imprimir")
			}
		}
		event.Printer, event.Status = printer, "PENDING"
		if err = postgres.RecordAudit(ctx, tx, "PRINT", "PrintJob", id, actorID, "Reintento de impresión"); err != nil {
			return nil, err
		}
		return resetRetryPrintJob(ctx, tx, id, printer)
	})
	if err != nil {
		return nil, err
	}
	a.printEvent(event)
	a.events.WakeWorkers()
	return result, nil
}

func rebuildCommand(ctx context.Context, q pgx.Tx, id string) (bool, error) {
	var p commandPayload
	if err := readCommandPayload(ctx, q, id, &p); err != nil {
		return false, err
	}
	var current []commandItem
	for _, c := range p.Items {
		var active bool
		if err := readCommandItemQuantity(ctx, q, c.ID, &c.Quantity, &active); err != nil {
			return false, err
		}
		if active {
			current = append(current, c)
		}
	}
	if len(current) == 0 {
		return false, nil
	}
	p.Items = current
	p.render()
	_, err := writeCommandPayload(ctx, q, id, p)
	return err == nil, err
}

func (a *Service) testPrinter(ctx context.Context, b shared.Object, routeID string, actorID string) (any, error) {
	var err error
	message := shared.Trim(b["message"])
	if message == "" {
		message = "Prueba de impresión"
	}
	if len(message) > 300 {
		return nil, apperror.Bad("message supera el límite permitido")
	}
	v, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		printer, err := findPrinter(ctx, tx, routeID, "")
		if err != nil {
			return nil, err
		}
		return insertJob(ctx, tx, uuid.NewString(), "", printer, "", "TEST", actorID, shared.Object{"lines": []string{"PRUEBA DE IMPRESIÓN", message}, "headerLines": 1})
	})
	if err == nil {
		a.events.WakeWorkers()
	}
	return v, err
}
