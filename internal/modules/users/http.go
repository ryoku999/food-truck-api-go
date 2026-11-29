package users

import (
	"strings"

	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"

	"github.com/gofiber/fiber/v3"
)

func (a *Service) Register(r fiber.Router) {
	httpapi.Route(r, "GET", "/users", 200, a.handleUsers, a.auth.Require(auth.Managers))
	httpapi.Route(r, "GET", "/users/:id", 200, func(c fiber.Ctx) (any, error) {
		return a.findUser(c.Context(), c.Params("id"))
	}, a.auth.Require(auth.Managers))
	for _, x := range []struct {
		method, path, fields, required string
		status                         int
	}{
		{"POST", "/users", "username dni firstName lastName userRole status password", "username dni userRole password", 201},
		{"PATCH", "/users/:id", "username dni firstName lastName userRole", "", 200},
		{"PATCH", "/users/:id/status", "status", "status", 200},
		{"PATCH", "/users/:id/password", "password", "password", 200},
	} {
		httpapi.Route(r, x.method, x.path, x.status, func(c fiber.Ctx) (any, error) { return a.handleSaveUser(c, x.fields, x.required) }, a.auth.Require("ADMIN"))
	}
}

func (a *Service) handleSaveUser(c fiber.Ctx, fields, required string) (any, error) {
	body, err := httpapi.Body(c, strings.Fields(fields)...)
	if err != nil {
		return nil, err
	}
	return a.saveUser(c.Context(), body, c.Params("id"), auth.Current(c).ID, fields, required)
}

func (a *Service) handleUsers(c fiber.Ctx) (any, error) {
	return a.listUsers(c.Context(), httpapi.QueryValues(c))
}
