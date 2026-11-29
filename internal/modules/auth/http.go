package auth

import (
	"context"
	"strings"
	"time"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/config"
	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/shared"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
)

const actorKey = "actor"

func Current(c fiber.Ctx) *User { return c.Locals(actorKey).(*User) }

func (a *Service) Require(roles ...string) fiber.Handler {
	allowed := strings.Fields(strings.Join(roles, " "))
	return func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 5*time.Second)
		defer cancel()
		u, err := a.AccessUser(ctx, c.Cookies(config.AccessCookie()))
		if err != nil {
			return err
		}
		if len(allowed) > 0 && !shared.Contains(allowed, u.Role) {
			return &apperror.Error{Status: 403, Message: "No tienes permisos para esta accion"}
		}
		c.Locals(actorKey, u)
		return c.Next()
	}
}

func cookies(c fiber.Ctx, access, refresh string) {
	expiry := time.Now()
	for _, token := range []struct {
		name, value string
		age         time.Duration
	}{
		{config.AccessCookie(), access, config.Duration(config.Get("JWT_EXPIRES_IN", "15m"))},
		{config.Get("AUTH_REFRESH_COOKIE_NAME", "food-truck-refresh"), refresh, config.Duration(config.Get("JWT_REFRESH_EXPIRES_IN", "7d"))},
	} {
		maxAge := int(token.age / time.Second)
		expires := expiry.Add(token.age)
		if token.value == "" {
			expires = time.Unix(1, 0).UTC()
			maxAge = -1
		}
		c.Cookie(&fiber.Cookie{Name: token.name, Value: token.value, Path: "/", HTTPOnly: true, Secure: config.Get("AUTH_COOKIE_SECURE", "false") == "true", SameSite: config.Get("AUTH_COOKIE_SAME_SITE", "lax"), MaxAge: maxAge, Expires: expires})
	}
}

func (a *Service) Register(r fiber.Router) {
	loginLimit := limiter.New(limiter.Config{Max: 10, Expiration: time.Minute, LimitReached: httpapi.RateLimit})
	httpapi.Route(r, "POST", "/auth/login", 200, a.login, loginLimit)
	httpapi.Route(r, "POST", "/auth/logout", 200, a.logout)
	httpapi.Route(r, "POST", "/auth/refresh", 200, a.refresh)
	httpapi.Route(r, "GET", "/auth/me", 200, func(c fiber.Ctx) (any, error) { return Current(c), nil }, a.Require())
}

func (a *Service) login(c fiber.Ctx) (any, error) {
	body, err := httpapi.Body(c, "username", "password")
	if err != nil {
		return nil, err
	}
	user, tokens, err := a.startSession(c.Context(), body)
	if err != nil {
		return nil, err
	}
	cookies(c, tokens.access, tokens.refresh)
	return user, nil
}

func (a *Service) logout(c fiber.Ctx) (any, error) {
	if err := a.endSession(c.Context(), c.Cookies(config.Get("AUTH_REFRESH_COOKIE_NAME", "food-truck-refresh"))); err != nil {
		return nil, err
	}
	cookies(c, "", "")
	return shared.Object{"message": "Sesion cerrada correctamente"}, nil
}

func (a *Service) refresh(c fiber.Ctx) (any, error) {
	raw := c.Cookies(config.Get("AUTH_REFRESH_COOKIE_NAME", "food-truck-refresh"))
	if raw == "" {
		return nil, apperror.Unauthorized("No se encontro el refresh token")
	}
	tokens, err := a.renewSession(c.Context(), raw)
	if err != nil {
		cookies(c, "", "")
		return nil, err
	}
	cookies(c, tokens.access, tokens.refresh)
	return shared.Object{"message": "Token refrescado"}, nil
}
