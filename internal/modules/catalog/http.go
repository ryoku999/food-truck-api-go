package catalog

import (
	"strings"

	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"
	"food-truck-api-go/internal/shared"

	"github.com/gofiber/fiber/v3"
)

func (a *Service) Register(r fiber.Router) {
	httpapi.Route(r, "GET", "/tables/map", 200, a.handleTableMap, a.auth.Require())
	for _, s := range catalogSpecs {
		readAuth := a.auth.Require()
		if s.table == "modifier_groups" {
			readAuth = a.auth.Require(auth.Managers)
		}
		httpapi.Route(r, "GET", s.route, 200, func(c fiber.Ctx) (any, error) { return a.handleCatalogList(c, s) }, readAuth)
		httpapi.Route(r, "GET", s.route+"/:id", 200, func(c fiber.Ctx) (any, error) {
			return a.catalogRecord(c.Context(), a.pool, s, c.Params("id"), s.detail)
		}, readAuth)
		httpapi.Route(r, "POST", s.route, 201, func(c fiber.Ctx) (any, error) { return a.handleCatalogWrite(c, s, false, true) }, a.auth.Require(auth.Managers))
		httpapi.Route(r, "PATCH", s.route+"/:id", 200, func(c fiber.Ctx) (any, error) { return a.handleCatalogWrite(c, s, false, false) }, a.auth.Require(auth.Managers))
		roles := auth.Managers
		if s.table == "tables" {
			roles = auth.Cashiers
		}
		httpapi.Route(r, "PATCH", s.route+"/:id/status", 200, func(c fiber.Ctx) (any, error) { return a.handleCatalogWrite(c, s, true, false) }, a.auth.Require(roles))
	}
	httpapi.Route(r, "GET", "/business", 200, a.handleBusiness, a.auth.Require())
	httpapi.Route(r, "PUT", "/business", 200, a.handleSaveBusiness, a.auth.Require(auth.Managers))
	httpapi.Route(r, "PUT", "/business/logo", 200, a.handleBusinessLogo, a.auth.Require(auth.Managers))
	httpapi.Route(r, "DELETE", "/business/logo", 200, a.handleBusinessLogo, a.auth.Require(auth.Managers))
	a.imagesRoutes(r, "categories", "category_images", "categoryId", "CATEGORY_IMAGE")
	a.imagesRoutes(r, "products", "product_images", "productId", "PRODUCT_IMAGE")
	a.productRoutes(r)
	a.optionRoutes(r)
}

func (a *Service) handleCatalogWrite(c fiber.Ctx, s catalogSpec, status, create bool) (any, error) {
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
	body, err := httpapi.Body(c, strings.Fields(fields)...)
	if err != nil {
		return nil, err
	}
	return a.catalogWrite(c.Context(), body, c.Params("id"), s, status, create, required)
}

func (a *Service) handleBusiness(c fiber.Ctx) (any, error) {
	return a.business(c.Context())
}

func (a *Service) handleSaveBusiness(c fiber.Ctx) (any, error) {
	body, err := httpapi.Body(c, "name", "tradeName", "description", "documentNumber", "phone", "email", "address", "currencyCode")
	if err != nil {
		return nil, err
	}
	return a.saveBusiness(c.Context(), body, auth.Current(c).ID)
}

func (a *Service) productRoutes(r fiber.Router) {
	httpapi.Route(r, "GET", "/products/menu", 200, a.handleProductMenu, a.auth.Require())
	httpapi.Route(r, "GET", "/products", 200, a.handleProductList, a.auth.Require(auth.Managers))
	httpapi.Route(r, "GET", "/products/:id", 200, func(c fiber.Ctx) (any, error) { return a.product(c.Context(), a.pool, c.Params("id")) }, a.auth.Require())
	for _, spec := range []struct {
		method, path, fields, required string
		status                         int
	}{
		{"POST", "/products", "categoryId productionAreaId name description basePrice active available featured sortOrder", "categoryId name basePrice", 201},
		{"PATCH", "/products/:id", "categoryId productionAreaId name description basePrice featured sortOrder", "", 200},
		{"PATCH", "/products/:id/status", "active", "active", 200},
		{"PATCH", "/products/:id/availability", "available", "available", 200},
	} {
		httpapi.Route(r, spec.method, spec.path, spec.status, func(c fiber.Ctx) (any, error) { return a.handleProductWrite(c, spec.fields, spec.required) }, a.auth.Require(auth.Managers))
	}
	httpapi.Route(r, "POST", "/products/:id/variants", 201, func(c fiber.Ctx) (any, error) {
		return a.handleVariantWrite(c, "name price active available sortOrder", "name price", true)
	}, a.auth.Require(auth.Managers))
	httpapi.Route(r, "PATCH", "/product-variants/:id", 200, func(c fiber.Ctx) (any, error) {
		return a.handleVariantWrite(c, "name price active sortOrder", "", false)
	}, a.auth.Require(auth.Managers))
	httpapi.Route(r, "PATCH", "/product-variants/:id/availability", 200, func(c fiber.Ctx) (any, error) {
		return a.handleVariantWrite(c, "available", "available", false)
	}, a.auth.Require(auth.Managers))
	httpapi.Route(r, "PUT", "/products/:id/modifier-groups", 200, a.handleReplaceModifierGroups, a.auth.Require(auth.Managers))
	httpapi.Route(r, "DELETE", "/products/:id/modifier-groups/:groupId", 200, func(c fiber.Ctx) (any, error) {
		return a.unlinkModifierGroup(c.Context(), c.Params("id"), c.Params("groupId"))
	}, a.auth.Require(auth.Managers))
	httpapi.Route(r, "POST", "/products/:id/combo-groups", 201, a.handleComboGroupWrite, a.auth.Require(auth.Managers))
	httpapi.Route(r, "PATCH", "/combo-groups/:id", 200, a.handleComboGroupWrite, a.auth.Require(auth.Managers))
	httpapi.Route(r, "POST", "/combo-groups/:id/items", 201, a.handleComboItemWrite, a.auth.Require(auth.Managers))
	httpapi.Route(r, "PATCH", "/combo-group-items/:id", 200, a.handleComboItemWrite, a.auth.Require(auth.Managers))
	httpapi.Route(r, "DELETE", "/combo-group-items/:id", 200, func(c fiber.Ctx) (any, error) {
		return a.removeComboItem(c.Context(), c.Params("id"))
	}, a.auth.Require(auth.Managers))
}

func (a *Service) handleProductWrite(c fiber.Ctx, fields, required string) (any, error) {
	body, err := httpapi.Body(c, strings.Fields(fields)...)
	if err != nil {
		return nil, err
	}
	return a.productWrite(c.Context(), body, c.Params("id"), required)
}

func (a *Service) handleVariantWrite(c fiber.Ctx, fields, required string, create bool) (any, error) {
	body, err := httpapi.Body(c, strings.Fields(fields)...)
	if err != nil {
		return nil, err
	}
	return a.variantWrite(c.Context(), body, c.Params("id"), required, create)
}

func (a *Service) handleReplaceModifierGroups(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "groups")
	if err != nil {
		return nil, err
	}
	return a.replaceModifierGroups(c.Context(), b, c.Params("id"))
}

func (a *Service) handleComboGroupWrite(c fiber.Ctx) (any, error) {
	body, err := httpapi.Body(c, "name", "minSelections", "maxSelections", "sortOrder")
	if err != nil {
		return nil, err
	}
	return a.comboGroupWrite(c.Context(), body, c.Params("id"), c.Method())
}

func (a *Service) handleComboItemWrite(c fiber.Ctx) (any, error) {
	body, err := httpapi.Body(c, "productId", "additionalPrice", "active", "sortOrder")
	if err != nil {
		return nil, err
	}
	return a.comboItemWrite(c.Context(), body, c.Params("id"), c.Method())
}

func (a *Service) optionRoutes(r fiber.Router) {
	for _, x := range []struct {
		method, path, fields, required string
		status                         int
	}{
		{"POST", "/modifier-groups/:id/options", "name priceDelta active available sortOrder", "name", 201},
		{"PATCH", "/modifier-options/:id", "name priceDelta sortOrder", "", 200},
		{"PATCH", "/modifier-options/:id/status", "active available", "", 200},
	} {
		httpapi.Route(r, x.method, x.path, x.status, func(c fiber.Ctx) (any, error) {
			b, err := httpapi.Body(c, strings.Fields(x.fields)...)
			if err != nil {
				return nil, err
			}
			return a.saveModifierOption(c.Context(), b, c.Params("id"), x.required, x.method == "POST")
		}, a.auth.Require(auth.Managers))
	}
}

func (a *Service) handleCatalogList(c fiber.Ctx, s catalogSpec) (any, error) {
	return a.listCatalog(c.Context(), httpapi.QueryValues(c), s)
}

func (a *Service) handleTableMap(c fiber.Ctx) (any, error) {
	return a.readTableMap(c.Context(), httpapi.QueryValues(c))
}

func (a *Service) handleProductList(c fiber.Ctx) (any, error) {
	return a.listProducts(c.Context(), httpapi.QueryValues(c))
}

func (a *Service) handleProductMenu(c fiber.Ctx) (any, error) {
	return a.menu(c.Context(), httpapi.QueryValues(c))
}

func (a *Service) handleBusinessLogo(c fiber.Ctx) (any, error) {
	var file any
	if c.Method() == "PUT" {
		b, err := httpapi.Body(c, "fileId")
		if err != nil {
			return nil, err
		}
		if err = shared.ValidateFields(b, "fileId"); err != nil {
			return nil, err
		}
		file = b["fileId"]
	}
	return a.setBusinessLogo(c.Context(), file, auth.Current(c).ID)
}

func (a *Service) imagesRoutes(r fiber.Router, path, table, parent, kind string) {
	for _, spec := range []struct {
		method, route string
		code          int
	}{
		{"POST", "/" + path + "/:id/images", 201}, {"PATCH", "/" + path + "/:id/images/:fileId", 200}, {"DELETE", "/" + path + "/:id/images/:fileId", 200},
	} {
		httpapi.Route(r, spec.method, spec.route, spec.code, func(c fiber.Ctx) (any, error) {
			keys := []string{"sortOrder"}
			if table == "product_images" {
				keys = append(keys, "isPrimary")
			}
			if spec.method == "POST" {
				keys = append(keys, "fileId")
			}
			body, err := httpapi.Body(c, keys...)
			if err != nil {
				return nil, err
			}
			return a.changeImage(c.Context(), body, c.Params("id"), c.Params("fileId"), path, table, parent, kind, spec.method)
		}, a.auth.Require(auth.Managers))
	}
}
