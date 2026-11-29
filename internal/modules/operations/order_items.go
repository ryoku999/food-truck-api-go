package operations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/shared"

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

func (a *Service) changeItem(ctx context.Context, q pgx.Tx, o orderState, actor, id, action string, body shared.Object) ([]shared.Object, error) {
	var status, product string
	var variant *string
	var quantity int
	var oldNotes *string
	if action != "addItem" {
		err := lockOrderItem(ctx, q, id, o.ID, &status, &product, &variant, &quantity, &oldNotes)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperror.Missing("Item de pedido no encontrado")
		}
		if err != nil {
			return nil, err
		}
	}
	var event []shared.Object
	switch action {
	case "removeItem":
		if err := draft(status); err != nil {
			return nil, err
		}
		if _, err := deleteOrderItem(ctx, q, id); err != nil {
			return nil, err
		}
	case "cancelItem":
		if o.Status == "DRAFT" {
			return nil, apperror.Conflict("Mientras el pedido esta en borrador el item debe editarse o eliminarse")
		}
		if status == "CANCELLED" {
			return nil, apperror.Conflict("El item ya no puede cancelarse")
		}
		if err := unbilled(ctx, q, o.ID); err != nil {
			return nil, err
		}
		count := intValue(body["quantity"], quantity)
		if count > quantity {
			return nil, apperror.Bad("La cantidad a cancelar supera las unidades del producto")
		}
		reason := shared.Trim(body["reason"])
		cancelled := id
		if count < quantity {
			err := splitCancelledItem(ctx, q, id, count, actor, reason, &cancelled)
			if err != nil {
				return nil, err
			}
			if err := copyCancelledItemDetails(ctx, q, id, cancelled, count); err != nil {
				return nil, err
			}
		} else {
			if _, err := cancelOrderItem(ctx, q, id, actor, reason); err != nil {
				return nil, err
			}
		}
		if err := refreshCommandItems(ctx, q, id); err != nil {
			return nil, err
		}
		if err := postgres.RecordAudit(ctx, q, "CANCEL", "OrderItem", cancelled, actor, reason); err != nil {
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
			_, err := updateItemQuantity(ctx, q, id, quantity, body["notes"])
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
			if err := readItemModifierIDs(ctx, q, id, &selected); err != nil {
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
			if err := readItemComboSelections(ctx, q, id, &selected); err != nil {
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
		if err := buildItem(ctx, q, o.ID, "", actor, shared.String(body["productId"]), intValue(body["quantity"], 0), body); err != nil {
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

func buildItem(ctx context.Context, q pgx.Tx, order, id, actor, product string, quantity int, body shared.Object) error {
	if quantity < 1 {
		return apperror.Bad("quantity must be a positive integer")
	}
	var name, unit, area string
	var available bool
	err := readItemProduct(ctx, q, product, &name, &unit, &area, &available)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperror.Missing("Producto no encontrado")
	}
	if err != nil {
		return err
	}
	if !available {
		return apperror.Conflict("El producto no esta disponible")
	}
	variant := shared.String(body["productVariantId"])
	var variantName *string
	if variant != "" {
		err := readItemVariant(ctx, q, variant, product, &variantName, &unit, &available)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperror.Bad("La variante no pertenece al producto")
		}
		if err != nil {
			return err
		}
		if !available {
			return apperror.Conflict("La variante no esta disponible")
		}
	}
	ids, err := uuidList(body["modifierOptionIds"], 50)
	if err != nil {
		return err
	}
	modifiers, err := listSelectedModifiers(ctx, q, product, ids)
	if err != nil {
		return err
	}
	mods := make([]modifierSnapshot, 0, len(modifiers))
	for _, modifier := range modifiers {
		if !modifier.Available {
			return apperror.Conflict("Una opcion seleccionada no esta disponible")
		}
		mods = append(mods, modifierSnapshot{id: modifier.ID, group: modifier.GroupName, option: modifier.OptionName, price: decimal.RequireFromString(modifier.Price)})
	}
	if len(mods) != len(ids) {
		return apperror.Bad("Una opcion no pertenece al producto")
	}
	var valid bool
	err = validateModifierCounts(ctx, q, product, ids, &valid)
	if err != nil {
		return err
	}
	if !valid {
		return apperror.Bad("No se cumple la cantidad de opciones del grupo de modificadores")
	}
	var combos []comboSnapshot
	selected := map[string][]string{}
	if body["comboSelections"] != nil {
		selections, ok := body["comboSelections"].([]any)
		if !ok || len(selections) > 20 {
			return apperror.Bad("comboSelections must be an array")
		}
		for _, r := range selections {
			v, ok := r.(map[string]any)
			if !ok {
				return apperror.Bad("Selección de combo inválida")
			}
			gid := shared.String(v["comboGroupId"])
			if _, found := selected[gid]; gid == "" || found {
				return apperror.Bad("Selección de combo repetida o inválida")
			}
			opts, err := uuidList(v["comboGroupItemIds"], 20)
			if err != nil {
				return err
			}
			selected[gid] = opts
		}
	}
	groups, err := listProductComboGroups(ctx, q, product)
	if err != nil {
		return err
	}
	type selection struct {
		id, name string
		options  []string
	}
	selections := make([]selection, 0, len(groups))
	for _, group := range groups {
		options := selected[group.ID]
		delete(selected, group.ID)
		if len(options) < int(group.MinSelections) || len(options) > int(group.MaxSelections) {
			return apperror.Bad("Cantidad inválida en el grupo de combo " + group.Name)
		}
		selections = append(selections, selection{id: group.ID, name: group.Name, options: options})
	}
	if len(selected) > 0 {
		return apperror.Bad("El grupo de combo no pertenece al producto")
	}
	for _, g := range selections {
		if len(g.options) == 0 {
			continue
		}
		items, err := listSelectedComboItems(ctx, q, g.id, g.options)
		if err != nil {
			return err
		}
		for _, item := range items {
			if !item.Available {
				return apperror.Conflict("Un componente del combo no está disponible")
			}
			combos = append(combos, comboSnapshot{id: item.ID, group: g.name, product: item.Product, price: decimal.RequireFromString(item.Price)})
		}
		if len(items) != len(g.options) {
			return apperror.Bad("Un componente no pertenece al grupo de combo")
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
	b := shared.Object{"productId": product, "productVariantId": nil, "productNameSnapshot": name, "variantNameSnapshot": variantName,
		"quantity": quantity, "unitPrice": unit, "modifiersPrice": extras.String(), "subtotal": subtotal.String(), "notes": body["notes"], "productionArea": area}
	if variant != "" {
		b["productVariantId"] = variant
	}
	if id == "" {
		b["orderId"], b["createdById"] = order, actor
	}
	item, err := writeOrderItem(ctx, q, id, b)
	if err != nil {
		return err
	}
	if id != "" {
		if _, err = deleteItemModifiers(ctx, q, id); err != nil {
			return err
		}
		if _, err = deleteItemCombos(ctx, q, id); err != nil {
			return err
		}
	}
	for _, m := range mods {
		if _, err = insertItemModifier(ctx, q, item, m.id, m.group, m.option, m.price.String()); err != nil {
			return err
		}
	}
	for _, x := range combos {
		if _, err = insertItemComboSelection(ctx, q, item, x.id, x.group, x.product, x.price.String()); err != nil {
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
	err := checkDraftItemAvailability(ctx, q, o.ID, &count, &available)
	if err != nil {
		return out, err
	}
	if count == 0 {
		return out, apperror.Bad("No hay productos nuevos para enviar")
	}
	if !available {
		return out, apperror.Conflict("Uno o mas productos no estan disponibles")
	}
	if err = countOrderTables(ctx, q, o.ID, &tableCount); err != nil {
		return out, err
	}
	if err = tableRule(o.Kind, tableCount); err != nil {
		return out, err
	}
	var sent time.Time
	var round int
	if err = nextOrderRound(ctx, q, o.ID, &sent, &round); err != nil {
		return out, err
	}
	if _, err = markDraftItemsSent(ctx, q, o.ID, sent); err != nil {
		return out, err
	}
	if _, err = markOrderSent(ctx, q, o.ID, sent, notes); err != nil {
		return out, err
	}
	occupied, err := occupyOrderTables(ctx, q, o.ID)
	if err != nil {
		return out, err
	}
	for _, id := range occupied {
		out.tables = append(out.tables, shared.Object{"tableId": id, "status": "OCCUPIED", "orderId": o.ID})
	}
	out.jobs, err = enqueueCommands(ctx, q, o, sent, round)
	if err != nil {
		return out, err
	}
	return out, postgres.RecordAudit(ctx, q, "UPDATE", "Order", o.ID, actor, fmt.Sprintf("Pedido #%d: %d líneas nuevas enviadas a produccion", o.Number, count))
}

func enqueueCommands(ctx context.Context, q pgx.Tx, o orderState, sent time.Time, round int) ([]shared.Object, error) {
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
	areas, err := listSelectedComboAreas(ctx, q, o.ID, sent)
	if err != nil {
		return nil, err
	}
	for _, selection := range areas {
		comboAreas[selection.ID] = selection.Area
	}
	for _, raw := range objects(doc["items"]) {
		item := raw.(map[string]any)
		if intValue(item["roundNumber"], 0) != round {
			continue
		}
		primary := shared.String(item["productionArea"])
		for _, area := range []string{"KITCHEN", "BAR"} {
			entry := commandItem{ID: shared.String(item["id"]), Quantity: intValue(item["quantity"], 1), Heading: shared.String(item["productNameSnapshot"]), Details: []string{}}
			if v := shared.String(item["variantNameSnapshot"]); v != "" {
				entry.Heading += " · " + v
			}
			if area == primary {
				for _, v := range objects(item["modifiers"]) {
					m := v.(map[string]any)
					option := shared.String(m["optionNameSnapshot"])
					if n := intValue(m["quantity"], 1); n > 1 {
						option = fmt.Sprintf("%d x %s", n, option)
					}
					entry.Details = append(entry.Details, shared.String(m["groupNameSnapshot"])+": "+option)
				}
			} else {
				entry.Heading = "Componentes de " + entry.Heading
			}
			for _, v := range objects(item["comboSelections"]) {
				selection := v.(map[string]any)
				dest := comboAreas[shared.String(selection["comboGroupItemId"])]
				if dest == "" {
					dest = primary
				}
				if dest == area || area == primary && dest == "NONE" {
					entry.Details = append(entry.Details, shared.String(selection["groupNameSnapshot"])+": "+shared.String(selection["productNameSnapshot"]))
				}
			}
			if area != primary && len(entry.Details) == 0 {
				continue
			}
			if notes := shared.String(item["notes"]); notes != "" {
				entry.Details = append(entry.Details, "Nota: "+notes)
			}
			grouped[area] = append(grouped[area], entry)
		}
	}
	if len(grouped) == 0 {
		return nil, nil
	}
	var printers []string
	if err = listCommandPrinters(ctx, q, &printers); err != nil {
		return nil, err
	}
	if len(printers) == 0 {
		return nil, apperror.Conflict("Configura una impresora de comandas activa con un agente activo antes de enviar el pedido.")
	}
	if len(printers) > 1 {
		return nil, apperror.Conflict("Deja activa una sola impresora de comandas.")
	}
	var jobs []shared.Object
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
		header := []string{label, fmt.Sprintf("Pedido #%d", o.Number), roundLabel, "Enviada: " + sent.In(shared.Lima).Format("02/01/2006 15:04")}
		if o.Kind == "DINE_IN" {
			for _, value := range objects(doc["tables"]) {
				t := value.(map[string]any)
				line := fmt.Sprintf("Mesa %d", intValue(t["number"], 0))
				if name := shared.String(t["name"]); name != "" {
					line += " · " + name
				}
				dest, _ := t["diningArea"].(map[string]any)
				header = append(header, line+" ("+shared.String(dest["name"])+")")
			}
		} else {
			dest := map[string]string{"TAKEAWAY": "Para llevar", "DELIVERY": "Delivery"}[o.Kind]
			if name := shared.String(doc["customerName"]); name != "" {
				dest += " · " + name
			}
			header = append(header, dest)
		}
		if notes := shared.String(doc["notes"]); notes != "" {
			header = append(header, "Nota del pedido: "+notes)
		}
		p := commandPayload{Area: area, Number: o.Number, Round: round, Sent: sent.UTC().Format(shared.JSONTime), HeaderLines: 2, Header: header, Items: items}
		p.render()
		var id string
		kind := area + "_COMMAND"
		err := insertCommandJob(ctx, q, fmt.Sprintf("command:%s:%d:%s", o.ID, round, area), printers[0], o.ID, kind, p, &id)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if _, err = linkPrintJobItem(ctx, q, id, item.ID); err != nil {
				return nil, err
			}
		}
		jobs = append(jobs, shared.Object{"id": id, "printerId": printers[0], "orderId": o.ID, "type": kind, "status": "PENDING", "owner": o.Owner})
	}
	return jobs, nil
}

func refreshCommandItems(ctx context.Context, q pgx.Tx, item string) error {
	pending, err := readPendingCommands(ctx, q, item)
	if err != nil {
		return err
	}
	for id, p := range pending {
		var current []commandItem
		for _, c := range p.Items {
			var active bool
			if err := readCommandItemQuantity(ctx, q, c.ID, &c.Quantity, &active); err != nil {
				return err
			}
			if active {
				current = append(current, c)
			}
		}
		if len(current) == 0 {
			if _, err = cancelPrintJob(ctx, q, id); err != nil {
				return err
			}
			continue
		}
		p.Items = current
		p.render()
		if _, err = writeCommandPayload(ctx, q, id, p); err != nil {
			return err
		}
	}
	return nil
}
