package cash

import (
	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"

	"github.com/gofiber/fiber/v3"
)

func (a *Service) Register(r fiber.Router) {
	httpapi.Route(r, "GET", "/cash-registers", 200, a.handleCashRegisters, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "POST", "/cash-registers", 201, a.handleSaveCashRegister, a.auth.Require(auth.Managers))
	httpapi.Route(r, "PATCH", "/cash-registers/:id", 200, a.handleSaveCashRegister, a.auth.Require(auth.Managers))
	httpapi.Route(r, "POST", "/cash-sessions/open", 201, a.handleOpenCash, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "GET", "/cash-sessions/current", 200, a.handleCurrentCash, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "GET", "/cash-sessions/:id", 200, func(c fiber.Ctx) (any, error) { return getCash(c.Context(), a.pool, c.Params("id")) }, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "POST", "/cash-sessions/:id/movements", 201, a.handleCashMovement, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "POST", "/cash-sessions/:id/close", 201, a.handleCloseCash, a.auth.Require(auth.Cashiers))
}

func (a *Service) handleSaveCashRegister(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "name", "active")
	if err != nil {
		return nil, err
	}
	return a.saveCashRegister(c.Context(), b, c.Params("id"))
}

func (a *Service) handleCurrentCash(c fiber.Ctx) (any, error) {
	return a.currentCash(c.Context(), c.Query("cashRegisterId"))
}

func (a *Service) handleOpenCash(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "cashRegisterId", "openingAmount", "notes")
	if err != nil {
		return nil, err
	}
	return a.openCash(c.Context(), b, auth.Current(c).ID)
}

func (a *Service) handleCashMovement(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "type", "amount", "description")
	if err != nil {
		return nil, err
	}
	return a.cashMovement(c.Context(), b, c.Params("id"), auth.Current(c).ID)
}

func (a *Service) handleCloseCash(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "actualAmount", "notes")
	if err != nil {
		return nil, err
	}
	return a.closeCash(c.Context(), b, c.Params("id"), auth.Current(c).ID)
}

func (a *Service) handleCashRegisters(c fiber.Ctx) (any, error) {
	return a.listCashRegisters(c.Context(), httpapi.QueryValues(c))
}
