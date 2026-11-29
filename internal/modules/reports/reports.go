package reports

import (
	"context"
	"strings"
	"time"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/query"
	"food-truck-api-go/internal/shared"
)

func (a *Service) readReport(ctx context.Context, params query.Values, kind string) (any, error) {
	from, to := params.Get("from"), params.Get("to")
	start, err1 := time.ParseInLocation("2006-01-02", from, shared.Lima)
	end, err2 := time.ParseInLocation("2006-01-02", to, shared.Lima)
	end = end.AddDate(0, 0, 1)
	if !strings.HasPrefix(from, "20") || !strings.HasPrefix(to, "20") || err1 != nil || err2 != nil || !end.After(start) || end.After(start.AddDate(0, 0, 366)) {
		return nil, apperror.Bad("Indica un rango válido de hasta 366 días")
	}
	start, end = start.UTC(), end.UTC()
	switch kind {
	case "dashboard":
		return readDashboardReport(ctx, a.pool, start, end)
	case "sales":
		group := params.Get("groupBy", "day")
		if !shared.Contains([]string{"day", "month"}, group) {
			return nil, apperror.Bad("groupBy debe ser day o month")
		}
		return readSalesReport(ctx, a.pool, start, end, group)
	case "products":
		limit, err := params.Int("limit", 20, 1, 100)
		if err != nil {
			return nil, err
		}
		return readProductReport(ctx, a.pool, start, end, limit)
	case "waiters":
		return readWaiterReport(ctx, a.pool, start, end)
	case "payment-methods":
		return readPaymentMethodReport(ctx, a.pool, start, end)
	case "cash-sessions":
		return readCashSessionsReport(ctx, a.pool, start, end, params.Get("cashRegisterId"))
	default:
		return nil, apperror.Bad("Reporte no reconocido")
	}
}
