package catalog

import (
	"context"
	"errors"
	"strings"
	"uuid"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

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

func (a *Service) catalogRecord(ctx context.Context, q postgres.Querier, s catalogSpec, id, projection string) (any, error) {
	data, err := postgres.ReadJSON(ctx, q, `SELECT `+projection+` FROM `+pgx.Identifier{s.table}.Sanitize()+` t WHERE t.id=$1`, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.Missing(s.notFound)
	}
	if err != nil {
		return nil, err
	}
	return a.attachURLs(ctx, data)
}

var catalogSpecs = []catalogSpec{
	{"/production-areas", "production_areas", "name code active", "name code", "active", "active code search", `t.active DESC,t.name,t.id`, productionView, productionView, "Area de produccion no encontrada"},
	{"/dining-areas", "dining_areas", "name description sortOrder active", "name", "active", "active search", `t."sortOrder",t.name,t.id`, diningView, diningView + `||jsonb_build_object('tables',coalesce((SELECT jsonb_agg(to_jsonb(dt)-'diningAreaId'-'createdAt'-'updatedAt' ORDER BY dt."sortOrder",dt.number) FROM "tables" dt WHERE dt."diningAreaId"=t.id),'[]'::jsonb))`, "Area del local no encontrada"},
	{"/tables", "tables", "diningAreaId number name capacity sortOrder active", "diningAreaId number", "status", "diningAreaId status active search", `(SELECT da."sortOrder" FROM dining_areas da WHERE da.id=t."diningAreaId"),t."sortOrder",t.number,t.id`, tableSummary, tableDetail, "Mesa no encontrada"},
	{"/categories", "categories", "name description productionAreaId active sortOrder", "name", "active", "active productionAreaId search", `t."sortOrder",t.name,t.id`, categoryView, categoryView, "Categoria no encontrada"},
	{"/payment-methods", "payment_methods", "code name active sortOrder", "code name", "active", "active code search", `t.active DESC,t."sortOrder",t.name,t.id`, paymentMethodView, paymentMethodView, "Metodo de pago no encontrado"},
	{"/modifier-groups", "modifier_groups", "name description selectionType minSelections maxSelections required active sortOrder", "name", "active", "active selectionType search", `t."sortOrder",t.name,t.id`, modifierView, modifierView, "Grupo de modificadores no encontrado"},
}

func requireActiveDiningArea(ctx context.Context, q postgres.Querier, area string, arg2 string) error {
	return postgres.AssertActive(ctx, q, "dining_areas", area, arg2)
}

func lockDiningTable(ctx context.Context, q postgres.Querier, id string, locked *string) error {
	row, err := db.New(q).LockDiningTable(ctx, id)
	if err != nil {
		return err
	}
	*locked = row
	return nil
}

func hasOpenOrderAtTable(ctx context.Context, q postgres.Querier, id string, isOpen *bool) error {
	row, err := db.New(q).HasOpenOrderAtTable(ctx, id)
	if err != nil {
		return err
	}
	*isOpen = row
	return nil
}

func hasActiveDiningTables(ctx context.Context, q postgres.Querier, id string, activeTables *bool) error {
	row, err := db.New(q).HasActiveDiningTables(ctx, id)
	if err != nil {
		return err
	}
	*activeTables = row
	return nil
}

func lockCategoryProductionArea(ctx context.Context, q postgres.Querier, id string, linked **string) error {
	row, err := db.New(q).LockCategoryProductionArea(ctx, id)
	if err != nil {
		return err
	}
	*linked = postgres.UUIDString(row)
	return nil
}

func requireActiveProductionArea(ctx context.Context, q postgres.Querier, area string, arg2 string) error {
	return postgres.AssertActive(ctx, q, "production_areas", area, arg2)
}

func writeCatalogRecord(ctx context.Context, q postgres.Querier, table string, id string, body shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, table, id, body, true)
}

func queryTableMap(ctx context.Context, q postgres.Querier, areaID string, activeOnly bool) (any, error) {
	return postgres.JSONResult(db.New(q).QueryTableMap(ctx, db.QueryTableMapParams{ArgActiveOnly: activeOnly, ArgAreaID: areaID}))
}

func readBusinessProfile(ctx context.Context, q postgres.Querier, businessID string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadBusinessProfile(ctx, businessID))
}

func ensureBusinessProfile(ctx context.Context, q postgres.Querier, businessID string, name any, currencyCode any) (pgconn.CommandTag, error) {
	return q.Exec(ctx, `INSERT INTO businesses (id,name,"currencyCode") VALUES ($1,$2,$3) ON CONFLICT (id) DO NOTHING`, businessID, name, currencyCode)
}

func writeBusinessProfile(ctx context.Context, q postgres.Querier, businessID string, body shared.Object) (string, error) {
	return postgres.WriteRecord(ctx, q, "businesses", businessID, body, true)
}

func readCatalogList(ctx context.Context, q postgres.Querier, params query.Values, s catalogSpec) (any, error) {
	var f postgres.Filters
	known := strings.Fields(s.filters)
	for k := range params {
		if !shared.Contains(known, k) {
			return nil, apperror.Bad("property " + k + " should not exist")
		}
	}
	for _, name := range known {
		raw := strings.TrimSpace(params.Get(name))
		if raw == "" {
			continue
		}
		switch name {
		case "search":
			field := `strpos(lower(t.name),lower($%d))>0`
			if s.table == "tables" {
				field = `(strpos(lower(t.name),lower($%[1]d))>0 OR t.number::text=$%[1]d)`
			}
			f.Add(raw, field)
		case "active":
			val, err := params.Bool(name)
			if err != nil {
				return nil, err
			}
			f.Add(*val, `t.active=$%d`)
		case "productionAreaId", "diningAreaId":
			if _, err := uuid.Parse(raw); err != nil {
				return nil, apperror.Bad(name + " must be a UUID")
			}
			f.Add(raw, `t.`+pgx.Identifier{name}.Sanitize()+`=$%d`)
		default:
			f.Add(raw, `t.`+pgx.Identifier{name}.Sanitize()+`=$%d`)
		}
	}
	sql := `SELECT coalesce(jsonb_agg(` + s.view + ` ORDER BY ` + s.order + `),'[]'::jsonb) FROM ` + pgx.Identifier{s.table}.Sanitize() + ` t` + f.Where()
	return postgres.ReadJSON(ctx, q, sql, f.Values...)
}
