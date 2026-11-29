package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func intValue(v any, fallback int) int {
	if n, ok := v.(json.Number); ok {
		x, err := strconv.Atoi(n.String())
		if err == nil {
			return x
		}
	}
	return fallback
}
func objects(v any) []any {
	items, _ := v.([]any)
	return items
}

func (a *application) changeItem(ctx context.Context, q pgx.Tx, o orderState, actor, id, action string, body object) ([]object, error) {
	var status, product string
	var variant *string
	var quantity int
	var oldNotes *string
	if action != "addItem" {
		err := q.QueryRow(ctx, `SELECT status,coalesce("productId"::text,''),"productVariantId"::text,quantity,notes
   FROM order_items WHERE id=$1 AND "orderId"=$2 FOR UPDATE`, id, o.ID).Scan(&status, &product, &variant, &quantity, &oldNotes)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, missing("Item de pedido no encontrado")
		}
		if err != nil {
			return nil, err
		}
	}
	var event []object
	switch action {
	case "removeItem":
		if err := draft(status); err != nil {
			return nil, err
		}
		if _, err := q.Exec(ctx, `DELETE FROM order_items WHERE id=$1`, id); err != nil {
			return nil, err
		}
	case "cancelItem":
		if o.Status == "DRAFT" {
			return nil, conflict("Mientras el pedido esta en borrador el item debe editarse o eliminarse")
		}
		if status == "CANCELLED" {
			return nil, conflict("El item ya no puede cancelarse")
		}
		if err := unbilled(ctx, q, o.ID); err != nil {
			return nil, err
		}
		count := intValue(body["quantity"], quantity)
		if count > quantity {
			return nil, bad("La cantidad a cancelar supera las unidades del producto")
		}
		reason := trim(body["reason"])
		cancelled := id
		if count < quantity {
			err := q.QueryRow(ctx, `INSERT INTO order_items ("orderId","productId","productVariantId","productNameSnapshot","variantNameSnapshot",
    quantity,"unitPrice","modifiersPrice",subtotal,notes,status,"productionArea","sentAt","cancelledAt","createdById","cancelledById","cancellationReason")
    SELECT "orderId","productId","productVariantId","productNameSnapshot","variantNameSnapshot",
    $2,"unitPrice","modifiersPrice",("unitPrice"+"modifiersPrice")*$2,notes,'CANCELLED',"productionArea","sentAt",CURRENT_TIMESTAMP,"createdById",$3,$4
    FROM order_items WHERE id=$1 RETURNING id::text`, id, count, actor, reason).Scan(&cancelled)
			if err != nil {
				return nil, err
			}
			for _, sql := range []string{
				`INSERT INTO order_item_modifiers ("orderItemId","modifierOptionId","groupNameSnapshot","optionNameSnapshot","priceDelta",quantity)
     SELECT $2,"modifierOptionId","groupNameSnapshot","optionNameSnapshot","priceDelta",quantity FROM order_item_modifiers WHERE "orderItemId"=$1`,
				`INSERT INTO order_item_combo_selections ("orderItemId","comboGroupItemId","groupNameSnapshot","productNameSnapshot","additionalPrice")
     SELECT $2,"comboGroupItemId","groupNameSnapshot","productNameSnapshot","additionalPrice" FROM order_item_combo_selections WHERE "orderItemId"=$1`,
				`UPDATE order_items SET quantity=quantity-$2,subtotal=("unitPrice"+"modifiersPrice")*(quantity-$2),"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`,
			} {
				var value any = cancelled
				if strings.HasPrefix(sql, "UPDATE") {
					value = count
				}
				if _, err := q.Exec(ctx, sql, id, value); err != nil {
					return nil, err
				}
			}
		} else {
			if _, err := q.Exec(ctx, `UPDATE order_items SET status='CANCELLED',"cancelledAt"=CURRENT_TIMESTAMP,"cancelledById"=$2,
    "cancellationReason"=$3,"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`, id, actor, reason); err != nil {
				return nil, err
			}
		}
		if err := refreshCommandItems(ctx, q, id); err != nil {
			return nil, err
		}
		if err := audit(ctx, q, "CANCEL", "OrderItem", cancelled, actor, reason); err != nil {
			return nil, err
		}
		v, err := orderDetail(ctx, q, o.ID)
		if err != nil {
			return nil, err
		}
		data, err := asObject(v)
		if err != nil {
			return nil, err
		}
		for _, it := range objects(data["items"]) {
			if item, ok := it.(map[string]any); ok && (item["id"] == cancelled || item["id"] == id) {
				event = append(event, item)
			}
		}
	case "updateItem":
		if err := draft(status); err != nil {
			return nil, err
		}
		quantity = intValue(body["quantity"], quantity)
		if _, ok := body["notes"]; !ok {
			body["notes"] = oldNotes
		}
		_, hasVariant := body["productVariantId"]
		_, hasModifiers := body["modifierOptionIds"]
		_, hasCombos := body["comboSelections"]
		if !hasVariant && !hasModifiers && !hasCombos {
			_, err := q.Exec(ctx, `UPDATE order_items SET quantity=$2,notes=$3,subtotal=("unitPrice"+"modifiersPrice")*$2,"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`, id, quantity, body["notes"])
			if err != nil {
				return nil, err
			}
			break
		}
		if !hasVariant && variant != nil {
			body["productVariantId"] = *variant
		}
		if !hasModifiers {
			var selected json.RawMessage
			if err := q.QueryRow(ctx, `SELECT coalesce(jsonb_agg("modifierOptionId") FILTER (WHERE "modifierOptionId" IS NOT NULL),'[]'::jsonb) FROM order_item_modifiers WHERE "orderItemId"=$1`, id).Scan(&selected); err != nil {
				return nil, err
			}
			var ids []any
			if err := json.Unmarshal(selected, &ids); err != nil {
				return nil, err
			}
			body["modifierOptionIds"] = ids
		}
		if !hasCombos {
			var selected json.RawMessage
			if err := q.QueryRow(ctx, `SELECT coalesce(jsonb_agg(jsonb_build_object('comboGroupId',s.g,'comboGroupItemIds',s.ids)),'[]'::jsonb) FROM (
    SELECT ci."comboGroupId" AS g,jsonb_agg(ci.id) AS ids FROM order_item_combo_selections os JOIN combo_group_items ci ON ci.id=os."comboGroupItemId"
    WHERE os."orderItemId"=$1 GROUP BY ci."comboGroupId") s`, id).Scan(&selected); err != nil {
				return nil, err
			}
			var selections []any
			if err := json.Unmarshal(selected, &selections); err != nil {
				return nil, err
			}
			body["comboSelections"] = selections
		}
		if err := buildItem(ctx, q, o.ID, id, actor, product, quantity, body); err != nil {
			return nil, err
		}
	case "addItem":
		if err := buildItem(ctx, q, o.ID, "", actor, str(body["productId"]), intValue(body["quantity"], 0), body); err != nil {
			return nil, err
		}
	}
	return event, updateTotals(ctx, q, o.ID)
}

type modifierSnapshot struct {
	id, group, option string
	price             decimal.Decimal
}
type comboSnapshot struct {
	id, group, product string
	price              decimal.Decimal
}

func buildItem(ctx context.Context, q pgx.Tx, order, id, actor, product string, quantity int, body object) error {
	if quantity < 1 {
		return bad("quantity must be a positive integer")
	}
	var name, unit, area string
	var available bool
	err := q.QueryRow(ctx, `SELECT p.name,p."basePrice"::text,coalesce(pa.code,ca.code,'NONE')::text,
 p.active AND p.available AND c.active AND coalesce(pa.active,true) AND coalesce(ca.active,true)
 FROM products p JOIN categories c ON c.id=p."categoryId"
 LEFT JOIN production_areas pa ON pa.id=p."productionAreaId" LEFT JOIN production_areas ca ON ca.id=c."productionAreaId" WHERE p.id=$1`, product).Scan(&name, &unit, &area, &available)
	if errors.Is(err, pgx.ErrNoRows) {
		return missing("Producto no encontrado")
	}
	if err != nil {
		return err
	}
	if !available {
		return conflict("El producto no esta disponible")
	}
	variant := str(body["productVariantId"])
	var variantName *string
	if variant != "" {
		err := q.QueryRow(ctx, `SELECT name,price::text,active AND available FROM product_variants WHERE id=$1 AND "productId"=$2`, variant, product).Scan(&variantName, &unit, &available)
		if errors.Is(err, pgx.ErrNoRows) {
			return bad("La variante no pertenece al producto")
		}
		if err != nil {
			return err
		}
		if !available {
			return conflict("La variante no esta disponible")
		}
	}
	ids, err := uuidList(body["modifierOptionIds"], 50)
	if err != nil {
		return err
	}
	var mods []modifierSnapshot
	rows, err := q.Query(ctx, `SELECT mo.id::text,g.name,mo.name,mo."priceDelta"::text,mo.active AND mo.available AND g.active
 FROM modifier_options mo JOIN modifier_groups g ON g.id=mo."modifierGroupId" JOIN product_modifier_groups link ON link."modifierGroupId"=g.id
 WHERE link."productId"=$1 AND mo.id=ANY($2::text[]::uuid[]) ORDER BY link."sortOrder",mo."sortOrder",mo.id`, product, ids)
	if err != nil {
		return err
	}
	for rows.Next() {
		var m modifierSnapshot
		var raw string
		if err := rows.Scan(&m.id, &m.group, &m.option, &raw, &available); err != nil {
			rows.Close()
			return err
		}
		if !available {
			rows.Close()
			return conflict("Una opcion seleccionada no esta disponible")
		}
		m.price = decimal.RequireFromString(raw)
		mods = append(mods, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(mods) != len(ids) {
		return bad("Una opcion no pertenece al producto")
	}
	var valid bool
	err = q.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM product_modifier_groups l JOIN modifier_groups g ON g.id=l."modifierGroupId"
 CROSS JOIN LATERAL(SELECT count(*) AS n FROM modifier_options mo WHERE mo."modifierGroupId"=g.id AND mo.id=ANY($2::text[]::uuid[])) sel
 WHERE l."productId"=$1 AND g.active AND ((g.required OR sel.n>0) AND sel.n<g."minSelections" OR sel.n>g."maxSelections"))`, product, ids).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return bad("No se cumple la cantidad de opciones del grupo de modificadores")
	}
	var combos []comboSnapshot
	selected := map[string][]string{}
	if body["comboSelections"] != nil {
		selections, ok := body["comboSelections"].([]any)
		if !ok || len(selections) > 20 {
			return bad("comboSelections must be an array")
		}
		for _, r := range selections {
			v, ok := r.(map[string]any)
			if !ok {
				return bad("Selección de combo inválida")
			}
			gid := str(v["comboGroupId"])
			if _, found := selected[gid]; gid == "" || found {
				return bad("Selección de combo repetida o inválida")
			}
			opts, err := uuidList(v["comboGroupItemIds"], 20)
			if err != nil {
				return err
			}
			selected[gid] = opts
		}
	}
	rows, err = q.Query(ctx, `SELECT id::text,name,"minSelections","maxSelections" FROM combo_groups WHERE "comboProductId"=$1 ORDER BY "sortOrder",id`, product)
	if err != nil {
		return err
	}
	type selection struct {
		id, name string
		options  []string
	}
	var selections []selection
	for rows.Next() {
		var g selection
		var min, max int
		if err := rows.Scan(&g.id, &g.name, &min, &max); err != nil {
			rows.Close()
			return err
		}
		g.options = selected[g.id]
		delete(selected, g.id)
		if len(g.options) < min || len(g.options) > max {
			rows.Close()
			return bad("Cantidad inválida en el grupo de combo " + g.name)
		}
		selections = append(selections, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(selected) > 0 {
		return bad("El grupo de combo no pertenece al producto")
	}
	for _, g := range selections {
		if len(g.options) == 0 {
			continue
		}
		rows, err := q.Query(ctx, `SELECT ci.id::text,ci."productNameSnapshot",ci."additionalPrice"::text,ci.active AND p.active AND p.available
   FROM combo_group_items ci JOIN products p ON p.id=ci."productId" WHERE ci."comboGroupId"=$1 AND ci.id=ANY($2::text[]::uuid[]) ORDER BY ci."sortOrder",ci.id`, g.id, g.options)
		if err != nil {
			return err
		}
		count := 0
		for rows.Next() {
			var x comboSnapshot
			var raw string
			if err := rows.Scan(&x.id, &x.product, &raw, &available); err != nil {
				rows.Close()
				return err
			}
			if !available {
				rows.Close()
				return conflict("Un componente del combo no está disponible")
			}
			x.group = g.name
			x.price = decimal.RequireFromString(raw)
			combos = append(combos, x)
			count++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if count != len(g.options) {
			return bad("Un componente no pertenece al grupo de combo")
		}
	}
	extras := decimal.Zero
	for _, m := range mods {
		extras = extras.Add(m.price)
	}
	for _, x := range combos {
		extras = extras.Add(x.price)
	}
	subtotal := decimal.RequireFromString(unit).Add(extras).Mul(decimal.NewFromInt(int64(quantity)))
	b := object{"productId": product, "productVariantId": nil, "productNameSnapshot": name, "variantNameSnapshot": variantName,
		"quantity": quantity, "unitPrice": unit, "modifiersPrice": extras.String(), "subtotal": subtotal.String(), "notes": body["notes"], "productionArea": area}
	if variant != "" {
		b["productVariantId"] = variant
	}
	if id == "" {
		b["orderId"], b["createdById"] = order, actor
	}
	item, err := writeCatalog(ctx, q, "order_items", id, b, true)
	if err != nil {
		return err
	}
	if id != "" {
		if _, err = q.Exec(ctx, `DELETE FROM order_item_modifiers WHERE "orderItemId"=$1`, id); err != nil {
			return err
		}
		if _, err = q.Exec(ctx, `DELETE FROM order_item_combo_selections WHERE "orderItemId"=$1`, id); err != nil {
			return err
		}
	}
	for _, m := range mods {
		if _, err = q.Exec(ctx, `INSERT INTO order_item_modifiers ("orderItemId","modifierOptionId","groupNameSnapshot","optionNameSnapshot","priceDelta") VALUES ($1,$2,$3,$4,$5::text::numeric)`, item, m.id, m.group, m.option, m.price.String()); err != nil {
			return err
		}
	}
	for _, x := range combos {
		if _, err = q.Exec(ctx, `INSERT INTO order_item_combo_selections ("orderItemId","comboGroupItemId","groupNameSnapshot","productNameSnapshot","additionalPrice") VALUES ($1,$2,$3,$4,$5::text::numeric)`, item, x.id, x.group, x.product, x.price.String()); err != nil {
			return err
		}
	}
	return nil
}

type commandItem struct {
	ID       string   `json:"orderItemId"`
	Quantity int      `json:"quantity"`
	Heading  string   `json:"heading"`
	Details  []string `json:"details"`
}
type commandPayload struct {
	Area        string        `json:"productionArea"`
	Number      int           `json:"orderNumber"`
	Round       int           `json:"roundNumber"`
	Sent        string        `json:"sentAt"`
	HeaderLines int           `json:"headerLines"`
	Header      []string      `json:"header"`
	Items       []commandItem `json:"commandItems"`
	Lines       []string      `json:"lines"`
}

func (p *commandPayload) render() {
	p.Lines = append([]string{}, p.Header...)
	for _, item := range p.Items {
		p.Lines = append(p.Lines, fmt.Sprintf("%d x %s", item.Quantity, item.Heading))
		for _, detail := range item.Details {
			p.Lines = append(p.Lines, "  "+detail)
		}
	}
}

func sendOrder(ctx context.Context, q pgx.Tx, o orderState, notes any, actor string) (orderChange, error) {
	out := orderChange{}
	var count, tableCount int
	var available bool
	err := q.QueryRow(ctx, `SELECT count(*),coalesce(bool_and(p.active AND p.available AND c.active AND coalesce(pa.active,true) AND coalesce(ca.active,true)
  AND (i."productVariantId" IS NULL OR v.active AND v.available)),true)
  FROM order_items i LEFT JOIN products p ON p.id=i."productId" LEFT JOIN categories c ON c.id=p."categoryId"
  LEFT JOIN production_areas pa ON pa.id=p."productionAreaId" LEFT JOIN production_areas ca ON ca.id=c."productionAreaId"
  LEFT JOIN product_variants v ON v.id=i."productVariantId" WHERE i."orderId"=$1 AND i.status='DRAFT'`, o.ID).Scan(&count, &available)
	if err != nil {
		return out, err
	}
	if count == 0 {
		return out, bad("No hay productos nuevos para enviar")
	}
	if !available {
		return out, conflict("Uno o mas productos no estan disponibles")
	}
	if err = q.QueryRow(ctx, `SELECT count(*) FROM order_tables WHERE "orderId"=$1`, o.ID).Scan(&tableCount); err != nil {
		return out, err
	}
	if err = tableRule(o.Kind, tableCount); err != nil {
		return out, err
	}
	var sent time.Time
	var round int
	if err = q.QueryRow(ctx, `SELECT greatest(date_trunc('milliseconds',clock_timestamp() AT TIME ZONE 'UTC'),max("sentAt")+interval '1 millisecond'),
  count(DISTINCT "sentAt")+1 FROM order_items WHERE "orderId"=$1`, o.ID).Scan(&sent, &round); err != nil {
		return out, err
	}
	if _, err = q.Exec(ctx, `UPDATE order_items SET status='SENT',"sentAt"=$2,"updatedAt"=CURRENT_TIMESTAMP WHERE "orderId"=$1 AND status='DRAFT'`, o.ID, sent); err != nil {
		return out, err
	}
	if _, err = q.Exec(ctx, `UPDATE orders SET status='SENT',"sentAt"=coalesce("sentAt",$2),notes=coalesce($3,notes),"updatedAt"=CURRENT_TIMESTAMP WHERE id=$1`, o.ID, sent, notes); err != nil {
		return out, err
	}
	rows, err := q.Query(ctx, `UPDATE "tables" t SET status='OCCUPIED',"updatedAt"=CURRENT_TIMESTAMP FROM order_tables l
  WHERE l."orderId"=$1 AND l."tableId"=t.id RETURNING t.id::text`, o.ID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return out, err
		}
		out.tables = append(out.tables, object{"tableId": id, "status": "OCCUPIED", "orderId": o.ID})
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return out, err
	}
	out.jobs, err = enqueueCommands(ctx, q, o, sent, round)
	if err != nil {
		return out, err
	}
	return out, audit(ctx, q, "UPDATE", "Order", o.ID, actor, fmt.Sprintf("Pedido #%d: %d líneas nuevas enviadas a produccion", o.Number, count))
}

func enqueueCommands(ctx context.Context, q pgx.Tx, o orderState, sent time.Time, round int) ([]object, error) {
	raw, err := orderDetail(ctx, q, o.ID)
	if err != nil {
		return nil, err
	}
	doc, err := asObject(raw)
	if err != nil {
		return nil, err
	}
	grouped := map[string][]commandItem{}
	comboAreas := map[string]string{}
	rows, err := q.Query(ctx, `SELECT ci.id::text,coalesce(pa.code,ca.code,'NONE')::text
  FROM order_item_combo_selections os JOIN order_items i ON i.id=os."orderItemId" JOIN combo_group_items ci ON ci.id=os."comboGroupItemId"
  JOIN products p ON p.id=ci."productId" JOIN categories c ON c.id=p."categoryId"
  LEFT JOIN production_areas pa ON pa.id=p."productionAreaId" LEFT JOIN production_areas ca ON ca.id=c."productionAreaId"
  WHERE i."orderId"=$1 AND i."sentAt"=$2`, o.ID, sent)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, area string
		if err := rows.Scan(&id, &area); err != nil {
			rows.Close()
			return nil, err
		}
		comboAreas[id] = area
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, raw := range objects(doc["items"]) {
		item := raw.(map[string]any)
		if intValue(item["roundNumber"], 0) != round {
			continue
		}
		primary := str(item["productionArea"])
		for _, area := range []string{"KITCHEN", "BAR"} {
			entry := commandItem{ID: str(item["id"]), Quantity: intValue(item["quantity"], 1), Heading: str(item["productNameSnapshot"]), Details: []string{}}
			if v := str(item["variantNameSnapshot"]); v != "" {
				entry.Heading += " · " + v
			}
			if area == primary {
				for _, v := range objects(item["modifiers"]) {
					m := v.(map[string]any)
					option := str(m["optionNameSnapshot"])
					if n := intValue(m["quantity"], 1); n > 1 {
						option = fmt.Sprintf("%d x %s", n, option)
					}
					entry.Details = append(entry.Details, str(m["groupNameSnapshot"])+": "+option)
				}
			} else {
				entry.Heading = "Componentes de " + entry.Heading
			}
			for _, v := range objects(item["comboSelections"]) {
				selection := v.(map[string]any)
				dest := comboAreas[str(selection["comboGroupItemId"])]
				if dest == "" {
					dest = primary
				}
				if dest == area || area == primary && dest == "NONE" {
					entry.Details = append(entry.Details, str(selection["groupNameSnapshot"])+": "+str(selection["productNameSnapshot"]))
				}
			}
			if area != primary && len(entry.Details) == 0 {
				continue
			}
			if notes := str(item["notes"]); notes != "" {
				entry.Details = append(entry.Details, "Nota: "+notes)
			}
			grouped[area] = append(grouped[area], entry)
		}
	}
	if len(grouped) == 0 {
		return nil, nil
	}
	var printers []string
	if err = q.QueryRow(ctx, `SELECT ARRAY(SELECT p.id::text FROM printers p JOIN printer_agents a ON a.id=p."printerAgentId"
  WHERE p.active AND p.status='ACTIVE' AND a.active AND p.purpose='GENERAL' LIMIT 2)`).Scan(&printers); err != nil {
		return nil, err
	}
	if len(printers) == 0 {
		return nil, conflict("Configura una impresora de comandas activa con un agente activo antes de enviar el pedido.")
	}
	if len(printers) > 1 {
		return nil, conflict("Deja activa una sola impresora de comandas.")
	}
	var jobs []object
	for _, area := range []string{"KITCHEN", "BAR"} {
		items := grouped[area]
		if len(items) == 0 {
			continue
		}
		label := map[string]string{"KITCHEN": "COCINA", "BAR": "BARRA"}[area]
		roundLabel := fmt.Sprintf("Ronda %d", round)
		if round > 1 {
			roundLabel += " | Adicional"
		}
		header := []string{label, fmt.Sprintf("Pedido #%d", o.Number), roundLabel, "Enviada: " + sent.In(lima).Format("02/01/2006 15:04")}
		if o.Kind == "DINE_IN" {
			for _, value := range objects(doc["tables"]) {
				t := value.(map[string]any)
				line := fmt.Sprintf("Mesa %d", intValue(t["number"], 0))
				if name := str(t["name"]); name != "" {
					line += " · " + name
				}
				dest, _ := t["diningArea"].(map[string]any)
				header = append(header, line+" ("+str(dest["name"])+")")
			}
		} else {
			dest := map[string]string{"TAKEAWAY": "Para llevar", "DELIVERY": "Delivery"}[o.Kind]
			if name := str(doc["customerName"]); name != "" {
				dest += " · " + name
			}
			header = append(header, dest)
		}
		if notes := str(doc["notes"]); notes != "" {
			header = append(header, "Nota del pedido: "+notes)
		}
		p := commandPayload{Area: area, Number: o.Number, Round: round, Sent: sent.UTC().Format(jsonTime), HeaderLines: 2, Header: header, Items: items}
		p.render()
		var id string
		kind := area + "_COMMAND"
		err := q.QueryRow(ctx, `INSERT INTO print_jobs ("documentKey","printerId","orderId",type,payload) VALUES ($1,$2,$3,$4,$5) RETURNING id::text`,
			fmt.Sprintf("command:%s:%d:%s", o.ID, round, area), printers[0], o.ID, kind, p).Scan(&id)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if _, err = q.Exec(ctx, `INSERT INTO print_job_items ("printJobId","orderItemId") VALUES ($1,$2)`, id, item.ID); err != nil {
				return nil, err
			}
		}
		jobs = append(jobs, object{"id": id, "printerId": printers[0], "orderId": o.ID, "type": kind, "status": "PENDING", "owner": o.Owner})
	}
	return jobs, nil
}

func refreshCommandItems(ctx context.Context, q pgx.Tx, item string) error {
	rows, err := q.Query(ctx, `SELECT j.id::text,j.payload FROM print_jobs j JOIN print_job_items link ON link."printJobId"=j.id
  WHERE link."orderItemId"=$1 AND j.type IN ('KITCHEN_COMMAND','BAR_COMMAND') AND (j.status='PENDING' OR j.status='FAILED' AND j.error LIKE 'RETRYABLE: %')
  FOR UPDATE OF j`, item)
	if err != nil {
		return err
	}
	pending := map[string]commandPayload{}
	for rows.Next() {
		var id string
		var payload commandPayload
		if err := rows.Scan(&id, &payload); err != nil {
			rows.Close()
			return err
		}
		pending[id] = payload
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return err
	}
	for id, p := range pending {
		var current []commandItem
		for _, c := range p.Items {
			var active bool
			if err := q.QueryRow(ctx, `SELECT quantity,status<>'CANCELLED' FROM order_items WHERE id=$1`, c.ID).Scan(&c.Quantity, &active); err != nil {
				return err
			}
			if active {
				current = append(current, c)
			}
		}
		if len(current) == 0 {
			if _, err = q.Exec(ctx, `UPDATE print_jobs SET status='CANCELLED' WHERE id=$1`, id); err != nil {
				return err
			}
			continue
		}
		p.Items = current
		p.render()
		if _, err = q.Exec(ctx, `UPDATE print_jobs SET payload=$2 WHERE id=$1`, id, p); err != nil {
			return err
		}
	}
	return nil
}
