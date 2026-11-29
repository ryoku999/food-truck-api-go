package reports

import (
	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"

	"github.com/gofiber/fiber/v3"
)

func (a *Service) Register(r fiber.Router) {
	for _, path := range []string{"dashboard", "sales", "products", "waiters", "payment-methods", "cash-sessions"} {
		httpapi.Route(r, "GET", "/reports/"+path, 200, func(c fiber.Ctx) (any, error) { return a.handleReport(c, path) }, a.auth.Require(auth.Managers))
	}
}

func (a *Service) handleReport(c fiber.Ctx, kind string) (any, error) {
	return a.readReport(c.Context(), httpapi.QueryValues(c), kind)
}
