package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

const variantView = `to_jsonb(v)||jsonb_build_object('price',trim_scale(v.price)::text)`
const comboItemView = `to_jsonb(ci)-'comboGroupId'||jsonb_build_object('additionalPrice',trim_scale(ci."additionalPrice")::text)`
const comboGroupView = `to_jsonb(g)||jsonb_build_object('items',
 coalesce((SELECT jsonb_agg(` + comboItemView + ` ORDER BY ci."sortOrder",ci.id) FROM combo_group_items ci
 WHERE ci."comboGroupId"=g.id AND (NOT menu_only OR ci.active)),'[]'::jsonb))`
const productView = `to_jsonb(p)-'categoryId'-'productionAreaId'||jsonb_build_object(
 'basePrice',trim_scale(p."basePrice")::text,
 'category',(SELECT jsonb_build_object('id',c.id,'name',c.name,'active',c.active) FROM categories c WHERE c.id=p."categoryId"),
 'productionArea',(SELECT ` + areaBrief + ` FROM production_areas pa WHERE pa.id=p."productionAreaId"),
 'images',coalesce((SELECT jsonb_agg(to_jsonb(i)-'productId'||` + fileImage + ` ORDER BY i."isPrimary" DESC,i."sortOrder",i.id)
 FROM product_images i JOIN files f ON f.id=i."fileId" WHERE i."productId"=p.id),'[]'::jsonb),
 'variants',coalesce((SELECT jsonb_agg(` + variantView + ` ORDER BY v."sortOrder",v.name) FROM product_variants v WHERE v."productId"=p.id AND (NOT menu_only OR v.active AND v.available)),'[]'::jsonb),
 'modifierGroups',coalesce((SELECT jsonb_agg(to_jsonb(g)-'createdAt'-'updatedAt'||jsonb_build_object('sortOrder',l."sortOrder",'options',
 coalesce((SELECT jsonb_agg(` + optionView + `-'modifierGroupId'-'createdAt'-'updatedAt' ORDER BY mo."sortOrder",mo.name) FROM modifier_options mo
 WHERE mo."modifierGroupId"=g.id AND (NOT menu_only OR mo.active AND mo.available)),'[]'::jsonb)) ORDER BY l."sortOrder",g.id)
 FROM product_modifier_groups l JOIN modifier_groups g ON g.id=l."modifierGroupId" WHERE l."productId"=p.id AND (NOT menu_only OR g.active)),'[]'::jsonb),
 'comboGroups',coalesce((SELECT jsonb_agg(` + comboGroupView + ` ORDER BY g."sortOrder",g.id) FROM combo_groups g WHERE g."comboProductId"=p.id),'[]'::jsonb))`

func pageData(c fiber.Ctx, fallbackSort, fallbackDirection string, sortFields ...string) (int, int, string, error) {
	page, err := queryInt(c, "page", 1, 1, 1000000)
	if err != nil {
		return 0, 0, "", err
	}
	size, err := queryInt(c, "pageSize", 20, 1, 100)
	if err != nil {
		return 0, 0, "", err
	}
	sortField := c.Query("sortBy", fallbackSort)
	direction := c.Query("sortOrder", fallbackDirection)
	if !has(sortFields, sortField) || !has([]string{"asc", "desc"}, direction) {
		return 0, 0, "", bad("Ordenamiento inválido")
	}
	return page, size, `t.` + pgx.Identifier{sortField}.Sanitize() + " " + direction + ",t.id", nil
}
func paginated(ctx context.Context, q querier, f filters, page, size int, sql, order string) (any, error) {
	where := f.where()
	args := f.values
	return readJSON(ctx, q, `WITH source AS (`+sql+where+`), count_rows AS (SELECT count(*) AS n FROM source),
 window_rows AS (SELECT t.* FROM source t ORDER BY `+order+` LIMIT `+strconv.Itoa(size)+` OFFSET `+strconv.Itoa((page-1)*size)+`)
 SELECT jsonb_build_object('items',coalesce((SELECT jsonb_agg(t.payload ORDER BY `+order+`) FROM window_rows t),'[]'::jsonb),
 'meta',jsonb_build_object('page',`+strconv.Itoa(page)+`,'pageSize',`+strconv.Itoa(size)+`,'total',n,'pageCount',ceil(n::numeric/`+strconv.Itoa(size)+`))) FROM count_rows`, args...)
}

func (a *application) productRoutes(r fiber.Router) {
	route(r, "GET", "/products/menu", 200, a.productMenu, a.auth())
	route(r, "GET", "/products", 200, a.productList, a.auth(managers))
	route(r, "GET", "/products/:id", 200, func(c fiber.Ctx) (any, error) { return a.product(c.Context(), a.pool, c.Params("id")) }, a.auth())
	for _, spec := range []struct {
		method, path, fields, required string
		status                         int
	}{
		{"POST", "/products", "categoryId productionAreaId name description basePrice active available featured sortOrder", "categoryId name basePrice", 201},
		{"PATCH", "/products/:id", "categoryId productionAreaId name description basePrice featured sortOrder", "", 200},
		{"PATCH", "/products/:id/status", "active", "active", 200},
		{"PATCH", "/products/:id/availability", "available", "available", 200},
	} {
		route(r, spec.method, spec.path, spec.status, func(c fiber.Ctx) (any, error) { return a.productWrite(c, spec.fields, spec.required) }, a.auth(managers))
	}
	route(r, "POST", "/products/:id/variants", 201, func(c fiber.Ctx) (any, error) {
		return a.variantWrite(c, "name price active available sortOrder", "name price", true)
	}, a.auth(managers))
	route(r, "PATCH", "/product-variants/:id", 200, func(c fiber.Ctx) (any, error) {
		return a.variantWrite(c, "name price active sortOrder", "", false)
	}, a.auth(managers))
	route(r, "PATCH", "/product-variants/:id/availability", 200, func(c fiber.Ctx) (any, error) {
		return a.variantWrite(c, "available", "available", false)
	}, a.auth(managers))
	route(r, "PUT", "/products/:id/modifier-groups", 200, a.replaceModifierGroups, a.auth(managers))
	route(r, "DELETE", "/products/:id/modifier-groups/:groupId", 200, func(c fiber.Ctx) (any, error) {
		return inTx(c.Context(), a, func(tx pgx.Tx) (any, error) {
			id := c.Params("id")
			tag, err := tx.Exec(c.Context(), `DELETE FROM product_modifier_groups WHERE "productId"=$1 AND "modifierGroupId"=$2`, id, c.Params("groupId"))
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() != 1 {
				return nil, missing("Asignacion de modificador no encontrada")
			}
			return a.product(c.Context(), tx, id)
		})
	}, a.auth(managers))
	route(r, "POST", "/products/:id/combo-groups", 201, a.comboGroupWrite, a.auth(managers))
	route(r, "PATCH", "/combo-groups/:id", 200, a.comboGroupWrite, a.auth(managers))
	route(r, "POST", "/combo-groups/:id/items", 201, a.comboItemWrite, a.auth(managers))
	route(r, "PATCH", "/combo-group-items/:id", 200, a.comboItemWrite, a.auth(managers))
	route(r, "DELETE", "/combo-group-items/:id", 200, func(c fiber.Ctx) (any, error) {
		tag, err := a.pool.Exec(c.Context(), `DELETE FROM combo_group_items WHERE id=$1`, c.Params("id"))
		if err == nil && tag.RowsAffected() == 0 {
			return nil, missing("Item de combo no encontrado")
		}
		return object{"message": "Item de combo eliminado correctamente"}, err
	}, a.auth(managers))
}

func (a *application) product(ctx context.Context, q querier, id string) (any, error) {
	v, err := readJSON(ctx, q, `SELECT `+productView+` FROM products p CROSS JOIN (SELECT false AS menu_only) m WHERE p.id=$1`, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, missing("Producto no encontrado")
	}
	if err != nil {
		return nil, err
	}
	return a.attachURLs(ctx, v)
}
func (a *application) productWrite(c fiber.Ctx, fields, required string) (any, error) {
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
	ctx := c.Context()
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		id := c.Params("id")
		if body["active"] == false {
			body["available"] = false
		}
		if id != "" && (body["active"] == true || body["available"] == true) {
			var category string
			var area *string
			var active bool
			err := tx.QueryRow(ctx, `SELECT "categoryId"::text,"productionAreaId"::text,active FROM products WHERE id=$1 FOR UPDATE`, id).Scan(&category, &area, &active)
			if err != nil {
				return nil, err
			}
			if body["available"] == true && !active {
				return nil, conflict("Un producto inactivo no puede estar disponible")
			}
			if body["active"] == true {
				if err := assertActive(ctx, tx, "categories", category, "La categoria no esta activa"); err != nil {
					return nil, err
				}
				if area != nil {
					if err := assertActive(ctx, tx, "production_areas", *area, "El area de produccion no esta activa"); err != nil {
						return nil, err
					}
				}
			}
		}
		for _, x := range []struct{ field, table, message string }{{"categoryId", "categories", "La categoria no esta activa"}, {"productionAreaId", "production_areas", "El area de produccion no esta activa"}} {
			if id := str(body[x.field]); id != "" {
				if err := assertActive(ctx, tx, x.table, id, x.message); err != nil {
					return nil, err
				}
			}
		}
		id, err := writeCatalog(ctx, tx, "products", id, body, true)
		if err != nil {
			return nil, err
		}
		return a.product(ctx, tx, id)
	})
}
func (a *application) productList(c fiber.Ctx) (any, error) {
	page, size, order, err := pageData(c, "sortOrder", "asc", "name", "basePrice", "sortOrder", "createdAt")
	if err != nil {
		return nil, err
	}
	var f filters
	for _, k := range []string{"categoryId", "productionAreaId"} {
		if v := c.Query(k); v != "" {
			f.add(v, `p.`+pgx.Identifier{k}.Sanitize()+`=$%d`)
		}
	}
	for _, k := range []string{"active", "available", "featured"} {
		b, err := queryBool(c, k)
		if err != nil {
			return nil, err
		}
		if b != nil {
			f.add(*b, `p.`+pgx.Identifier{k}.Sanitize()+`=$%d`)
		}
	}
	if v := strings.TrimSpace(c.Query("search")); v != "" {
		f.add(v, `(strpos(lower(p.name),lower($%[1]d))>0 OR strpos(lower(p.description),lower($%[1]d))>0)`)
	}
	v, err := paginated(c.Context(), a.pool, f, page, size, `SELECT p.id,p.name,p."basePrice",p."sortOrder",p."createdAt",`+productView+` AS payload FROM products p CROSS JOIN (SELECT false AS menu_only) m`, order)
	if err != nil {
		return nil, err
	}
	return a.attachURLs(c.Context(), v)
}
func (a *application) productMenu(c fiber.Ctx) (any, error) {
	featured, err := queryBool(c, "featured")
	if err != nil {
		return nil, err
	}
	v, err := readJSON(c.Context(), a.pool, `SELECT jsonb_build_object('categories',coalesce(jsonb_agg(to_jsonb(cat)-'active'-'productionAreaId'-'createdAt'-'updatedAt'||jsonb_build_object('products',items) ORDER BY cat."sortOrder",cat.name),'[]'::jsonb))
 FROM categories cat CROSS JOIN LATERAL (SELECT jsonb_agg(`+productView+` ORDER BY p."sortOrder",p.name) AS items
 FROM products p CROSS JOIN (SELECT true AS menu_only) m WHERE p."categoryId"=cat.id AND p.active AND p.available
 AND ($3::boolean IS NULL OR p.featured=$3) AND (NULLIF($2,'') IS NULL OR p."productionAreaId"=NULLIF($2,'')::uuid)
 AND ($4='' OR strpos(lower(p.name),lower($4))>0)) menu
 WHERE cat.active AND (NULLIF($1,'') IS NULL OR cat.id=NULLIF($1,'')::uuid) AND menu.items IS NOT NULL`, c.Query("categoryId"), c.Query("productionAreaId"), featured, strings.TrimSpace(c.Query("search")))
	if err != nil {
		return nil, err
	}
	return a.attachURLs(c.Context(), v)
}
func (a *application) variantWrite(c fiber.Ctx, fields, required string, create bool) (any, error) {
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
	id := c.Params("id")
	if create {
		body["productId"] = id
		id = ""
	}
	if body["active"] == false {
		body["available"] = false
	}
	ctx := c.Context()
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		if body["available"] == true && id != "" {
			if err := assertActive(ctx, tx, "product_variants", id, "La variante no esta activa"); err != nil {
				return nil, err
			}
		}
		v, err := writeCatalog(ctx, tx, "product_variants", id, body, true)
		if err != nil {
			return nil, err
		}
		return readJSON(ctx, tx, `SELECT `+variantView+` FROM product_variants v WHERE v.id=$1`, v)
	})
}

func (a *application) imagesRoutes(r fiber.Router, path, table, parent, kind string) {
	for _, spec := range []struct {
		method, route string
		code          int
	}{
		{"POST", "/" + path + "/:id/images", 201}, {"PATCH", "/" + path + "/:id/images/:fileId", 200}, {"DELETE", "/" + path + "/:id/images/:fileId", 200},
	} {
		route(r, spec.method, spec.route, spec.code, func(c fiber.Ctx) (any, error) {
			ctx, id, file := c.Context(), c.Params("id"), c.Params("fileId")
			keys := []string{"sortOrder"}
			if table == "product_images" {
				keys = append(keys, "isPrimary")
			}
			if spec.method == "POST" {
				keys = append(keys, "fileId")
			}
			body, err := requestBody(c, keys...)
			if err != nil {
				return nil, err
			}
			required := ""
			if spec.method == "POST" {
				required = "fileId"
				file = str(body["fileId"])
			}
			if err = validateCatalog(body, required); err != nil {
				return nil, err
			}
			return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
				var row string
				var primary bool
				tableName, parentColumn := pgx.Identifier{table}.Sanitize(), pgx.Identifier{parent}.Sanitize()
				var locked string
				if err := tx.QueryRow(ctx, `SELECT id::text FROM `+pgx.Identifier{path}.Sanitize()+` WHERE id=$1 FOR UPDATE`, id).Scan(&locked); err != nil {
					return nil, err
				}
				if spec.method != "POST" {
					primaryColumn := "false"
					if table == "product_images" {
						primaryColumn = `"isPrimary"`
					}
					if err := tx.QueryRow(ctx, `SELECT id::text,`+primaryColumn+` FROM `+tableName+` WHERE `+parentColumn+`=$1 AND "fileId"=$2 FOR UPDATE`, id, file).Scan(&row, &primary); err != nil {
						return nil, err
					}
				}
				if spec.method == "DELETE" {
					if _, err := tx.Exec(ctx, `DELETE FROM `+tableName+` WHERE id=$1`, row); err != nil {
						return nil, err
					}
					if table == "product_images" {
						if primary {
							if _, err := tx.Exec(ctx, `UPDATE product_images SET "isPrimary"=true WHERE id=(SELECT id FROM product_images WHERE "productId"=$1 ORDER BY "sortOrder",id LIMIT 1)`, id); err != nil {
								return nil, err
							}
						}
						return a.product(ctx, tx, id)
					}
					return a.catalogRecord(ctx, tx, catalogSpec{table: "categories", notFound: "Categoria no encontrada"}, id, categoryView)
				}
				if spec.method == "POST" {
					if err := requireFile(ctx, tx, file, kind); err != nil {
						return nil, err
					}
					body[parent] = id
					if table == "product_images" && body["isPrimary"] == nil {
						var first bool
						if err := tx.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM product_images WHERE "productId"=$1)`, id).Scan(&first); err != nil {
							return nil, err
						}
						body["isPrimary"] = first
					}
				}
				if primary && body["isPrimary"] == false {
					return nil, bad("Asigne otra imagen principal antes de quitar la actual")
				}
				if table == "product_images" && body["isPrimary"] == true {
					if _, err := tx.Exec(ctx, `UPDATE product_images SET "isPrimary"=false WHERE "productId"=$1`, id); err != nil {
						return nil, err
					}
				}
				if _, err := writeCatalog(ctx, tx, table, row, body, false); err != nil {
					return nil, err
				}
				if table == "product_images" {
					return a.product(ctx, tx, id)
				}
				return a.catalogRecord(ctx, tx, catalogSpec{table: "categories", notFound: "Categoria no encontrada"}, id, categoryView)
			})
		}, a.auth(managers))
	}
}

func (a *application) replaceModifierGroups(c fiber.Ctx) (any, error) {
	b, err := requestBody(c, "groups")
	if err != nil {
		return nil, err
	}
	groups, ok := b["groups"].([]any)
	if !ok || len(groups) > 100 {
		return nil, bad("groups must be an array")
	}
	ctx, id := c.Context(), c.Params("id")
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM products WHERE id=$1 FOR UPDATE`, id).Scan(&locked); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM product_modifier_groups WHERE "productId"=$1`, id); err != nil {
			return nil, err
		}
		for _, input := range groups {
			g, ok := input.(map[string]any)
			if !ok {
				return nil, bad("Grupo inválido")
			}
			if err := validateCatalog(g, "modifierGroupId"); err != nil {
				return nil, err
			}
			order := g["sortOrder"]
			if order == nil {
				order = json.Number("0")
			}
			if _, err := tx.Exec(ctx, `INSERT INTO product_modifier_groups ("productId","modifierGroupId","sortOrder") VALUES ($1,$2,$3)`, id, g["modifierGroupId"], dbValue(order)); err != nil {
				return nil, err
			}
		}
		return a.product(ctx, tx, id)
	})
}

func (a *application) comboGroupWrite(c fiber.Ctx) (any, error) {
	body, err := requestBody(c, "name", "minSelections", "maxSelections", "sortOrder")
	if err != nil {
		return nil, err
	}
	id, required := c.Params("id"), ""
	if c.Method() == "POST" {
		body["comboProductId"] = id
		id = ""
		required = "name"
	}
	if err = validateCatalog(body, required); err != nil {
		return nil, err
	}
	ctx := c.Context()
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		min, max := 1, 1
		if id != "" {
			if err := tx.QueryRow(ctx, `SELECT "minSelections","maxSelections" FROM combo_groups WHERE id=$1 FOR UPDATE`, id).Scan(&min, &max); err != nil {
				return nil, err
			}
		}
		if n, ok := body["minSelections"].(json.Number); ok {
			min, _ = strconv.Atoi(n.String())
		}
		if n, ok := body["maxSelections"].(json.Number); ok {
			max, _ = strconv.Atoi(n.String())
		}
		if max < min || max < 1 {
			return nil, bad("maxSelections debe ser mayor o igual que minSelections")
		}
		saved, err := writeCatalog(ctx, tx, "combo_groups", id, body, false)
		if err != nil {
			return nil, err
		}
		return readJSON(ctx, tx, `SELECT `+comboGroupView+` FROM combo_groups g CROSS JOIN (SELECT false AS menu_only) m WHERE g.id=$1`, saved)
	})
}
func (a *application) comboItemWrite(c fiber.Ctx) (any, error) {
	body, err := requestBody(c, "productId", "additionalPrice", "active", "sortOrder")
	if err != nil {
		return nil, err
	}
	id, required := c.Params("id"), ""
	if c.Method() == "POST" {
		body["comboGroupId"] = id
		id = ""
		required = "productId"
	}
	if err = validateCatalog(body, required); err != nil {
		return nil, err
	}
	ctx := c.Context()
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		if pID := str(body["productId"]); pID != "" {
			var name, owner string
			group := str(body["comboGroupId"])
			if group == "" {
				if err := tx.QueryRow(ctx, `SELECT "comboGroupId"::text FROM combo_group_items WHERE id=$1`, id).Scan(&group); err != nil {
					return nil, err
				}
			}
			if err := tx.QueryRow(ctx, `SELECT p.name,g."comboProductId"::text FROM products p CROSS JOIN combo_groups g WHERE p.id=$1 AND g.id=$2`, pID, group).Scan(&name, &owner); err != nil {
				return nil, err
			}
			if pID == owner {
				return nil, bad("Un combo no puede incluirse a sí mismo")
			}
			body["productNameSnapshot"] = name
		}
		saved, err := writeCatalog(ctx, tx, "combo_group_items", id, body, false)
		if err != nil {
			return nil, err
		}
		return readJSON(ctx, tx, `SELECT `+comboItemView+` FROM combo_group_items ci WHERE ci.id=$1`, saved)
	})
}
func modifierRules(ctx context.Context, q querier, id string, body object) error {
	mode, min := "MULTIPLE", 0
	var max *int
	required := false
	if id != "" {
		if err := q.QueryRow(ctx, `SELECT "selectionType","minSelections","maxSelections",required FROM modifier_groups WHERE id=$1 FOR UPDATE`, id).Scan(&mode, &min, &max, &required); err != nil {
			return err
		}
	}
	if s := str(body["selectionType"]); s != "" {
		mode = s
	}
	if n, ok := body["minSelections"].(json.Number); ok {
		min, _ = strconv.Atoi(n.String())
	}
	if val, exists := body["maxSelections"]; exists {
		max = nil
		if n, ok := val.(json.Number); ok {
			v, _ := strconv.Atoi(n.String())
			max = &v
		}
	}
	if value, ok := body["required"].(bool); ok {
		required = value
	}
	if required && min == 0 {
		if id != "" || body["minSelections"] != nil {
			return bad("Un grupo requerido debe permitir al menos una seleccion")
		}
		min = 1
	}
	if mode == "SINGLE" {
		if max != nil && *max != 1 {
			return bad("Un grupo de seleccion simple debe tener maxSelections igual a 1")
		}
		one := 1
		max = &one
	}
	if max != nil && min > *max {
		return bad("maxSelections debe ser mayor o igual que minSelections")
	}
	body["minSelections"], body["required"] = min, required
	if max != nil {
		body["maxSelections"] = *max
	} else {
		body["maxSelections"] = nil
	}
	return nil
}
func (a *application) optionRoutes(r fiber.Router) {
	for _, x := range []struct {
		method, path, fields, required string
		status                         int
	}{
		{"POST", "/modifier-groups/:id/options", "name priceDelta active available sortOrder", "name", 201},
		{"PATCH", "/modifier-options/:id", "name priceDelta sortOrder", "", 200},
		{"PATCH", "/modifier-options/:id/status", "active available", "", 200},
	} {
		route(r, x.method, x.path, x.status, func(c fiber.Ctx) (any, error) {
			b, err := requestBody(c, strings.Fields(x.fields)...)
			if err != nil {
				return nil, err
			}
			if len(b) == 0 {
				return nil, bad("Debe enviar al menos un campo para actualizar")
			}
			if err = validateCatalog(b, x.required); err != nil {
				return nil, err
			}
			if b["active"] == false {
				b["available"] = false
			}
			id := c.Params("id")
			if x.method == "POST" {
				b["modifierGroupId"] = id
				id = ""
			}
			ctx := c.Context()
			return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
				saved, err := writeCatalog(ctx, tx, "modifier_options", id, b, true)
				if err != nil {
					return nil, err
				}
				return readJSON(ctx, tx, `SELECT `+optionView+` FROM modifier_options mo WHERE mo.id=$1`, saved)
			})
		}, a.auth(managers))
	}
}
