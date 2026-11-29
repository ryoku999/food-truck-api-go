package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const agentView = `jsonb_build_object('id',a.id,'name',a.name,'active',a.active,'lastSeenAt',a."lastSeenAt",'createdAt',a."createdAt",'updatedAt',a."updatedAt")`
const printReady = `p.active AND p.status='ACTIVE' AND a.active`
const printJoin = ` FROM printers p JOIN printer_agents a ON a.id=p."printerAgentId"`
const printView = `to_jsonb(j)||jsonb_build_object('printer',jsonb_build_object('name',p.name),
 'order',(SELECT jsonb_build_object('number',o.number,'type',o.type,
 'tables',coalesce((SELECT jsonb_agg(jsonb_build_object('table',jsonb_build_object('name',t.name,'number',t.number))) FROM order_tables l JOIN "tables" t ON t.id=l."tableId" WHERE l."orderId"=o.id),'[]'::jsonb)) FROM orders o WHERE o.id=j."orderId"))`

func (a *application) printRoutes(r fiber.Router) {
	route(r, "GET", "/public/receipt", 200, a.publicReceipt)
	route(r, "GET", "/printers", 200, a.printers, a.auth(managers))
	route(r, "POST", "/printers", 201, a.savePrinter, a.auth(managers))
	route(r, "PATCH", "/printers/:id", 200, a.savePrinter, a.auth(managers))
	route(r, "DELETE", "/printers/:id", 200, a.deletePrinter, a.auth(managers))
	route(r, "POST", "/printers/:id/test", 201, a.testPrinter, a.auth(managers))
	route(r, "GET", "/printer-agents", 200, a.agents, a.auth(managers))
	route(r, "POST", "/printer-agents", 201, a.saveAgent, a.auth("ADMIN"))
	route(r, "PATCH", "/printer-agents/:id", 200, a.saveAgent, a.auth("ADMIN"))
	route(r, "POST", "/printer-agents/:id/rotate-token", 201, a.rotateAgent, a.auth("ADMIN"))
	route(r, "GET", "/print-jobs", 200, a.printJobs, a.auth(cashiers))
	route(r, "GET", "/print-jobs/:id", 200, func(c fiber.Ctx) (any, error) {
		return readJSON(c.Context(), a.pool, `SELECT `+printView+` FROM print_jobs j JOIN printers p ON p.id=j."printerId" WHERE j.id=$1`, c.Params("id"))
	}, a.auth(cashiers))
	route(r, "GET", "/print-jobs/:id/retry-printers", 200, a.retryPrinters, a.auth(cashiers))
	route(r, "POST", "/print-jobs/:id/retry", 201, a.retryPrint, a.auth(cashiers))
	for _, x := range []struct{ path, kind string }{
		{"/orders/:id/print-prebill", "PREBILL"}, {"/orders/:id/print-ticket", "CUSTOMER_TICKET"},
		{"/payments/:id/print-receipt", "PAYMENT_RECEIPT"}, {"/orders/:id/bill-parts/:partId/print-ticket", "PART_TICKET"},
	} {
		route(r, "POST", x.path, 201, func(c fiber.Ctx) (any, error) { return a.printDocument(c, x.kind) }, a.auth(cashiers))
	}
	route(r, "POST", "/printer-worker/claim", 201, a.claimPrint)
	route(r, "POST", "/printer-worker/jobs/:id/result", 201, a.printResult)
}

func (a *application) agents(c fiber.Ctx) (any, error) {
	return readJSON(c.Context(), a.pool, `SELECT coalesce(jsonb_agg(`+agentView+`||jsonb_build_object('online',a.active AND a."lastSeenAt" IS NOT NULL AND a."lastSeenAt">CURRENT_TIMESTAMP-interval '30 seconds') ORDER BY a.name,a.id),'[]'::jsonb) FROM printer_agents a`)
}
func agentToken() (string, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}
func (a *application) saveAgent(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "name", "active")
	if err != nil {
		return nil, err
	}
	id := c.Params("id")
	required := ""
	if id == "" {
		required = "name"
	}
	if err = validateCatalog(b, required); err != nil {
		return nil, err
	}
	var token string
	if id == "" {
		token, err = agentToken()
		if err != nil {
			return nil, err
		}
		b["tokenHash"] = hashToken(token)
	}
	ctx := c.Context()
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		id, err := writeCatalog(ctx, tx, "printer_agents", id, b, true)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, missing("Agente no encontrado")
		}
		if err != nil {
			return nil, err
		}
		v, err := readJSON(ctx, tx, `SELECT `+agentView+` FROM printer_agents a WHERE a.id=$1`, id)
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
func (a *application) rotateAgent(c fiber.Ctx) (any, error) {
	token, err := agentToken()
	if err != nil {
		return nil, err
	}
	id, err := writeCatalog(c.Context(), a.pool, "printer_agents", c.Params("id"), object{"tokenHash": hashToken(token), "lastSeenAt": nil}, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("Agente no encontrado")
	}
	return object{"id": id, "token": token}, err
}
func (a *application) printers(c fiber.Ctx) (any, error) {
	return readJSON(c.Context(), a.pool, `SELECT coalesce(jsonb_agg(to_jsonb(p) ORDER BY p.name,p.id),'[]'::jsonb)
  FROM printers p WHERE ($1='' OR p.purpose::text=$1) AND (NULLIF($2,'') IS NULL OR p."printerAgentId"=NULLIF($2,'')::uuid)`, c.Query("purpose"), c.Query("printerAgentId"))
}
func (a *application) savePrinter(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "name", "purpose", "connectionType", "fallbackEnabled", "host", "port", "systemName", "paperWidth", "printerAgentId", "productionAreaId", "active")
	if err != nil {
		return nil, err
	}
	if err = validateCatalog(b, ""); err != nil {
		return nil, err
	}
	ctx, id := c.Context(), c.Params("id")
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		values := object{"active": true, "port": json.Number("9100"), "fallbackEnabled": false}
		if id != "" {
			v, err := readJSON(ctx, tx, `SELECT to_jsonb(p) FROM printers p WHERE id=$1 FOR UPDATE`, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, missing("Impresora no encontrada")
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
		kind, host, system := str(values["connectionType"]), trim(values["host"]), trim(values["systemName"])
		fallback, ok := values["fallbackEnabled"].(bool)
		if !ok {
			return nil, bad("fallbackEnabled must be a boolean value")
		}
		if trim(values["name"]) == "" || !has([]string{"CASHIER", "GENERAL", "KITCHEN", "BAR"}, str(values["purpose"])) || !has([]string{"NETWORK_TCP", "SYSTEM_PRINTER"}, kind) {
			return nil, bad("Indique nombre, propósito y tipo de conexión")
		}
		useNetwork, useSystem := kind == "NETWORK_TCP" || fallback, kind == "SYSTEM_PRINTER" || fallback
		if useNetwork && (host == "" || strings.ContainsAny(host, " /\t\r\n")) || useSystem && (system == "" || strings.HasPrefix(system, "-")) {
			return nil, bad("Destino de impresión inválido")
		}
		b["name"], b["purpose"], b["connectionType"], b["fallbackEnabled"], b["active"] = trim(values["name"]), values["purpose"], kind, fallback, values["active"]
		b["status"] = "ACTIVE"
		if b["active"] == false {
			b["status"] = "INACTIVE"
		}
		b["host"], b["port"], b["systemName"] = nil, nil, nil
		if useNetwork {
			port := intValue(values["port"], 9100)
			if port < 1 || port > 65535 {
				return nil, bad("Puerto inválido")
			}
			b["host"], b["port"] = host, port
		}
		if useSystem {
			b["systemName"] = system
		}
		if w := b["paperWidth"]; w != nil && !has([]string{"58", "80"}, fmt.Sprint(w)) {
			return nil, bad("paperWidth debe ser 58 u 80")
		}
		saved, err := writeCatalog(ctx, tx, "printers", id, b, true)
		if err != nil {
			return nil, err
		}
		return readJSON(ctx, tx, `SELECT to_jsonb(p) FROM printers p WHERE id=$1`, saved)
	})
}
func (a *application) deletePrinter(c fiber.Ctx) (any, error) {
	ctx, id := c.Context(), c.Params("id")
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		var name string
		var jobs bool
		err := tx.QueryRow(ctx, `SELECT name,EXISTS(SELECT 1 FROM print_jobs WHERE "printerId"=$1) FROM printers WHERE id=$1 FOR UPDATE`, id).Scan(&name, &jobs)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, missing("Impresora no encontrada")
		}
		if err != nil {
			return nil, err
		}
		if jobs {
			return nil, conflict("No se puede borrar una impresora con trabajos históricos; desactívala para conservar el historial")
		}
		if _, err = tx.Exec(ctx, `DELETE FROM printers WHERE id=$1`, id); err != nil {
			return nil, err
		}
		return object{"id": id, "deleted": true}, audit(ctx, tx, "DELETE", "Printer", id, currentUser(c).ID, "Impresora eliminada: "+name)
	})
}
func (a *application) printJobs(c fiber.Ctx) (any, error) {
	limit, err := queryInt(c, "limit", 30, 1, 100)
	if err != nil {
		return nil, err
	}
	offset, err := queryInt(c, "offset", 0, 0, 10000000)
	if err != nil {
		return nil, err
	}
	number, err := queryInt(c, "orderNumber", 0, 1, 2147483647)
	if err != nil {
		return nil, err
	}
	ticket, err := queryInt(c, "ticketNumber", 0, 1, 2147483647)
	if err != nil {
		return nil, err
	}
	return readJSON(c.Context(), a.pool, `WITH matching AS (
  SELECT j.id,j."createdAt",`+printView+` AS job FROM print_jobs j JOIN printers p ON p.id=j."printerId"
  LEFT JOIN orders o ON o.id=j."orderId" WHERE ($1='' OR j.status::text=$1) AND ($2='' OR j."orderId"::text=$2) AND ($3::integer=0 OR o.number=$3)
  AND ($4::integer=0 OR EXISTS(SELECT 1 FROM payment_ticket_numbers n WHERE n.number=$4 AND
   (j."documentKey"=n.key OR j."documentKey" LIKE n.key||':%' OR j.type='CUSTOMER_TICKET' AND split_part(n.key,':',2)=o.id::text AND j.payload->>'paymentFingerprint'=split_part(n.key,':',3))))
  ), page AS (SELECT * FROM matching ORDER BY "createdAt" DESC,id DESC LIMIT $5 OFFSET $6)
  SELECT jsonb_build_object('items',coalesce((SELECT jsonb_agg(job ORDER BY "createdAt" DESC,id DESC) FROM page),'[]'::jsonb),
  'total',(SELECT count(*) FROM matching),'limit',$5::int,'offset',$6::int)`, c.Query("status"), c.Query("orderId"), number, ticket, limit, offset)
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

func (a *application) printEvent(e printEvent) {
	if e.ID == "" {
		return
	}
	var owner string
	if e.Owner != nil && (e.Kind == "KITCHEN_COMMAND" || e.Kind == "BAR_COMMAND") {
		owner = *e.Owner
	}
	a.emit("print-job.status.changed", object{"id": e.ID, "printerId": e.Printer, "orderId": e.Order, "type": e.Kind, "status": e.Status}, cashiers, owner)
}

func (a *application) claimPrint(c fiber.Ctx) (any, error) {
	ctx := c.Context()
	token := bearer(c.Get("Authorization"))
	var event printEvent
	var payload, printer json.RawMessage
	var attempt int
	found, err := inTx(ctx, a, func(tx pgx.Tx) (bool, error) {
		agent, err := a.authenticateAgent(ctx, tx, token)
		if err != nil {
			return false, err
		}
		err = tx.QueryRow(ctx, `WITH next AS (
   SELECT j.id FROM print_jobs j JOIN printers p ON p.id=j."printerId"
   WHERE j.status='PENDING' AND p.active AND p.status='ACTIVE' AND p."printerAgentId"=$1
   ORDER BY j."createdAt",j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED)
   UPDATE print_jobs j SET status='PROCESSING',"processingAt"=CURRENT_TIMESTAMP,attempts=j.attempts+1
   FROM next,printers p WHERE j.id=next.id AND p.id=j."printerId"
   RETURNING j.id::text,j."printerId"::text,j."orderId"::text,j.type,j.status,j.attempts,j.payload,to_jsonb(p),
    (SELECT "createdById"::text FROM orders WHERE id=j."orderId")`, agent).Scan(&event.ID, &event.Printer, &event.Order, &event.Kind, &event.Status, &attempt, &payload, &printer, &event.Owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return object{"job": nil}, nil
	}
	a.printEvent(event)
	job := object{"id": event.ID, "attempt": attempt, "payload": payload, "printer": printer}
	if has([]string{"PREBILL", "CUSTOMER_TICKET", "PART_TICKET"}, event.Kind) {
		if logo, _ := a.businessLogoData(ctx); len(logo) > 0 {
			job["logoImage"] = logo
		}
	}
	if event.Kind == "CUSTOMER_TICKET" || event.Kind == "PART_TICKET" {
		data, err := asObject(payload)
		if err == nil && str(data["paymentFingerprint"]) != "" {
			if u := receiptURL(event.ID); u != "" {
				job["receiptUrl"] = u
			}
		}
	}
	return object{"job": job}, nil
}

func (a *application) printResult(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "attempt", "status", "error", "safeToRetry")
	if err != nil {
		return nil, err
	}
	status, attempt := str(b["status"]), intValue(b["attempt"], 0)
	if attempt < 1 || !has([]string{"PRINTED", "FAILED"}, status) {
		return nil, bad("Resultado de impresión inválido")
	}
	var failure any
	if status == "FAILED" {
		prefix := "UNCERTAIN: "
		if b["safeToRetry"] == true {
			prefix = "RETRYABLE: "
		}
		reason := str(b["error"])
		if reason == "" {
			reason = "Error de impresión"
		}
		if len(reason) > 1000 {
			return nil, bad("error supera el límite permitido")
		}
		failure = prefix + reason
	}
	ctx, id, token := c.Context(), c.Params("id"), bearer(c.Get("Authorization"))
	event, err := inTx(ctx, a, func(tx pgx.Tx) (printEvent, error) {
		var e printEvent
		agent, err := a.authenticateAgent(ctx, tx, token)
		if err != nil {
			return e, err
		}
		err = tx.QueryRow(ctx, `UPDATE print_jobs j SET status=$4::"PrintJobStatus","printedAt"=CASE WHEN $4::"PrintJobStatus"='PRINTED' THEN CURRENT_TIMESTAMP END,
   "failedAt"=CASE WHEN $4::"PrintJobStatus"='FAILED' THEN CURRENT_TIMESTAMP END,error=$5 FROM printers p
   WHERE j.id=$1 AND j.attempts=$2 AND p.id=j."printerId" AND p."printerAgentId"=$3 AND j.status='PROCESSING'
   RETURNING j.id::text,j."printerId"::text,j."orderId"::text,j.type,j.status,(SELECT "createdById"::text FROM orders WHERE id=j."orderId")`,
			id, attempt, agent, status, failure).Scan(&e.ID, &e.Printer, &e.Order, &e.Kind, &e.Status, &e.Owner)
		if !errors.Is(err, pgx.ErrNoRows) {
			return e, err
		}
		var same bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM print_jobs j JOIN printers p ON p.id=j."printerId"
   WHERE j.id=$1 AND j.attempts=$2 AND p."printerAgentId"=$3 AND j.status=$4)`, id, attempt, agent, status).Scan(&same)
		if err == nil && !same {
			return e, conflict("Intento de impresión no vigente")
		}
		return e, err
	})
	if err != nil {
		return nil, err
	}
	a.printEvent(event)
	return object{"ok": true}, nil
}
func (a *application) retryPrinters(c fiber.Ctx) (any, error) {
	id := c.Params("id")
	var existing string
	err := a.pool.QueryRow(c.Context(), `SELECT "printerId"::text FROM print_jobs WHERE id=$1 AND type='PREBILL' AND status='FAILED' AND error LIKE 'RETRYABLE: %'`, id).Scan(&existing)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, conflict("La precuenta no admite un reintento seguro")
	}
	if err != nil {
		return nil, err
	}
	return readJSON(c.Context(), a.pool, `SELECT coalesce(jsonb_agg(jsonb_build_object('id',p.id,'name',p.name) ORDER BY p.name),'[]'::jsonb)`+printJoin+
		` WHERE `+printReady+` AND p.purpose='CASHIER' AND p.id<>$1`, existing)
}
func (a *application) retryPrint(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "printerId", "confirmedMissingPaper")
	if err != nil {
		return nil, err
	}
	next := str(b["printerId"])
	ctx, id := c.Context(), c.Params("id")
	var event printEvent
	result, err := inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		var errorText string
		err := tx.QueryRow(ctx, `SELECT j.id::text,j."printerId"::text,j."orderId"::text,j.type,j.status,coalesce(j.error,''),o."createdById"::text
   FROM print_jobs j LEFT JOIN orders o ON o.id=j."orderId" WHERE j.id=$1 AND j.status='FAILED' FOR UPDATE OF j`, id).Scan(
			&event.ID, &event.Printer, &event.Order, &event.Kind, &event.Status, &errorText, &event.Owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, conflict("El trabajo no está pendiente de recuperación")
		}
		if err != nil {
			return nil, err
		}
		command := has([]string{"KITCHEN_COMMAND", "BAR_COMMAND"}, event.Kind)
		confirmed := command && b["confirmedMissingPaper"] == true && strings.HasPrefix(errorText, "UNCERTAIN: ")
		if !confirmed && !strings.HasPrefix(errorText, "RETRYABLE: ") {
			return nil, conflict("El trabajo no admite un reintento seguro")
		}
		printer := event.Printer
		purpose := ""
		if next != "" {
			if event.Kind != "PREBILL" || next == printer {
				return nil, bad("Selecciona otra impresora para la precuenta")
			}
			printer = next
			purpose = "CASHIER"
		}
		if _, err = findPrinter(ctx, tx, printer, purpose); err != nil {
			return nil, conflict("La impresora elegida no está disponible")
		}
		if command {
			changed, err := rebuildCommand(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			if !changed {
				return nil, conflict("La comanda ya no tiene productos por imprimir")
			}
		}
		event.Printer, event.Status = printer, "PENDING"
		if err = audit(ctx, tx, "PRINT", "PrintJob", id, currentUser(c).ID, "Reintento de impresión"); err != nil {
			return nil, err
		}
		return readJSON(ctx, tx, `UPDATE print_jobs j SET status='PENDING',error=NULL,"failedAt"=NULL,"processingAt"=NULL,"printerId"=$2 WHERE id=$1 RETURNING to_jsonb(j)`, id, printer)
	})
	if err != nil {
		return nil, err
	}
	a.printEvent(event)
	a.wakeWorkers()
	return result, nil
}
func rebuildCommand(ctx context.Context, q pgx.Tx, id string) (bool, error) {
	var p commandPayload
	if err := q.QueryRow(ctx, `SELECT payload FROM print_jobs WHERE id=$1`, id).Scan(&p); err != nil {
		return false, err
	}
	var current []commandItem
	for _, c := range p.Items {
		var active bool
		if err := q.QueryRow(ctx, `SELECT quantity,status<>'CANCELLED' FROM order_items WHERE id=$1`, c.ID).Scan(&c.Quantity, &active); err != nil {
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
	_, err := q.Exec(ctx, `UPDATE print_jobs SET payload=$2 WHERE id=$1`, id, p)
	return err == nil, err
}

func findPrinter(ctx context.Context, q querier, printer, purpose string) (string, error) {
	if printer != "" {
		if _, err := uuid.Parse(printer); err != nil {
			return "", bad("printerId must be a UUID")
		}
	}
	var id string
	err := q.QueryRow(ctx, `SELECT p.id::text`+printJoin+` WHERE `+printReady+
		` AND (NULLIF($1,'') IS NULL OR p.id=NULLIF($1,'')::uuid) AND ($2='' OR p.purpose::text=$2) ORDER BY p.purpose,p.id LIMIT 1`, printer, purpose).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", missing("No hay una impresora activa asignada a un agente")
	}
	return id, err
}
func insertJob(ctx context.Context, q querier, id, key, printer, order, kind, actor string, payload any) (any, error) {
	v, err := readJSON(ctx, q, `INSERT INTO print_jobs AS j (id,"documentKey","printerId","orderId",type,payload)
  VALUES ($1,NULLIF($2,''),$3,NULLIF($4,'')::uuid,$5,$6) RETURNING to_jsonb(j)`, id, key, printer, order, kind, payload)
	if err != nil {
		return nil, err
	}
	return v, audit(ctx, q, "PRINT", "PrintJob", id, actor, kind)
}
func (a *application) testPrinter(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "message")
	if err != nil {
		return nil, err
	}
	message := trim(b["message"])
	if message == "" {
		message = "Prueba de impresión"
	}
	if len(message) > 300 {
		return nil, bad("message supera el límite permitido")
	}
	ctx := c.Context()
	v, err := inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		printer, err := findPrinter(ctx, tx, c.Params("id"), "")
		if err != nil {
			return nil, err
		}
		return insertJob(ctx, tx, uuid.NewString(), "", printer, "", "TEST", currentUser(c).ID, object{"lines": []string{"PRUEBA DE IMPRESIÓN", message}, "headerLines": 1})
	})
	if err == nil {
		a.wakeWorkers()
	}
	return v, err
}
