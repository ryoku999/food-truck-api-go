package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/modules/files"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5"
)

func (a *Service) product(ctx context.Context, q postgres.Querier, id string) (any, error) {
	v, err := readProduct(ctx, q, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.Missing("Producto no encontrado")
	}
	if err != nil {
		return nil, err
	}
	return a.attachURLs(ctx, v)
}

func (a *Service) productWrite(ctx context.Context, body shared.Object, routeID string, required string) (any, error) {
	var err error
	if len(body) == 0 {
		return nil, apperror.Bad("Debe enviar al menos un campo para actualizar")
	}
	if err = shared.ValidateFields(body, required); err != nil {
		return nil, err
	}
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		id := routeID
		if body["active"] == false {
			body["available"] = false
		}
		if id != "" && (body["active"] == true || body["available"] == true) {
			var category string
			var area *string
			var active bool
			err := lockProductAvailability(ctx, tx, id, &category, &area, &active)
			if err != nil {
				return nil, err
			}
			if body["available"] == true && !active {
				return nil, apperror.Conflict("Un producto inactivo no puede estar disponible")
			}
			if body["active"] == true {
				if err := requireActiveCategory(ctx, tx, category, "La categoria no esta activa"); err != nil {
					return nil, err
				}
				if area != nil {
					if err := requireActiveProductionArea(ctx, tx, *area, "El area de produccion no esta activa"); err != nil {
						return nil, err
					}
				}
			}
		}
		for _, x := range []struct{ field, table, message string }{{"categoryId", "categories", "La categoria no esta activa"}, {"productionAreaId", "production_areas", "El area de produccion no esta activa"}} {
			if id := shared.String(body[x.field]); id != "" {
				if err := requireActiveCatalogReference(ctx, tx, x.table, id, x.message); err != nil {
					return nil, err
				}
			}
		}
		id, err := writeProduct(ctx, tx, id, body)
		if err != nil {
			return nil, err
		}
		return a.product(ctx, tx, id)
	})
}

func (a *Service) listProducts(ctx context.Context, params query.Values) (any, error) {
	page, size, order, err := params.Page("sortOrder", "asc", "name", "basePrice", "sortOrder", "createdAt")
	if err != nil {
		return nil, err
	}
	v, err := readProductsPage(ctx, a.pool, params, page, size, order)
	if err != nil {
		return nil, err
	}
	return a.attachURLs(ctx, v)
}

func (a *Service) menu(ctx context.Context, params query.Values) (any, error) {
	featured, err := params.Bool("featured")
	if err != nil {
		return nil, err
	}
	v, err := readProductMenu(ctx, a.pool, params.Get("categoryId"), params.Get("productionAreaId"), featured, strings.TrimSpace(params.Get("search")))
	if err != nil {
		return nil, err
	}
	return a.attachURLs(ctx, v)
}

func (a *Service) variantWrite(ctx context.Context, body shared.Object, routeID string, required string, create bool) (any, error) {
	var err error
	if len(body) == 0 {
		return nil, apperror.Bad("Debe enviar al menos un campo para actualizar")
	}
	if err = shared.ValidateFields(body, required); err != nil {
		return nil, err
	}
	id := routeID
	if create {
		body["productId"] = id
		id = ""
	}
	if body["active"] == false {
		body["available"] = false
	}
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		if body["available"] == true && id != "" {
			if err := requireActiveVariant(ctx, tx, id, "La variante no esta activa"); err != nil {
				return nil, err
			}
		}
		v, err := writeVariant(ctx, tx, id, body)
		if err != nil {
			return nil, err
		}
		return readVariant(ctx, tx, v)
	})
}

func (a *Service) replaceModifierGroups(ctx context.Context, b shared.Object, routeID string) (any, error) {
	groups, ok := b["groups"].([]any)
	if !ok || len(groups) > 100 {
		return nil, apperror.Bad("groups must be an array")
	}
	id := routeID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		var locked string
		if err := lockProduct(ctx, tx, id, &locked); err != nil {
			return nil, err
		}
		if _, err := deleteModifierAssignments(ctx, tx, id); err != nil {
			return nil, err
		}
		for _, input := range groups {
			g, ok := input.(map[string]any)
			if !ok {
				return nil, apperror.Bad("Grupo inválido")
			}
			if err := shared.ValidateFields(g, "modifierGroupId"); err != nil {
				return nil, err
			}
			var sortOrder int64
			if value, ok := g["sortOrder"].(json.Number); ok {
				sortOrder, _ = value.Int64() // Ya validado por ValidateFields.
			}
			if _, err := insertModifierAssignment(ctx, tx, id, shared.String(g["modifierGroupId"]), int32(sortOrder)); err != nil {
				return nil, err
			}
		}
		return a.product(ctx, tx, id)
	})
}

func (a *Service) comboGroupWrite(ctx context.Context, body shared.Object, routeID string, method string) (any, error) {
	var err error
	id, required := routeID, ""
	if method == "POST" {
		body["comboProductId"] = id
		id = ""
		required = "name"
	}
	if err = shared.ValidateFields(body, required); err != nil {
		return nil, err
	}
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		min, max := 1, 1
		if id != "" {
			if err := lockComboBounds(ctx, tx, id, &min, &max); err != nil {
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
			return nil, apperror.Bad("maxSelections debe ser mayor o igual que minSelections")
		}
		saved, err := writeComboGroup(ctx, tx, id, body)
		if err != nil {
			return nil, err
		}
		return readComboGroup(ctx, tx, saved)
	})
}

func (a *Service) comboItemWrite(ctx context.Context, body shared.Object, routeID string, method string) (any, error) {
	var err error
	id, required := routeID, ""
	if method == "POST" {
		body["comboGroupId"] = id
		id = ""
		required = "productId"
	}
	if err = shared.ValidateFields(body, required); err != nil {
		return nil, err
	}
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		if pID := shared.String(body["productId"]); pID != "" {
			var name, owner string
			group := shared.String(body["comboGroupId"])
			if group == "" {
				if err := readComboItemGroup(ctx, tx, id, &group); err != nil {
					return nil, err
				}
			}
			if err := readComboItemProduct(ctx, tx, pID, group, &name, &owner); err != nil {
				return nil, err
			}
			if pID == owner {
				return nil, apperror.Bad("Un combo no puede incluirse a sí mismo")
			}
			body["productNameSnapshot"] = name
		}
		saved, err := writeComboItem(ctx, tx, id, body)
		if err != nil {
			return nil, err
		}
		return readComboItem(ctx, tx, saved)
	})
}

func modifierRules(ctx context.Context, q postgres.Querier, id string, body shared.Object) error {
	mode, min := "MULTIPLE", 0
	var max *int
	required := false
	if id != "" {
		if err := lockModifierRules(ctx, q, id, &mode, &min, &max, &required); err != nil {
			return err
		}
	}
	if s := shared.String(body["selectionType"]); s != "" {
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
			return apperror.Bad("Un grupo requerido debe permitir al menos una seleccion")
		}
		min = 1
	}
	if mode == "SINGLE" {
		if max != nil && *max != 1 {
			return apperror.Bad("Un grupo de seleccion simple debe tener maxSelections igual a 1")
		}
		one := 1
		max = &one
	}
	if max != nil && min > *max {
		return apperror.Bad("maxSelections debe ser mayor o igual que minSelections")
	}
	body["minSelections"], body["required"] = min, required
	if max != nil {
		body["maxSelections"] = *max
	} else {
		body["maxSelections"] = nil
	}
	return nil
}

func (a *Service) unlinkModifierGroup(ctx context.Context, id, groupID string) (any, error) {
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		tag, err := deleteModifierAssignment(ctx, tx, id, groupID)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() != 1 {
			return nil, apperror.Missing("Asignacion de modificador no encontrada")
		}
		return a.product(ctx, tx, id)
	})
}

func (a *Service) removeComboItem(ctx context.Context, id string) (any, error) {
	tag, err := deleteComboItem(ctx, a.pool, id)
	if err == nil && tag.RowsAffected() == 0 {
		return nil, apperror.Missing("Item de combo no encontrado")
	}
	return shared.Object{"message": "Item de combo eliminado correctamente"}, err
}

func (a *Service) saveModifierOption(ctx context.Context, b shared.Object, id, required string, create bool) (any, error) {
	if len(b) == 0 {
		return nil, apperror.Bad("Debe enviar al menos un campo para actualizar")
	}
	if err := shared.ValidateFields(b, required); err != nil {
		return nil, err
	}
	if b["active"] == false {
		b["available"] = false
	}
	if create {
		b["modifierGroupId"] = id
		id = ""
	}
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		saved, err := writeModifierOption(ctx, tx, id, b)
		if err != nil {
			return nil, err
		}
		return readModifierOption(ctx, tx, saved)
	})
}

func (a *Service) changeImage(ctx context.Context, body shared.Object, id, file, path, table, parent, kind, method string) (any, error) {
	required := ""
	if method == "POST" {
		required = "fileId"
		file = shared.String(body["fileId"])
	}
	if err := shared.ValidateFields(body, required); err != nil {
		return nil, err
	}
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		var row string
		var primary bool
		var locked string
		if err := lockImageParent(ctx, tx, path, id, &locked); err != nil {
			return nil, err
		}
		if method != "POST" {
			if err := lockImageLink(ctx, tx, table, parent, id, file, &row, &primary); err != nil {
				return nil, err
			}
		}
		if method == "DELETE" {
			if _, err := deleteImageLink(ctx, tx, table, row); err != nil {
				return nil, err
			}
			if table == "product_images" {
				if primary {
					if _, err := promoteFirstProductImage(ctx, tx, id); err != nil {
						return nil, err
					}
				}
				return a.product(ctx, tx, id)
			}
			return a.catalogRecord(ctx, tx, catalogSpec{table: "categories", notFound: "Categoria no encontrada"}, id, categoryView)
		}
		if method == "POST" {
			if err := files.Require(ctx, tx, file, kind); err != nil {
				return nil, err
			}
			body[parent] = id
			if table == "product_images" && body["isPrimary"] == nil {
				var first bool
				if err := isFirstProductImage(ctx, tx, id, &first); err != nil {
					return nil, err
				}
				body["isPrimary"] = first
			}
		}
		if primary && body["isPrimary"] == false {
			return nil, apperror.Bad("Asigne otra imagen principal antes de quitar la actual")
		}
		if table == "product_images" && body["isPrimary"] == true {
			if _, err := clearPrimaryProductImage(ctx, tx, id); err != nil {
				return nil, err
			}
		}
		if _, err := writeImageLink(ctx, tx, table, row, body); err != nil {
			return nil, err
		}
		if table == "product_images" {
			return a.product(ctx, tx, id)
		}
		return a.catalogRecord(ctx, tx, catalogSpec{table: "categories", notFound: "Categoria no encontrada"}, id, categoryView)
	})
}
