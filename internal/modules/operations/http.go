package operations

import (
	"strings"

	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"

	"github.com/gofiber/fiber/v3"
)

func (a *Service) Register(r fiber.Router) {
	httpapi.Route(r, "GET", "/orders", 200, a.handleOrders, a.auth.Require(auth.Operators))
	httpapi.Route(r, "GET", "/orders/:id", 200, func(c fiber.Ctx) (any, error) { return orderDetail(c.Context(), a.pool, c.Params("id")) }, a.auth.Require(auth.Operators))
	httpapi.Route(r, "GET", "/orders/:id/summary", 200, a.handleOrderSummary, a.auth.Require(auth.Operators))
	httpapi.Route(r, "GET", "/orders/:id/command-print-jobs", 200, a.handleCommandJobs, a.auth.Require(auth.Operators))
	for _, s := range []struct {
		method, path, action, roles string
		status                      int
	}{
		{"POST", "/orders", "create", auth.Waiters, 201}, {"PATCH", "/orders/:id", "update", auth.Waiters, 200},
		{"POST", "/orders/:id/tables", "tables", auth.Operators, 201}, {"POST", "/orders/:id/send", "send", auth.Waiters, 201},
		{"POST", "/orders/:id/cancel", "cancel", auth.Operators, 201}, {"POST", "/orders/:id/items", "addItem", auth.Waiters, 201},
		{"PATCH", "/orders/:id/items/:itemId", "updateItem", auth.Waiters, 200},
		{"DELETE", "/orders/:id/items/:itemId", "removeItem", auth.Waiters, 200},
		{"POST", "/orders/:id/items/:itemId/cancel", "cancelItem", auth.Cashiers, 201},
	} {
		httpapi.Route(r, s.method, s.path, s.status, func(c fiber.Ctx) (any, error) { return a.handleChangeOrder(c, s.action) }, a.auth.Require(s.roles))
	}
	a.paymentRoutes(r)
	a.printRoutes(r)
}

func (a *Service) handleOrderSummary(c fiber.Ctx) (any, error) {
	return a.orderSummary(c.Context(), c.Params("id"))
}

func (a *Service) handleCommandJobs(c fiber.Ctx) (any, error) {
	return a.commandJobs(c.Context(), c.Params("id"), auth.Current(c))
}

func (a *Service) handleChangeOrder(c fiber.Ctx, action string) (any, error) {
	keys := map[string]string{
		"create": "type tableIds customerName customerPhone notes", "update": "type customerName customerPhone notes", "tables": "tableIds",
		"send": "notes", "cancel": "reason", "addItem": "productId productVariantId modifierOptionIds comboSelections quantity notes",
		"updateItem": "productVariantId modifierOptionIds comboSelections quantity notes", "cancelItem": "reason quantity",
	}
	required := map[string]string{"tables": "tableIds", "cancel": "reason", "cancelItem": "reason", "addItem": "productId quantity"}
	body, err := httpapi.Body(c, strings.Fields(keys[action])...)
	if err != nil {
		return nil, err
	}
	return a.changeOrder(c.Context(), body, c.Params("id"), c.Params("itemId"), auth.Current(c), action, required[action])
}

func (a *Service) handleOrders(c fiber.Ctx) (any, error) {
	return a.listOrders(c.Context(), httpapi.QueryValues(c))
}
