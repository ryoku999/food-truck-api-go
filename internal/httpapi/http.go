package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func RateLimit(c fiber.Ctx) error {
	return &apperror.Error{Status: 429, Message: "ThrottlerException: Too Many Requests"}
}

func HandleError(c fiber.Ctx, err error) error {
	var api *apperror.Error
	var fe *fiber.Error
	var pe *pgconn.PgError
	switch {
	case errors.As(err, &api):
	case errors.Is(err, pgx.ErrNoRows):
		api = &apperror.Error{Status: 404, Message: "Recurso no encontrado"}
	case errors.As(err, &pe) && (pe.Code == "23505" || pe.Code == "23503" || pe.Code == "40001"):
		api = &apperror.Error{Status: 409, Message: "La operación entra en conflicto con el estado actual"}
	case errors.As(err, &pe) && (pe.Code == "22P02" || pe.Code == "22003" || pe.Code == "23514" || pe.Code == "23502"):
		api = &apperror.Error{Status: 400, Message: "Datos inválidos"}
	case errors.As(err, &fe):
		api = &apperror.Error{Status: fe.Code, Message: fe.Message}
	default:
		if pe != nil && strings.HasPrefix(pe.Code, "42") {
			slog.Error("Consulta SQL inválida", "method", c.Method(), "path", c.Path(), "state", pe.Code, "message", pe.Message)
		} else {
			slog.Error("Error interno", "method", c.Method(), "path", c.Path(), "type", fmt.Sprintf("%T", err))
		}
		api = &apperror.Error{Status: 500, Message: "Internal server error"}
	}
	payload := shared.Object{"message": api.Message}
	if api.Code != "" {
		payload["code"] = api.Code
	} else {
		payload["statusCode"] = api.Status
		if api.Status != 500 {
			payload["error"] = http.StatusText(api.Status)
		}
	}
	return c.Status(api.Status).JSON(payload)
}

type Endpoint func(fiber.Ctx) (any, error)

func Route(r fiber.Router, method, path string, status int, h Endpoint, middleware ...fiber.Handler) {
	handler := func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 20*time.Second)
		defer cancel()
		c.SetContext(ctx)
		for _, key := range []string{"id", "itemId", "fileId", "groupId", "partId"} {
			if id := c.Params(key); id != "" {
				if _, err := uuid.Parse(id); err != nil {
					return &apperror.Error{Status: 400, Message: []string{key + " must be a UUID"}}
				}
			}
		}
		data, err := h(c)
		if err != nil {
			return err
		}
		return c.Status(status).JSON(shared.Object{"success": true, "path": c.OriginalURL(), "data": data})
	}
	handlers := make([]any, 0, len(middleware)+1)
	for _, m := range middleware {
		handlers = append(handlers, m)
	}
	handlers = append(handlers, handler)
	r.Add([]string{method}, path, handlers[0], handlers[1:]...)
}

func Body(c fiber.Ctx, keys ...string) (shared.Object, error) {
	data := shared.Object{}
	raw := c.Body()
	if len(raw) == 0 {
		return data, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil || data == nil || decoder.InputOffset() < int64(len(bytes.TrimSpace(raw))) {
		return nil, apperror.Bad("JSON inválido")
	}
	var issues []string
	for key := range data {
		permitted := false
		for _, known := range keys {
			if key == known {
				permitted = true
				break
			}
		}
		if !permitted {
			issues = append(issues, "property "+key+" should not exist")
		}
	}
	if len(issues) > 0 {
		return nil, &apperror.Error{Status: 400, Message: issues}
	}
	return data, nil
}

func QueryValues(c fiber.Ctx) query.Values {
	values := make(query.Values)
	for key := range c.Queries() {
		values[key] = c.Query(key)
	}
	return values
}
