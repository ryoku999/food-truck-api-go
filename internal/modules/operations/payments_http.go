package operations

import (
	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"

	"github.com/gofiber/fiber/v3"
)

func (a *Service) paymentRoutes(r fiber.Router) {
	httpapi.Route(r, "GET", "/orders/:id/payments", 200, a.handlePayments, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "POST", "/orders/:id/payments", 201, a.handleCreatePayment, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "POST", "/payments/:id/cancel", 201, a.handleCancelPayment, a.auth.Require(auth.Managers))
	httpapi.Route(r, "GET", "/orders/:id/bill-parts", 200, func(c fiber.Ctx) (any, error) { return billParts(c.Context(), a.pool, c.Params("id")) }, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "POST", "/orders/:id/bill-parts", 201, a.handleSaveBillPart, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "DELETE", "/orders/:id/bill-parts/:partId", 200, a.handleDeleteBillPart, a.auth.Require(auth.Cashiers))

}

func (a *Service) handlePayments(c fiber.Ctx) (any, error) {
	return a.payments(c.Context(), c.Params("id"))
}

func (a *Service) handleCreatePayment(c fiber.Ctx) (any, error) {
	body, err := httpapi.Body(c, "paymentMethodId", "amount", "receivedAmount", "reference", "notes", "cashSessionId", "billPartId", "productSelection")
	if err != nil {
		return nil, err
	}
	return a.createPayment(c.Context(), body, c.Params("id"), auth.Current(c).ID)
}

func (a *Service) handleCancelPayment(c fiber.Ctx) (any, error) {
	body, err := httpapi.Body(c, "reason")
	if err != nil {
		return nil, err
	}
	return a.cancelPayment(c.Context(), body, c.Params("id"), auth.Current(c).ID)
}

func (a *Service) handleSaveBillPart(c fiber.Ctx) (any, error) {
	body, err := httpapi.Body(c, "name", "items")
	if err != nil {
		return nil, err
	}
	return a.saveBillPart(c.Context(), body, c.Params("id"), auth.Current(c).ID)
}

func (a *Service) handleDeleteBillPart(c fiber.Ctx) (any, error) {
	return a.deleteBillPart(c.Context(), c.Params("id"), c.Params("partId"), auth.Current(c).ID)
}
