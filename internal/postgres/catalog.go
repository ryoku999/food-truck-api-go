package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/shared"

	"github.com/jackc/pgx/v5"
)

type Filters struct {
	Values     []any
	conditions []string
}

func (f *Filters) Add(value any, condition string) {
	f.Values = append(f.Values, value)
	f.conditions = append(f.conditions, fmt.Sprintf(condition, len(f.Values)))
}

func (f Filters) Where() string {
	if len(f.conditions) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(f.conditions, " AND ")
}

func Value(v any) any {
	if n, ok := v.(json.Number); ok {
		if x, err := n.Int64(); err == nil {
			return x
		}
		return n.String()
	}
	return v
}

// All identifiers originate from the declared fields for the concrete endpoint.

func WriteRecord(ctx context.Context, q Querier, table, id string, body shared.Object, updated bool) (string, error) {
	keys := make([]string, 0, len(body))
	values := make([]any, 0, len(body)+1)
	var setters, placeholders []string
	for key, value := range body {
		k := pgx.Identifier{key}.Sanitize()
		keys = append(keys, k)
		values = append(values, Value(value))
		p := fmt.Sprintf("$%d", len(values))
		placeholders = append(placeholders, p)
		setters = append(setters, k+"="+p)
	}
	name := pgx.Identifier{table}.Sanitize()
	var sql string
	if id == "" {
		if len(keys) == 0 {
			sql = "INSERT INTO " + name + " DEFAULT VALUES"
		} else {
			sql = "INSERT INTO " + name + " (" + strings.Join(keys, ",") + ") VALUES (" + strings.Join(placeholders, ",") + ")"
		}
	} else {
		if updated {
			setters = append(setters, `"updatedAt"=CURRENT_TIMESTAMP`)
		}
		if len(setters) == 0 {
			return "", apperror.Bad("Debe enviar al menos un campo para actualizar")
		}
		values = append(values, id)
		sql = fmt.Sprintf("UPDATE %s SET %s WHERE id=$%d", name, strings.Join(setters, ","), len(values))
	}
	var result string
	err := q.QueryRow(ctx, sql+" RETURNING id::text", values...).Scan(&result)
	return result, err
}

func AssertActive(ctx context.Context, q Querier, table, id, message string) error {
	var active bool
	err := q.QueryRow(ctx, `SELECT active FROM `+pgx.Identifier{table}.Sanitize()+` WHERE id=$1 FOR KEY SHARE`, id).Scan(&active)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !active {
		return apperror.Conflict(message)
	}
	return err
}

func Paginated(ctx context.Context, q Querier, f Filters, page, size int, sql, order string) (any, error) {
	Where := f.Where()
	args := f.Values
	return ReadJSON(ctx, q, `WITH source AS (`+sql+Where+`), count_rows AS (SELECT count(*) AS n FROM source),
 window_rows AS (SELECT t.* FROM source t ORDER BY `+order+` LIMIT `+strconv.Itoa(size)+` OFFSET `+strconv.Itoa((page-1)*size)+`)
 SELECT jsonb_build_object('items',coalesce((SELECT jsonb_agg(t.payload ORDER BY `+order+`) FROM window_rows t),'[]'::jsonb),
 'meta',jsonb_build_object('page',`+strconv.Itoa(page)+`,'pageSize',`+strconv.Itoa(size)+`,'total',n,'pageCount',ceil(n::numeric/`+strconv.Itoa(size)+`))) FROM count_rows`, args...)
}

func (f *Filters) AddCondition(condition string) {
	f.conditions = append(f.conditions, condition)
}
