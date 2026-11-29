package query

import (
	"strconv"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5"
)

type Values map[string]string

func (q Values) Get(name string, fallback ...string) string {
	v := q[name]
	if v == "" && len(fallback) > 0 {
		return fallback[0]
	}
	return v
}

func (q Values) Int(name string, fallback, min, max int) (int, error) {
	raw := q.Get(name)
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		return 0, apperror.Bad(name + " fuera de rango")
	}
	return n, nil
}

func (q Values) Bool(name string) (*bool, error) {
	switch q.Get(name) {
	case "":
		return nil, nil
	case "true":
		x := true
		return &x, nil
	case "false":
		x := false
		return &x, nil
	default:
		return nil, apperror.Bad(name + " must be a boolean value")
	}
}

func (q Values) Page(fallbackSort, fallbackDirection string, sortFields ...string) (int, int, string, error) {
	page, err := q.Int("page", 1, 1, 1000000)
	if err != nil {
		return 0, 0, "", err
	}
	size, err := q.Int("pageSize", 20, 1, 100)
	if err != nil {
		return 0, 0, "", err
	}
	sortField := q.Get("sortBy", fallbackSort)
	direction := q.Get("sortOrder", fallbackDirection)
	if !shared.Contains(sortFields, sortField) || !shared.Contains([]string{"asc", "desc"}, direction) {
		return 0, 0, "", apperror.Bad("Ordenamiento inválido")
	}
	return page, size, `t.` + pgx.Identifier{sortField}.Sanitize() + " " + direction + ",t.id", nil
}
