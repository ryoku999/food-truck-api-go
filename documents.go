package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"
	"github.com/shopspring/decimal"
)

const divider = "--------------------------------"

func receiptSignature(id string) string {
	h := hmac.New(sha256.New, []byte(os.Getenv("JWT_SECRET")))
	_, _ = h.Write([]byte("public-payment-ticket:v1:" + id))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}
func receiptURL(id string) string {
	origin, err := url.Parse(os.Getenv("PUBLIC_TICKET_ORIGIN"))
	if err != nil || origin.Host == "" || (origin.Scheme != "http" && origin.Scheme != "https") {
		return ""
	}
	return origin.ResolveReference(&url.URL{Path: "/ticket", Fragment: id + "." + receiptSignature(id)}).String()
}
func (a *application) businessLogoData(parent context.Context) ([]byte, string) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	var bucket, key string
	var size *int
	err := a.pool.QueryRow(ctx, `SELECT f.bucket,f."objectKey",f.size FROM businesses b JOIN files f ON f.id=b."logoFileId"
  WHERE b.id=$1 AND f.type='LOGO'`, businessID).Scan(&bucket, &key, &size)
	limit := min(a.storage.maxSize, 5*1024*1024)
	if err != nil || size != nil && *size > limit {
		return nil, ""
	}
	f, err := a.storage.client.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil || len(data) == 0 || len(data) > limit || size != nil && *size != len(data) {
		return nil, ""
	}
	kind := http.DetectContentType(data)
	if !has([]string{"image/jpeg", "image/png", "image/webp"}, kind) {
		return nil, ""
	}
	return data, kind
}
func (a *application) publicReceipt(c fiber.Ctx) (any, error) {
	c.Set("Cache-Control", "no-store")
	c.Set("X-Robots-Tag", "noindex, nofollow")
	unavailable := missing("Ticket no disponible")
	token, ok := strings.CutPrefix(c.Get("Authorization"), "Receipt ")
	id, sig, valid := strings.Cut(token, ".")
	parsed, err := uuid.Parse(id)
	if !ok || !valid || err != nil || id != parsed.String() || !hmac.Equal([]byte(sig), []byte(receiptSignature(id))) {
		return nil, unavailable
	}
	ctx := c.Context()
	var order, kind, key, status string
	var data struct {
		Lines       []string `json:"lines"`
		Header      int      `json:"headerLines"`
		Fingerprint string   `json:"paymentFingerprint"`
	}
	err = a.pool.QueryRow(ctx, `SELECT o.id::text,j.type,coalesce(j."documentKey",''),o.status,j.payload FROM print_jobs j JOIN orders o ON o.id=j."orderId"
 WHERE j.id=$1 AND j.status='PRINTED' AND j.type IN ('CUSTOMER_TICKET','PART_TICKET')`, id).Scan(&order, &kind, &key, &status, &data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, unavailable
	}
	if err != nil {
		return nil, err
	}
	if status == "CANCELLED" || (kind == "CUSTOMER_TICKET" && status != "PAID") || len(data.Lines) == 0 || data.Fingerprint == "" {
		return nil, unavailable
	}
	part := ""
	if kind == "PART_TICKET" {
		keys := strings.Split(key, ":")
		if len(keys) < 3 || keys[0] != "part" {
			return nil, unavailable
		}
		part = keys[1]
	}
	payments, err := documentPayments(ctx, a.pool, order, part)
	if err != nil {
		return nil, err
	}
	if len(payments) == 0 || fingerprint(payments) != data.Fingerprint {
		return nil, unavailable
	}
	clean := []string{}
	for _, line := range data.Lines {
		title, _, _ := strings.Cut(strings.TrimSpace(strings.ToLower(line)), ":")
		if !has([]string{"cliente", "cajero", "referencia", "nota", "observaciones"}, title) {
			clean = append(clean, line)
		}
	}
	index := data.Header + 1
	if part != "" && index >= 0 && index <= len(clean) && (index == len(clean) || !strings.HasPrefix(clean[index], "Pagado el:")) {
		clean = append(clean[:index], append([]string{"Pagado el: " + documentDate(payments[len(payments)-1].paidAt)}, clean[index:]...)...)
	}
	var logo any
	if image, kind := a.businessLogoData(ctx); len(image) > 0 {
		logo = "data:" + kind + ";base64," + base64.StdEncoding.EncodeToString(image)
	}
	return object{"lines": clean, "headerLines": data.Header, "logo": logo}, nil
}

func documentDate(t time.Time) string { return t.In(lima).Format("02/01/2006 15:04") }
func fixed(value any) string {
	d, err := decimal.NewFromString(str(value))
	if err != nil {
		return "0.00"
	}
	return d.StringFixed(2)
}

type documentPayment struct {
	id, method, amount, person            string
	received, change, reference, partName *string
	paidAt                                time.Time
}

func documentPayments(ctx context.Context, q querier, order, part string) ([]documentPayment, error) {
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
func fingerprint(payments []documentPayment) string {
	ids := make([]string, 0, len(payments))
	for _, p := range payments {
		ids = append(ids, p.id)
	}
	sort.Strings(ids)
	return hashToken(strings.Join(ids, ","))
}
func paymentLines(p documentPayment) []string {
	out := []string{p.method + ": S/ " + fixed(p.amount), "  Fecha de pago: " + documentDate(p.paidAt)}
	if p.person != "" {
		out = append(out, "  Cajero: "+p.person)
	}
	if p.received != nil {
		out = append(out, "  Recibido: S/ "+fixed(*p.received))
	}
	if p.change != nil {
		out = append(out, "  Vuelto: S/ "+fixed(*p.change))
	}
	if p.reference != nil && *p.reference != "" {
		out = append(out, "  Referencia: "+*p.reference)
	}
	return out
}
func documentItemLines(item object, quantity int, total string) []string {
	name := str(item["productNameSnapshot"])
	if variant := str(item["variantNameSnapshot"]); variant != "" {
		name += " / " + variant
	}
	lines := []string{fmt.Sprintf("%d x %s", quantity, name), "  Base: S/ " + fixed(item["unitPrice"]) + " c/u"}
	for _, spec := range []struct{ list, name, price string }{{"modifiers", "optionNameSnapshot", "priceDelta"}, {"comboSelections", "productNameSnapshot", "additionalPrice"}} {
		for _, v := range objects(item[spec.list]) {
			option := v.(map[string]any)
			label := str(option[spec.name])
			if n := intValue(option["quantity"], 1); n > 1 {
				label = fmt.Sprintf("%d x %s", n, label)
			}
			d := decimal.RequireFromString(str(option[spec.price]))
			sign := "+"
			if d.IsNegative() {
				sign = "-"
			}
			lines = append(lines, "  "+str(option["groupNameSnapshot"])+": "+label+" ("+sign+"S/ "+d.Abs().StringFixed(2)+" c/u)")
		}
	}
	extra := decimal.RequireFromString(str(item["modifiersPrice"]))
	if !extra.IsZero() {
		lines = append(lines, "  Precio unitario: S/ "+extra.Add(decimal.RequireFromString(str(item["unitPrice"]))).StringFixed(2))
	}
	lines = append(lines, fmt.Sprintf("  Total (%d): S/ %s", quantity, fixed(total)))
	if note := str(item["notes"]); note != "" {
		lines = append(lines, "  Nota: "+note)
	}
	return lines
}

func (a *application) printDocument(c fiber.Ctx, kind string) (any, error) {
	keys := []string{"printerId"}
	if kind == "PREBILL" || kind == "PART_TICKET" {
		keys = append(keys, "copyId")
	}
	body, err := requestBody(c, keys...)
	if err != nil {
		return nil, err
	}
	copyID := str(body["copyId"])
	if body["copyId"] != nil {
		if _, err := uuid.Parse(copyID); err != nil {
			return nil, bad("copyId must be a UUID")
		}
	}
	ctx, actor, id, part := c.Context(), currentUser(c).ID, c.Params("id"), c.Params("partId")
	v, err := inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		order := id
		if kind == "PAYMENT_RECEIPT" {
			if err := tx.QueryRow(ctx, `SELECT "orderId"::text FROM payments WHERE id=$1`, id).Scan(&order); err != nil {
				return nil, err
			}
		}
		s, err := lockOrder(ctx, tx, order)
		if err != nil {
			return nil, err
		}
		if kind == "PREBILL" {
			if err := paymentReady(ctx, tx, s); err != nil {
				return nil, err
			}
		}
		if kind == "CUSTOMER_TICKET" && s.Status != "PAID" {
			return nil, conflict("El ticket general requiere un pedido pagado")
		}
		raw, err := orderDetail(ctx, tx, order)
		if err != nil {
			return nil, err
		}
		o, err := asObject(raw)
		if err != nil {
			return nil, err
		}
		ps, err := documentPayments(ctx, tx, order, part)
		if err != nil {
			return nil, err
		}
		header := []string{"Food Truck"}
		var name string
		var document, address, phone *string
		err = tx.QueryRow(ctx, `SELECT coalesce(nullif("tradeName",''),name),"documentNumber",address,phone FROM businesses ORDER BY "createdAt" LIMIT 1`).Scan(&name, &document, &address, &phone)
		if err == nil {
			header[0] = name
			if document != nil && *document != "" {
				header = append(header, *document)
			}
			if address != nil && strings.TrimSpace(*address) != "" {
				header = append(header, strings.TrimSpace(*address))
			}
			if phone != nil && *phone != "" {
				header = append(header, "Tel: "+*phone)
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		total := decimal.RequireFromString(str(o["total"]))
		paid := decimal.Zero
		for _, p := range ps {
			paid = paid.Add(decimal.RequireFromString(p.amount))
		}
		lines := []string{fmt.Sprintf("Pedido #%d", s.Number)}
		for _, v := range objects(o["tables"]) {
			t := v.(map[string]any)
			line := fmt.Sprintf("Mesa %d", intValue(t["number"], 0))
			if n := str(t["name"]); n != "" {
				line += " - " + n
			}
			lines = append(lines, line)
		}
		if client := str(o["customerName"]); client != "" {
			lines = append(lines, "Cliente: "+client)
		}
		if notes := str(o["notes"]); notes != "" && kind == "PREBILL" {
			lines = append(lines, "Observaciones: "+notes)
		}
		type partLine struct {
			quantity int
			amount   string
		}
		selected := map[string]partLine{}
		if kind == "PART_TICKET" {
			var partName, amount string
			err := tx.QueryRow(ctx, `SELECT name,total::text FROM bill_parts WHERE id=$1 AND "orderId"=$2`, part, order).Scan(&partName, &amount)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, missing("Parte no encontrada en este pedido")
			}
			if err != nil {
				return nil, err
			}
			total = decimal.RequireFromString(amount)
			if len(ps) == 0 || paid.LessThan(total) {
				return nil, conflict("Completa el pago de esta parte antes de imprimir")
			}
			lines = append(lines, "Parte: "+partName)
			rows, err := tx.Query(ctx, `SELECT "orderItemId"::text,quantity,amount::text FROM bill_part_items WHERE "billPartId"=$1`, part)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var item string
				var line partLine
				if err := rows.Scan(&item, &line.quantity, &line.amount); err != nil {
					rows.Close()
					return nil, err
				}
				selected[item] = line
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
		var itemIDs []string
		if kind != "PAYMENT_RECEIPT" {
			for _, v := range objects(o["items"]) {
				item := v.(map[string]any)
				itemID := str(item["id"])
				if item["status"] == "CANCELLED" {
					continue
				}
				q, amount := intValue(item["quantity"], 0), str(item["subtotal"])
				if kind == "PART_TICKET" {
					line, ok := selected[itemID]
					if !ok {
						continue
					}
					q, amount = line.quantity, line.amount
				}
				lines = append(lines, divider)
				lines = append(lines, documentItemLines(item, q, amount)...)
				itemIDs = append(itemIDs, itemID)
			}
		}
		var key, numberKey, title, fp string
		if kind == "PREBILL" {
			if len(itemIDs) == 0 {
				return nil, conflict("El pedido no tiene productos vigentes")
			}
			title = "PRECUENTA"
			lines = append(lines, divider, "Subtotal: S/ "+fixed(o["subtotal"]), "Descuento: S/ "+fixed(o["discount"]), "Total del consumo: S/ "+total.StringFixed(2))
			if len(ps) > 0 {
				lines = append(lines, divider, "PAGOS REGISTRADOS")
			}
			for _, p := range ps {
				label := "Abono "
				if p.partName != nil {
					label = "Pago por productos "
				}
				lines = append(lines, label+p.method+": S/ "+fixed(p.amount))
				if p.partName != nil {
					lines = append(lines, "  Parte: "+*p.partName)
				}
			}
			lines = append(lines, "Total pagado: S/ "+paid.StringFixed(2), "TOTAL POR PAGAR: S/ "+decimal.Max(total.Sub(paid), decimal.Zero).StringFixed(2))
			version, err := json.Marshal([]any{header, lines, itemIDs, fingerprint(ps)})
			if err != nil {
				return nil, err
			}
			key = "prebill:" + order + ":" + hashToken(string(version))
			lines = append([]string{"Emitida: " + documentDate(time.Now())}, lines...)
			lines = append(lines, "Pedido abierto - cuenta informativa")
		} else if kind == "PAYMENT_RECEIPT" {
			var payment *documentPayment
			for _, p := range ps {
				if p.id == id && p.partName == nil {
					payment = &p
					break
				}
			}
			var pending *string
			if err := tx.QueryRow(ctx, `SELECT "pendingAfter"::text FROM payments WHERE id=$1`, id).Scan(&pending); err != nil {
				return nil, err
			}
			if payment == nil || pending == nil || s.Status == "CANCELLED" {
				return nil, conflict("Este pago no admite un recibo de abono")
			}
			title, key = "RECIBO DE ABONO", "payment:"+id
			lines = append(lines, divider)
			lines = append(lines, paymentLines(*payment)...)
			lines = append(lines, "Saldo tras el abono: S/ "+fixed(*pending), divider, "No válido como comprobante de pago")
		} else {
			title, fp = "TICKET DE PAGO", fingerprint(ps)
			if len(ps) == 0 {
				return nil, conflict("El ticket requiere un pago vigente")
			}
			numberKey = "order:" + order + ":" + fp
			if kind == "PART_TICKET" {
				numberKey = "part:" + part + ":" + fp
				key = numberKey
				lines = append([]string{"Pagado el: " + documentDate(ps[len(ps)-1].paidAt)}, lines...)
				lines = append(lines, divider, "Subtotal de la parte: S/ "+total.StringFixed(2))
			} else {
				lines = append([]string{"Fecha de pago: " + documentDate(ps[len(ps)-1].paidAt)}, lines...)
				lines = append(lines, divider, "Subtotal: S/ "+fixed(o["subtotal"]), "Descuento: S/ "+fixed(o["discount"]), "Total de la venta: S/ "+total.StringFixed(2))
			}
			lines = append(lines, divider)
			for _, p := range ps {
				lines = append(lines, paymentLines(p)...)
			}
			lines = append(lines, "Estado: PAGADO", divider, "Gracias por su visita")
		}
		if key != "" {
			base := key
			if copyID != "" {
				key += ":" + copyID
			}
			previous, err := readJSON(ctx, tx, `SELECT to_jsonb(j) FROM print_jobs j WHERE "documentKey"=$1 OR
    ($3 AND "documentKey" LIKE $2||'%' AND status IN ('PENDING','PROCESSING','FAILED')) ORDER BY ("documentKey"=$1) DESC,"createdAt" DESC LIMIT 1`, key, base, kind == "PREBILL" || kind == "PART_TICKET")
			if err == nil {
				return previous, nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
		}
		printer, err := findPrinter(ctx, tx, str(body["printerId"]), "CASHIER")
		if err != nil {
			return nil, err
		}
		jobID := uuid.NewString()
		full := append(header, title)
		if kind != "PREBILL" {
			reference := strings.ToUpper(strings.ReplaceAll(jobID, "-", "")[:16])
			if numberKey != "" {
				var number int
				err := tx.QueryRow(ctx, `SELECT number FROM payment_ticket_numbers WHERE key=$1`, numberKey).Scan(&number)
				if errors.Is(err, pgx.ErrNoRows) {
					err = tx.QueryRow(ctx, `INSERT INTO payment_ticket_numbers (key) VALUES ($1) ON CONFLICT (key) DO UPDATE SET key=EXCLUDED.key RETURNING number`, numberKey).Scan(&number)
				}
				if err != nil {
					return nil, err
				}
				reference = fmt.Sprintf("%06d", number)
			}
			full = append(full, "Nro. "+reference)
		}
		payload := object{"headerLines": len(header) + 1, "emphasizeFooter": fp != "", "lines": append(full, lines...)}
		if fp != "" {
			payload["paymentFingerprint"] = fp
		}
		job, err := insertJob(ctx, tx, jobID, key, printer, order, kind, actor, payload)
		if err != nil {
			return nil, err
		}
		for _, item := range itemIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO print_job_items ("printJobId","orderItemId") VALUES ($1,$2)`, jobID, item); err != nil {
				return nil, err
			}
		}
		return job, nil
	})
	if err == nil {
		a.wakeWorkers()
	}
	return v, err
}
