package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/modules/files"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5"
)

const BusinessID = "00000000-0000-4000-8000-000000000001"

func (a *Service) listCatalog(ctx context.Context, params query.Values, s catalogSpec) (any, error) {
	v, err := readCatalogList(ctx, a.pool, params, s)
	if err != nil {
		return nil, err
	}
	return a.attachURLs(ctx, v)
}

func (a *Service) catalogWrite(ctx context.Context, body shared.Object, routeID string, s catalogSpec, status bool, create bool, required string) (any, error) {
	var err error
	if len(body) == 0 {
		return nil, apperror.Bad("Debe enviar al menos un campo para actualizar")
	}
	if err = shared.ValidateFields(body, required); err != nil {
		return nil, err
	}
	id := routeID
	v, err := postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		if s.table == "modifier_groups" && !status {
			if err := modifierRules(ctx, tx, id, body); err != nil {
				return nil, err
			}
		}
		if s.table == "tables" {
			if area := shared.String(body["diningAreaId"]); area != "" {
				if err := requireActiveDiningArea(ctx, tx, area, "El area del local no esta activa"); err != nil {
					return nil, err
				}
			}
			if id != "" && (status || body["active"] == false) {
				var locked string
				if err := lockDiningTable(ctx, tx, id, &locked); err != nil {
					return nil, err
				}
				var isOpen bool
				if err := hasOpenOrderAtTable(ctx, tx, id, &isOpen); err != nil {
					return nil, err
				}
				if isOpen && body["status"] != "OCCUPIED" {
					return nil, apperror.Conflict("La mesa tiene un pedido abierto y no puede liberarse o deshabilitarse")
				}
				if !isOpen && body["status"] == "OCCUPIED" {
					return nil, apperror.Conflict("Una mesa solo puede marcarse ocupada mediante un pedido abierto")
				}
			}
		}
		if s.table == "dining_areas" && id != "" && body["active"] == false {
			var activeTables bool
			if err := hasActiveDiningTables(ctx, tx, id, &activeTables); err != nil {
				return nil, err
			}
			if activeTables {
				return nil, apperror.Conflict("El area tiene mesas activas")
			}
		}
		area := shared.String(body["productionAreaId"])
		if s.table == "categories" && status && body["active"] == true {
			var linked *string
			if err := lockCategoryProductionArea(ctx, tx, id, &linked); err != nil {
				return nil, err
			}
			if linked != nil {
				area = *linked
			}
		}
		if area != "" {
			if err := requireActiveProductionArea(ctx, tx, area, "El area de produccion no esta activa"); err != nil {
				return nil, err
			}
		}
		saved, err := writeCatalogRecord(ctx, tx, s.table, id, body)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperror.Missing(s.notFound)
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
			a.events.Emit("table.status.changed", shared.Object{"tableId": id, "status": body["status"], "orderId": nil}, auth.Operators)
		} else {
			a.events.Emit("table-map.changed", shared.Object{}, auth.Operators)
		}
	}
	return v, err
}

func (a *Service) attachURLs(ctx context.Context, data any) (any, error) {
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
				signed, err := a.storage.Sign(ctx, bucket, shared.String(x["_assetKey"]))
				if err != nil {
					return err
				}
				delete(x, "_assetBucket")
				delete(x, "_assetKey")
				x["url"] = signed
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

func (a *Service) readTableMap(ctx context.Context, params query.Values) (any, error) {
	active, err := params.Bool("includeInactive")
	if err != nil {
		return nil, err
	}
	return queryTableMap(ctx, a.pool, params.Get("diningAreaId"), active != nil && *active)
}

func (a *Service) business(ctx context.Context) (any, error) {
	return a.readBusiness(ctx, a.pool)
}

func (a *Service) readBusiness(ctx context.Context, q postgres.Querier) (any, error) {
	v, err := readBusinessProfile(ctx, q, BusinessID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.Missing("La configuracion del negocio no existe")
	}
	if err != nil {
		return nil, err
	}
	return a.attachURLs(ctx, v)
}

func (a *Service) saveBusiness(ctx context.Context, body shared.Object, actorID string) (any, error) {
	var err error
	if err = shared.ValidateFields(body, "name"); err != nil {
		return nil, err
	}
	if body["currencyCode"] == nil {
		body["currencyCode"] = "PEN"
	}
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		_, err := ensureBusinessProfile(ctx, tx, BusinessID, shared.String(body["name"]), shared.String(body["currencyCode"]))
		if err != nil {
			return nil, err
		}
		if _, err = writeBusinessProfile(ctx, tx, BusinessID, body); err != nil {
			return nil, err
		}
		if err = postgres.RecordAudit(ctx, tx, "UPDATE", "Business", BusinessID, actorID, "Actualización de configuración del negocio"); err != nil {
			return nil, err
		}
		return a.readBusiness(ctx, tx)
	})
}

func (a *Service) setBusinessLogo(ctx context.Context, file any, actorID string) (any, error) {
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		if file != nil {
			if err := files.Require(ctx, tx, shared.String(file), "LOGO"); err != nil {
				return nil, err
			}
		}
		if _, err := writeBusinessProfile(ctx, tx, BusinessID, shared.Object{"logoFileId": file}); err != nil {
			return nil, err
		}
		if err := postgres.RecordAudit(ctx, tx, "UPDATE", "Business", BusinessID, actorID, "Cambio de logo del negocio"); err != nil {
			return nil, err
		}
		return a.readBusiness(ctx, tx)
	})
}
