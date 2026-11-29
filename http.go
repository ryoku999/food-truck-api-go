package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type object = map[string]any

type apiError struct {
	status  int
	message any
	code    string
}

func (e *apiError) Error() string       { return fmt.Sprint(e.message) }
func bad(message string) error          { return &apiError{status: 400, message: message} }
func missing(message string) error      { return &apiError{status: 404, message: message} }
func conflict(message string) error     { return &apiError{status: 409, message: message} }
func unauthorized(message string) error { return &apiError{status: 401, message: message} }
func rateLimit(c fiber.Ctx) error {
	return &apiError{status: 429, message: "ThrottlerException: Too Many Requests"}
}

func handleError(c fiber.Ctx, err error) error {
	var api *apiError
	var fe *fiber.Error
	var pe *pgconn.PgError
	switch {
	case errors.As(err, &api):
	case errors.Is(err, pgx.ErrNoRows):
		api = &apiError{status: 404, message: "Recurso no encontrado"}
	case errors.As(err, &pe) && (pe.Code == "23505" || pe.Code == "23503" || pe.Code == "40001"):
		api = &apiError{status: 409, message: "La operación entra en conflicto con el estado actual"}
	case errors.As(err, &pe) && (pe.Code == "22P02" || pe.Code == "22003" || pe.Code == "23514" || pe.Code == "23502"):
		api = &apiError{status: 400, message: "Datos inválidos"}
	case errors.As(err, &fe):
		api = &apiError{status: fe.Code, message: fe.Message}
	default:
		if pe != nil && strings.HasPrefix(pe.Code, "42") {
			slog.Error("Consulta SQL inválida", "method", c.Method(), "path", c.Path(), "state", pe.Code, "message", pe.Message)
		} else {
			slog.Error("Error interno", "method", c.Method(), "path", c.Path(), "type", fmt.Sprintf("%T", err))
		}
		api = &apiError{status: 500, message: "Internal server error"}
	}
	payload := object{"message": api.message}
	if api.code != "" {
		payload["code"] = api.code
	} else {
		payload["statusCode"] = api.status
		if api.status != 500 {
			payload["error"] = http.StatusText(api.status)
		}
	}
	return c.Status(api.status).JSON(payload)
}

type endpoint func(fiber.Ctx) (any, error)

func route(r fiber.Router, method, path string, status int, h endpoint, middleware ...fiber.Handler) {
	handler := func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 20*time.Second)
		defer cancel()
		c.SetContext(ctx)
		for _, key := range []string{"id", "itemId", "fileId", "groupId", "partId"} {
			if id := c.Params(key); id != "" {
				if _, err := uuid.Parse(id); err != nil {
					return &apiError{status: 400, message: []string{key + " must be a UUID"}}
				}
			}
		}
		data, err := h(c)
		if err != nil {
			return err
		}
		return c.Status(status).JSON(object{"success": true, "path": c.OriginalURL(), "data": data})
	}
	handlers := make([]any, 0, len(middleware)+1)
	for _, m := range middleware {
		handlers = append(handlers, m)
	}
	handlers = append(handlers, handler)
	r.Add([]string{method}, path, handlers[0], handlers[1:]...)
}

func requestBody(c fiber.Ctx, keys ...string) (object, error) {
	data := object{}
	raw := c.Body()
	if len(raw) == 0 {
		return data, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil || data == nil || decoder.InputOffset() < int64(len(bytes.TrimSpace(raw))) {
		return nil, bad("JSON inválido")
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
		return nil, &apiError{status: 400, message: issues}
	}
	return data, nil
}

func str(v any) string  { s, _ := v.(string); return s }
func trim(v any) string { return strings.TrimSpace(str(v)) }
func queryInt(c fiber.Ctx, name string, fallback, min, max int) (int, error) {
	raw := c.Query(name)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		return 0, bad(name + " fuera de rango")
	}
	return n, nil
}
func queryBool(c fiber.Ctx, name string) (*bool, error) {
	switch c.Query(name) {
	case "":
		return nil, nil
	case "true":
		x := true
		return &x, nil
	case "false":
		x := false
		return &x, nil
	default:
		return nil, bad(name + " must be a boolean value")
	}
}

type querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

var sqlDate = regexp.MustCompile(`"(createdAt|updatedAt|openedAt|closedAt|paidAt|sentAt|cancelledAt|joinedAt|lastSeenAt|processingAt|printedAt|failedAt)"\s*:\s*"([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]{1,3})?)"`)

func readJSON(ctx context.Context, q querier, sql string, args ...any) (any, error) {
	var data json.RawMessage
	err := q.QueryRow(ctx, sql, args...).Scan(&data)
	if err != nil {
		return nil, err
	}
	if len(data) > 0 {
		data = sqlDate.ReplaceAllFunc(data, func(raw []byte) []byte {
			parts := sqlDate.FindSubmatch(raw)
			t, err := time.Parse("2006-01-02T15:04:05", string(parts[2]))
			if err != nil {
				return raw
			}
			return fmt.Appendf(nil, `"%s":"%s"`, parts[1], t.Format(jsonTime))
		})
	}
	return data, nil
}

func inTx[T any](ctx context.Context, a *application, fn func(pgx.Tx) (T, error)) (T, error) {
	var zero T
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer tx.Rollback(context.Background())
	data, err := fn(tx)
	if err != nil {
		return zero, err
	}
	if err = tx.Commit(ctx); err != nil {
		return zero, err
	}
	return data, nil
}

func (a *application) routes(r fiber.Router) {
	route(r, "GET", "/", 200, func(c fiber.Ctx) (any, error) { return object{"messsage": "FoodTruck API"}, nil })
	route(r, "GET", "/health", 200, func(c fiber.Ctx) (any, error) {
		return object{"timestamp": timestamp(), "services": object{"database": a.databaseHealthy(c.Context())}}, nil
	})
	loginLimit := limiter.New(limiter.Config{Max: 10, Expiration: time.Minute, LimitReached: rateLimit})
	route(r, "POST", "/auth/login", 200, a.login, loginLimit)
	route(r, "POST", "/auth/logout", 200, a.logout)
	route(r, "POST", "/auth/refresh", 200, a.refresh)
	route(r, "GET", "/auth/me", 200, func(c fiber.Ctx) (any, error) { return currentUser(c), nil }, a.auth())
	a.catalogRoutes(r)
	a.fileRoutes(r)
	a.userRoutes(r)
	a.orderRoutes(r)
	a.paymentRoutes(r)
	a.printRoutes(r)
	a.reportRoutes(r)
	a.auditRoutes(r)
}
