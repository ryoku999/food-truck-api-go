package catalog

import (
	"context"
	"strings"

	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func readProduct(ctx context.Context, q postgres.Querier, id string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadProduct(ctx, id))
}

func lockProductAvailability(ctx context.Context, q postgres.Querier, productID string, categoryID *string, areaID **string, active *bool) error {
	row, err := db.New(q).LockProductAvailability(ctx, productID)
	if err != nil {
		return err
	}
	*categoryID = row.CategoryId
	*areaID = postgres.UUIDString(row.ProductionAreaId)
	*active = row.Active
	return nil
}

func requireActiveCategory(ctx context.Context, q postgres.Querier, category string, arg2 string) error {
	return postgres.AssertActive(ctx, q, "categories", category, arg2)
}

func requireActiveCatalogReference(ctx context.Context, q postgres.Querier, table string, id string, message string) error {
	return postgres.AssertActive(ctx, q, table, id, message)
}

func writeProduct(ctx context.Context, q postgres.Querier, id string, body shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "products", id, body, true)
}

func readProductMenu(ctx context.Context, q postgres.Querier, categoryID string, areaID string, featured *bool, search string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadProductMenu(ctx, db.ReadProductMenuParams{ArgFeatured: postgres.OptionalBool(featured), ArgAreaID: areaID, ArgSearch: search, ArgCategoryID: categoryID}))
}

func requireActiveVariant(ctx context.Context, q postgres.Querier, id string, arg2 string) error {
	return postgres.AssertActive(ctx, q, "product_variants", id, arg2)
}

func writeVariant(ctx context.Context, q postgres.Querier, id string, body shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "product_variants", id, body, true)
}

func readVariant(ctx context.Context, q postgres.Querier, v string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadVariant(ctx, v))
}

func lockProduct(ctx context.Context, q postgres.Querier, id string, locked *string) error {
	row, err := db.New(q).LockProduct(ctx, id)
	if err != nil {
		return err
	}
	*locked = row
	return nil
}

func deleteModifierAssignments(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).DeleteModifierAssignments(ctx, id)
}

func insertModifierAssignment(ctx context.Context, q postgres.Querier, productID string, groupID any, sortOrder any) (pgconn.CommandTag, error) {
	return q.Exec(ctx, `INSERT INTO product_modifier_groups ("productId","modifierGroupId","sortOrder") VALUES ($1,$2,$3)`, productID, groupID, sortOrder)
}

func lockComboBounds(ctx context.Context, q postgres.Querier, id string, min *int, max *int) error {
	row, err := db.New(q).LockComboBounds(ctx, id)
	if err != nil {
		return err
	}
	*min = int(row.MinSelections)
	*max = int(row.MaxSelections)
	return nil
}

func writeComboGroup(ctx context.Context, q postgres.Querier, id string, body shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "combo_groups", id, body, false)
}

func readComboGroup(ctx context.Context, q postgres.Querier, saved string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadComboGroup(ctx, saved))
}

func readComboItemGroup(ctx context.Context, q postgres.Querier, id string, group *string) error {
	row, err := db.New(q).ReadComboItemGroup(ctx, id)
	if err != nil {
		return err
	}
	*group = row
	return nil
}

func readComboItemProduct(ctx context.Context, q postgres.Querier, productID string, groupID string, name *string, ownerID *string) error {
	row, err := db.New(q).ReadComboItemProduct(ctx, db.ReadComboItemProductParams{ArgProductID: productID, ArgGroupID: groupID})
	if err != nil {
		return err
	}
	*name = row.Name
	*ownerID = row.GComboProductId
	return nil
}

func writeComboItem(ctx context.Context, q postgres.Querier, id string, body shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "combo_group_items", id, body, false)
}

func readComboItem(ctx context.Context, q postgres.Querier, saved string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadComboItem(ctx, saved))
}

func lockModifierRules(ctx context.Context, q postgres.Querier, id string, mode *string, min *int, max **int, required *bool) error {
	row, err := db.New(q).LockModifierRules(ctx, id)
	if err != nil {
		return err
	}
	*mode = string(row.SelectionType)
	*min = int(row.MinSelections)
	*max = nil
	if row.MaxSelections.Valid {
		value := int(row.MaxSelections.Int32)
		*max = &value
	}
	*required = row.Required
	return nil
}

func deleteModifierAssignment(ctx context.Context, q postgres.Querier, id string, groupID string) (pgconn.CommandTag, error) {
	return db.New(q).DeleteModifierAssignment(ctx, db.DeleteModifierAssignmentParams{ArgID: id, ArgGroupID: groupID})
}

func deleteComboItem(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).DeleteComboItem(ctx, id)
}

func writeModifierOption(ctx context.Context, q postgres.Querier, id string, b shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "modifier_options", id, b, true)
}

func readModifierOption(ctx context.Context, q postgres.Querier, saved string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadModifierOption(ctx, saved))
}

func lockImageParent(ctx context.Context, q postgres.Querier, table string, id string, locked *string) error {
	return q.QueryRow(ctx, `SELECT id::text FROM `+pgx.Identifier{table}.Sanitize()+` WHERE id=$1 FOR UPDATE`, id).Scan(locked)
}

func lockImageLink(ctx context.Context, q postgres.Querier, table string, parentColumn string, id string, file string, row *string, primary *bool) error {
	primaryColumn := `false`
	if table == "product_images" {
		primaryColumn = `"isPrimary"`
	}
	return q.QueryRow(ctx, `SELECT id::text,`+primaryColumn+` FROM `+pgx.Identifier{table}.Sanitize()+` WHERE `+pgx.Identifier{parentColumn}.Sanitize()+`=$1 AND "fileId"=$2 FOR UPDATE`, id, file).Scan(row, primary)
}

func deleteImageLink(ctx context.Context, q postgres.Querier, table string, row string) (pgconn.CommandTag, error) {
	return q.Exec(ctx, `DELETE FROM `+pgx.Identifier{table}.Sanitize()+` WHERE id=$1`, row)
}

func promoteFirstProductImage(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).PromoteFirstProductImage(ctx, id)
}

func isFirstProductImage(ctx context.Context, q postgres.Querier, id string, first *bool) error {
	row, err := db.New(q).IsFirstProductImage(ctx, id)
	if err != nil {
		return err
	}
	*first = row
	return nil
}

func clearPrimaryProductImage(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).ClearPrimaryProductImage(ctx, id)
}

func writeImageLink(ctx context.Context, q postgres.Querier, table string, row string, body shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, table, row, body, false)
}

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

func readProductsPage(ctx context.Context, q postgres.Querier, params query.Values, page, size int, order string) (any, error) {
	var f postgres.Filters
	for _, k := range []string{"categoryId", "productionAreaId"} {
		if v := params.Get(k); v != "" {
			f.Add(v, `p.`+pgx.Identifier{k}.Sanitize()+`=$%d`)
		}
	}
	for _, k := range []string{"active", "available", "featured"} {
		b, err := params.Bool(k)
		if err != nil {
			return nil, err
		}
		if b != nil {
			f.Add(*b, `p.`+pgx.Identifier{k}.Sanitize()+`=$%d`)
		}
	}
	if v := strings.TrimSpace(params.Get("search")); v != "" {
		f.Add(v, `(strpos(lower(p.name),lower($%[1]d))>0 OR strpos(lower(p.description),lower($%[1]d))>0)`)
	}
	return postgres.Paginated(ctx, q, f, page, size, `SELECT p.id,p.name,p."basePrice",p."sortOrder",p."createdAt",`+productView+` AS payload FROM products p CROSS JOIN (SELECT false AS menu_only) m`, order)
}
