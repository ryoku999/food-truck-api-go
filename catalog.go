package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

const businessID = "00000000-0000-4000-8000-000000000001"
const areaBrief = `jsonb_build_object('id',pa.id,'name',pa.name,'code',pa.code,'active',pa.active)`
const productionView = `to_jsonb(t)||jsonb_build_object('counts',jsonb_build_object(
 'categories',(SELECT count(*) FROM categories WHERE "productionAreaId"=t.id),
 'products',(SELECT count(*) FROM products WHERE "productionAreaId"=t.id),
 'printers',(SELECT count(*) FROM printers WHERE "productionAreaId"=t.id)))`
const diningView = `to_jsonb(t)||jsonb_build_object(
 'tableCount',(SELECT count(*) FROM "tables" WHERE "diningAreaId"=t.id),
 'activeTableCount',(SELECT count(*) FROM "tables" WHERE "diningAreaId"=t.id AND active))`
const paymentMethodView = `to_jsonb(t)||jsonb_build_object('paymentCount',(SELECT count(*) FROM payments WHERE "paymentMethodId"=t.id))`
const tableSummary = `to_jsonb(t)-'diningAreaId'||jsonb_build_object('diningArea',(SELECT jsonb_build_object('id',da.id,'name',da.name) FROM dining_areas da WHERE da.id=t."diningAreaId"))`
const openOrder = `(SELECT jsonb_build_object('id',o.id,'number',o.number,'status',o.status,'total',trim_scale(o.total)::text,'openedAt',o."openedAt",
 'joinedTables',coalesce((SELECT jsonb_agg(jsonb_build_object('id',jt.id,'number',jt.number,'name',jt.name,'diningArea',jsonb_build_object('id',da.id,'name',da.name)) ORDER BY ot2."joinedAt")
 FROM order_tables ot2 JOIN "tables" jt ON jt.id=ot2."tableId" JOIN dining_areas da ON da.id=jt."diningAreaId" WHERE ot2."orderId"=o.id AND jt.id<>t.id),'[]'::jsonb))
 FROM order_tables ot JOIN orders o ON o.id=ot."orderId" WHERE ot."tableId"=t.id AND o.status IN ('DRAFT','SENT') ORDER BY ot."joinedAt" DESC LIMIT 1)`
const tableDetail = tableSummary + `||jsonb_build_object('openOrder',` + openOrder + `)`
const fileImage = `jsonb_build_object('originalName',f."originalName",'mimeType',f."mimeType",'size',f.size,'_assetBucket',f.bucket,'_assetKey',f."objectKey")`
const categoryView = `to_jsonb(t)-'productionAreaId'||jsonb_build_object(
 'productionArea',(SELECT ` + areaBrief + ` FROM production_areas pa WHERE pa.id=t."productionAreaId"),
 'productCount',(SELECT count(*) FROM products p WHERE p."categoryId"=t.id),
 'images',coalesce((SELECT jsonb_agg(to_jsonb(i)-'categoryId'||` + fileImage + ` ORDER BY i."sortOrder",i.id)
 FROM category_images i JOIN files f ON f.id=i."fileId" WHERE i."categoryId"=t.id),'[]'::jsonb))`
const optionView = `to_jsonb(mo)||jsonb_build_object('priceDelta',trim_scale(mo."priceDelta")::text)`
const modifierView = `to_jsonb(t)||jsonb_build_object('productCount',(SELECT count(*) FROM product_modifier_groups WHERE "modifierGroupId"=t.id),
 'options',coalesce((SELECT jsonb_agg(` + optionView + ` ORDER BY mo."sortOrder",mo.name)
 FROM modifier_options mo WHERE mo."modifierGroupId"=t.id),'[]'::jsonb))`
const businessView = `to_jsonb(b)-'logoFileId'||jsonb_build_object('logo',(SELECT jsonb_build_object('id',f.id)||` + fileImage + `
 FROM files f WHERE f.id=b."logoFileId"))`

type catalogSpec struct {
	route, table, fields, required, status, filters, order, view, detail, notFound string
}

func (a *application) catalogRoutes(r fiber.Router) {
	specs := []catalogSpec{
		{"/production-areas", "production_areas", "name code active", "name code", "active", "active code search", `t.active DESC,t.name,t.id`, productionView, productionView, "Area de produccion no encontrada"},
		{"/dining-areas", "dining_areas", "name description sortOrder active", "name", "active", "active search", `t."sortOrder",t.name,t.id`, diningView, diningView + `||jsonb_build_object('tables',coalesce((SELECT jsonb_agg(to_jsonb(dt)-'diningAreaId'-'createdAt'-'updatedAt' ORDER BY dt."sortOrder",dt.number) FROM "tables" dt WHERE dt."diningAreaId"=t.id),'[]'::jsonb))`, "Area del local no encontrada"},
		{"/tables", "tables", "diningAreaId number name capacity sortOrder active", "diningAreaId number", "status", "diningAreaId status active search", `(SELECT da."sortOrder" FROM dining_areas da WHERE da.id=t."diningAreaId"),t."sortOrder",t.number,t.id`, tableSummary, tableDetail, "Mesa no encontrada"},
		{"/categories", "categories", "name description productionAreaId active sortOrder", "name", "active", "active productionAreaId search", `t."sortOrder",t.name,t.id`, categoryView, categoryView, "Categoria no encontrada"},
		{"/payment-methods", "payment_methods", "code name active sortOrder", "code name", "active", "active code search", `t.active DESC,t."sortOrder",t.name,t.id`, paymentMethodView, paymentMethodView, "Metodo de pago no encontrado"},
		{"/modifier-groups", "modifier_groups", "name description selectionType minSelections maxSelections required active sortOrder", "name", "active", "active selectionType search", `t."sortOrder",t.name,t.id`, modifierView, modifierView, "Grupo de modificadores no encontrado"},
	}
	route(r, "GET", "/tables/map", 200, a.tableMap, a.auth())
	for _, s := range specs {
		readAuth := a.auth()
		if s.table == "modifier_groups" {
			readAuth = a.auth(managers)
		}
		route(r, "GET", s.route, 200, func(c fiber.Ctx) (any, error) { return a.catalogList(c, s) }, readAuth)
		route(r, "GET", s.route+"/:id", 200, func(c fiber.Ctx) (any, error) {
			return a.catalogRecord(c.Context(), a.pool, s, c.Params("id"), s.detail)
		}, readAuth)
		route(r, "POST", s.route, 201, func(c fiber.Ctx) (any, error) { return a.catalogWrite(c, s, false, true) }, a.auth(managers))
		route(r, "PATCH", s.route+"/:id", 200, func(c fiber.Ctx) (any, error) { return a.catalogWrite(c, s, false, false) }, a.auth(managers))
		roles := managers
		if s.table == "tables" {
			roles = cashiers
		}
		route(r, "PATCH", s.route+"/:id/status", 200, func(c fiber.Ctx) (any, error) { return a.catalogWrite(c, s, true, false) }, a.auth(roles))
	}
	route(r, "GET", "/business", 200, a.business, a.auth())
	route(r, "PUT", "/business", 200, a.saveBusiness, a.auth(managers))
	route(r, "PUT", "/business/logo", 200, a.businessLogo, a.auth(managers))
	route(r, "DELETE", "/business/logo", 200, a.businessLogo, a.auth(managers))
	a.imagesRoutes(r, "categories", "category_images", "categoryId", "CATEGORY_IMAGE")
	a.imagesRoutes(r, "products", "product_images", "productId", "PRODUCT_IMAGE")
	a.productRoutes(r)
	a.optionRoutes(r)
}

func (a *application) catalogRecord(ctx context.Context, q querier, s catalogSpec, id, projection string) (any, error) {
	data, err := readJSON(ctx, q, `SELECT `+projection+` FROM `+pgx.Identifier{s.table}.Sanitize()+` t WHERE t.id=$1`, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing(s.notFound)
	}
	if err != nil {
		return nil, err
	}
	return a.attachURLs(ctx, data)
}

type filters struct {
	values     []any
	conditions []string
}

func (f *filters) add(value any, condition string) {
	f.values = append(f.values, value)
	f.conditions = append(f.conditions, fmt.Sprintf(condition, len(f.values)))
}
func (f filters) where() string {
	if len(f.conditions) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(f.conditions, " AND ")
}

func (a *application) catalogList(c fiber.Ctx, s catalogSpec) (any, error) {
	var f filters
	known := strings.Fields(s.filters)
	for k := range c.Queries() {
		if !has(known, k) {
			return nil, bad("property " + k + " should not exist")
		}
	}
	for _, name := range known {
		raw := strings.TrimSpace(c.Query(name))
		if raw == "" {
			continue
		}
		switch name {
		case "search":
			field := `strpos(lower(t.name),lower($%d))>0`
			if s.table == "tables" {
				field = `(strpos(lower(t.name),lower($%[1]d))>0 OR t.number::text=$%[1]d)`
			}
			f.add(raw, field)
		case "active":
			val, err := queryBool(c, name)
			if err != nil {
				return nil, err
			}
			f.add(*val, `t.active=$%d`)
		case "productionAreaId", "diningAreaId":
			if _, err := uuid.Parse(raw); err != nil {
				return nil, bad(name + " must be a UUID")
			}
			f.add(raw, `t.`+pgx.Identifier{name}.Sanitize()+`=$%d`)
		default:
			f.add(raw, `t.`+pgx.Identifier{name}.Sanitize()+`=$%d`)
		}
	}
	sql := `SELECT coalesce(jsonb_agg(` + s.view + ` ORDER BY ` + s.order + `),'[]'::jsonb) FROM ` + pgx.Identifier{s.table}.Sanitize() + ` t` + f.where()
	v, err := readJSON(c.Context(), a.pool, sql, f.values...)
	if err != nil {
		return nil, err
	}
	return a.attachURLs(c.Context(), v)
}

func dbValue(v any) any {
	if n, ok := v.(json.Number); ok {
		if x, err := n.Int64(); err == nil {
			return x
		}
		return n.String()
	}
	return v
}

// All identifiers originate from the declared fields for the concrete endpoint.
func writeCatalog(ctx context.Context, q querier, table, id string, body object, updated bool) (string, error) {
	keys := make([]string, 0, len(body))
	values := make([]any, 0, len(body)+1)
	var setters, placeholders []string
	for key, value := range body {
		k := pgx.Identifier{key}.Sanitize()
		keys = append(keys, k)
		values = append(values, dbValue(value))
		p := fmt.Sprintf("$%d", len(values))
		placeholders = append(placeholders, p)
		setters = append(setters, k+"="+p)
	}
	name := pgx.Identifier{table}.Sanitize()
	var sql string
	if id == "" {
		if len(keys) == 0 {
			sql = "INSERT INTO " + name + " DEFAULT VALUES"
		} else {
			sql = "INSERT INTO " + name + " (" + strings.Join(keys, ",") + ") VALUES (" + strings.Join(placeholders, ",") + ")"
		}
	} else {
		if updated {
			setters = append(setters, `"updatedAt"=CURRENT_TIMESTAMP`)
		}
		if len(setters) == 0 {
			return "", bad("Debe enviar al menos un campo para actualizar")
		}
		values = append(values, id)
		sql = fmt.Sprintf("UPDATE %s SET %s WHERE id=$%d", name, strings.Join(setters, ","), len(values))
	}
	var result string
	err := q.QueryRow(ctx, sql+" RETURNING id::text", values...).Scan(&result)
	return result, err
}

func validateCatalog(body object, required string) error {
	var issues []string
	for _, k := range strings.Fields(required) {
		if body[k] == nil {
			issues = append(issues, k+" should not be empty")
		}
	}
	for key, v := range body {
		if v == nil {
			continue
		}
		switch key {
		case "name", "description", "tradeName", "documentNumber", "address", "email", "phone", "customerName", "customerPhone", "notes", "currencyCode":
			value, ok := v.(string)
			if !ok || (key == "name" && strings.TrimSpace(value) == "") || len(value) > 4000 {
				issues = append(issues, key+" must be a valid string")
				continue
			}
			body[key] = strings.TrimSpace(value)
		case "active", "available", "featured", "required", "isPrimary":
			if _, ok := v.(bool); !ok {
				issues = append(issues, key+" must be a boolean value")
			}
		case "sortOrder", "minSelections", "maxSelections", "capacity", "number", "quantity":
			n, ok := v.(json.Number)
			val, err := n.Int64()
			if !ok || err != nil || val < 0 || val > 2147483647 || (val == 0 && has([]string{"capacity", "number", "quantity"}, key)) {
				issues = append(issues, key+" must be a valid integer")
			}
		case "basePrice", "price", "priceDelta", "additionalPrice":
			n, err := money(v, key == "priceDelta")
			if err != nil {
				issues = append(issues, key+" must be a valid amount")
			} else {
				body[key] = n.String()
			}
		case "diningAreaId", "productionAreaId", "categoryId", "fileId", "productId", "modifierGroupId":
			if _, err := uuid.Parse(str(v)); err != nil {
				issues = append(issues, key+" must be a UUID")
			}
		}
	}
	if len(issues) > 0 {
		return &apiError{status: 400, message: issues}
	}
	return nil
}

func money(value any, allowNegative bool) (decimal.Decimal, error) {
	raw := str(value)
	if n, ok := value.(json.Number); ok {
		raw = n.String()
	}
	d, err := decimal.NewFromString(raw)
	if err != nil || !d.Equal(d.Round(2)) || d.Abs().GreaterThan(decimal.RequireFromString("99999999.99")) || (!allowNegative && d.IsNegative()) {
		return decimal.Zero, bad("Monto inválido")
	}
	return d, nil
}

func assertActive(ctx context.Context, q querier, table, id, message string) error {
	var active bool
	err := q.QueryRow(ctx, `SELECT active FROM `+pgx.Identifier{table}.Sanitize()+` WHERE id=$1 FOR KEY SHARE`, id).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !active {
		return conflict(message)
	}
	return err
}

func (a *application) catalogWrite(c fiber.Ctx, s catalogSpec, status, create bool) (any, error) {
	fields, required := s.fields, ""
	if create {
		required = s.required
	}
	if !create && !status {
		switch s.table {
		case "production_areas", "payment_methods":
			fields = strings.TrimSpace(strings.Replace(fields, "active", "", 1))
		}
	}
	if status {
		fields, required = s.status, s.status
	}
	body, err := requestBody(c, strings.Fields(fields)...)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, bad("Debe enviar al menos un campo para actualizar")
	}
	if err = validateCatalog(body, required); err != nil {
		return nil, err
	}
	ctx, id := c.Context(), c.Params("id")
	v, err := inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		if s.table == "modifier_groups" && !status {
			if err := modifierRules(ctx, tx, id, body); err != nil {
				return nil, err
			}
		}
		if s.table == "tables" {
			if area := str(body["diningAreaId"]); area != "" {
				if err := assertActive(ctx, tx, "dining_areas", area, "El area del local no esta activa"); err != nil {
					return nil, err
				}
			}
			if id != "" && (status || body["active"] == false) {
				var locked string
				if err := tx.QueryRow(ctx, `SELECT id::text FROM "tables" WHERE id=$1 FOR UPDATE`, id).Scan(&locked); err != nil {
					return nil, err
				}
				var isOpen bool
				if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM order_tables ot JOIN orders o ON o.id=ot."orderId" WHERE ot."tableId"=$1 AND o.status IN ('DRAFT','SENT'))`, id).Scan(&isOpen); err != nil {
					return nil, err
				}
				if isOpen && body["status"] != "OCCUPIED" {
					return nil, conflict("La mesa tiene un pedido abierto y no puede liberarse o deshabilitarse")
				}
				if !isOpen && body["status"] == "OCCUPIED" {
					return nil, conflict("Una mesa solo puede marcarse ocupada mediante un pedido abierto")
				}
			}
		}
		if s.table == "dining_areas" && id != "" && body["active"] == false {
			var activeTables bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM "tables" WHERE "diningAreaId"=$1 AND active)`, id).Scan(&activeTables); err != nil {
				return nil, err
			}
			if activeTables {
				return nil, conflict("El area tiene mesas activas")
			}
		}
		area := str(body["productionAreaId"])
		if s.table == "categories" && status && body["active"] == true {
			var linked *string
			if err := tx.QueryRow(ctx, `SELECT "productionAreaId"::text FROM categories WHERE id=$1 FOR UPDATE`, id).Scan(&linked); err != nil {
				return nil, err
			}
			if linked != nil {
				area = *linked
			}
		}
		if area != "" {
			if err := assertActive(ctx, tx, "production_areas", area, "El area de produccion no esta activa"); err != nil {
				return nil, err
			}
		}
		saved, err := writeCatalog(ctx, tx, s.table, id, body, true)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, missing(s.notFound)
		}
		if err != nil {
			return nil, err
		}
		projection := s.view
		if !create && s.table == "tables" {
			projection = s.detail
		}
		return a.catalogRecord(ctx, tx, s, saved, projection)
	})
	if err == nil && s.table == "tables" {
		if status {
			a.emit("table.status.changed", object{"tableId": id, "status": body["status"], "orderId": nil}, operators)
		} else {
			a.emit("table-map.changed", object{}, operators)
		}
	}
	return v, err
}

func (a *application) attachURLs(ctx context.Context, data any) (any, error) {
	raw, ok := data.(json.RawMessage)
	if !ok {
		return data, nil
	}
	var value any
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if err := d.Decode(&value); err != nil {
		return nil, err
	}
	var visit func(any) error
	visit = func(v any) error {
		switch x := v.(type) {
		case []any:
			for _, q := range x {
				if err := visit(q); err != nil {
					return err
				}
			}
		case map[string]any:
			if bucket, ok := x["_assetBucket"].(string); ok {
				signed, err := a.storage.public.PresignedGetObject(ctx, bucket, str(x["_assetKey"]), a.storage.expiry, nil)
				if err != nil {
					return err
				}
				delete(x, "_assetBucket")
				delete(x, "_assetKey")
				x["url"] = signed.String()
			}
			for _, q := range x {
				if err := visit(q); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(value); err != nil {
		return nil, err
	}
	return value, nil
}

func (a *application) tableMap(c fiber.Ctx) (any, error) {
	active, err := queryBool(c, "includeInactive")
	if err != nil {
		return nil, err
	}
	return readJSON(c.Context(), a.pool, `SELECT jsonb_build_object('areas',coalesce(jsonb_agg(jsonb_build_object(
 'id',da.id,'name',da.name,'sortOrder',da."sortOrder",'active',da.active,'tables',
 coalesce((SELECT jsonb_agg(to_jsonb(t)-'diningAreaId'-'createdAt'-'updatedAt'||jsonb_build_object('openOrder',`+openOrder+`) ORDER BY t."sortOrder",t.number)
 FROM "tables" t WHERE t."diningAreaId"=da.id AND ($2 OR t.active)),'[]'::jsonb)) ORDER BY da."sortOrder",da.name),'[]'::jsonb))
 FROM dining_areas da WHERE (NULLIF($1,'') IS NULL OR da.id=NULLIF($1,'')::uuid) AND ($2 OR da.active)`, c.Query("diningAreaId"), active != nil && *active)
}

func (a *application) business(c fiber.Ctx) (any, error) {
	return a.readBusiness(c.Context(), a.pool)
}
func (a *application) readBusiness(ctx context.Context, q querier) (any, error) {
	v, err := readJSON(ctx, q, `SELECT `+businessView+` FROM businesses b WHERE b.id=$1`, businessID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("La configuracion del negocio no existe")
	}
	if err != nil {
		return nil, err
	}
	return a.attachURLs(ctx, v)
}
func (a *application) saveBusiness(c fiber.Ctx) (any, error) {
	body, err := requestBody(c, "name", "tradeName", "description", "documentNumber", "phone", "email", "address", "currencyCode")
	if err != nil {
		return nil, err
	}
	if err = validateCatalog(body, "name"); err != nil {
		return nil, err
	}
	if body["currencyCode"] == nil {
		body["currencyCode"] = "PEN"
	}
	ctx := c.Context()
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		_, err := tx.Exec(ctx, `INSERT INTO businesses (id,name,"currencyCode") VALUES ($1,$2,$3) ON CONFLICT (id) DO NOTHING`, businessID, body["name"], body["currencyCode"])
		if err != nil {
			return nil, err
		}
		if _, err = writeCatalog(ctx, tx, "businesses", businessID, body, true); err != nil {
			return nil, err
		}
		if err = audit(ctx, tx, "UPDATE", "Business", businessID, currentUser(c).ID, "Actualización de configuración del negocio"); err != nil {
			return nil, err
		}
		return a.readBusiness(ctx, tx)
	})
}
func (a *application) businessLogo(c fiber.Ctx) (any, error) {
	var file any
	if c.Method() == "PUT" {
		b, err := requestBody(c, "fileId")
		if err != nil {
			return nil, err
		}
		if err = validateCatalog(b, "fileId"); err != nil {
			return nil, err
		}
		file = b["fileId"]
	}
	ctx := c.Context()
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		if file != nil {
			if err := requireFile(ctx, tx, str(file), "LOGO"); err != nil {
				return nil, err
			}
		}
		if _, err := writeCatalog(ctx, tx, "businesses", businessID, object{"logoFileId": file}, true); err != nil {
			return nil, err
		}
		if err := audit(ctx, tx, "UPDATE", "Business", businessID, currentUser(c).ID, "Cambio de logo del negocio"); err != nil {
			return nil, err
		}
		return a.readBusiness(ctx, tx)
	})
}
func requireFile(ctx context.Context, q querier, id, kind string) error {
	var found string
	err := q.QueryRow(ctx, `SELECT type FROM files WHERE id=$1 FOR KEY SHARE`, id).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return missing("Archivo no encontrado")
	}
	if err == nil && found != kind {
		return bad("El tipo de archivo no es valido para este recurso")
	}
	return err
}
