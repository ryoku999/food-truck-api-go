package audit

import (
	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"

	"github.com/gofiber/fiber/v3"
)

func (a *Service) Register(r fiber.Router) {
	httpapi.Route(r, "GET", "/audit-logs", 200, a.handleAuditList, a.auth.Require(auth.Managers))
	httpapi.Route(r, "GET", "/audit-logs/:id", 200, func(c fiber.Ctx) (any, error) {
		return a.findAudit(c.Context(), c.Params("id"))
	}, a.auth.Require(auth.Managers))
}

func (a *Service) handleAuditList(c fiber.Ctx) (any, error) {
	return a.listAudit(c.Context(), httpapi.QueryValues(c))
}
