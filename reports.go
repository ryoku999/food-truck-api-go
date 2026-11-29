package main

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

const reportWindow = `WITH records AS (
 SELECT p."orderId",o."createdById",p."paidAt",p.status,p.amount,o.status AS order_status,
 m.id,m.code,m.name,u.username
 FROM payments p JOIN orders o ON o.id=p."orderId" JOIN payment_methods m ON m.id=p."paymentMethodId"
 LEFT JOIN users u ON u.id=o."createdById"
 WHERE p."paidAt">=$1 AND p."paidAt"<$2 AND p.status IN ('COMPLETED','CANCELLED','REFUNDED')
 )`
const countedPayment = `status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')`
const reportTotals = `jsonb_build_object(
 'collected',coalesce(sum(amount) FILTER(WHERE ` + countedPayment + `),0)::numeric(18,2)::text,
 'cancelled',coalesce(sum(amount) FILTER(WHERE status='CANCELLED'),0)::numeric(18,2)::text,
 'refunded',coalesce(sum(amount) FILTER(WHERE status='REFUNDED'),0)::numeric(18,2)::text,
 'paymentCount',count(*) FILTER(WHERE ` + countedPayment + `),
 'orderCount',count(DISTINCT "orderId") FILTER(WHERE ` + countedPayment + `))`

func (a *application) reportRoutes(r fiber.Router) {
	for _, path := range []string{"dashboard", "sales", "products", "waiters", "payment-methods", "cash-sessions"} {
		route(r, "GET", "/reports/"+path, 200, func(c fiber.Ctx) (any, error) { return a.report(c, path) }, a.auth(managers))
	}
}
func (a *application) report(c fiber.Ctx, kind string) (any, error) {
	from, to := c.Query("from"), c.Query("to")
	start, err1 := time.ParseInLocation("2006-01-02", from, lima)
	end, err2 := time.ParseInLocation("2006-01-02", to, lima)
	end = end.AddDate(0, 0, 1)
	if !strings.HasPrefix(from, "20") || !strings.HasPrefix(to, "20") || err1 != nil || err2 != nil || !end.After(start) || end.After(start.AddDate(0, 0, 366)) {
		return nil, bad("Indica un rango válido de hasta 366 días")
	}
	args := []any{start.UTC(), end.UTC()}
	var sql string
	switch kind {
	case "dashboard":
		sql = reportWindow + ` SELECT ` + reportTotals + `||jsonb_build_object(
   'cancelledOrders',(SELECT count(*) FROM orders WHERE "openedAt">=$1 AND "openedAt"<$2 AND status='CANCELLED'),
   'openOrders',(SELECT count(*) FROM orders WHERE "openedAt">=$1 AND "openedAt"<$2 AND status='SENT')) FROM records`
	case "sales":
		group := c.Query("groupBy", "day")
		if !has([]string{"day", "month"}, group) {
			return nil, bad("groupBy debe ser day o month")
		}
		args = append(args, group)
		sql = reportWindow + `, grouped AS (
   SELECT to_char(("paidAt" AT TIME ZONE 'UTC') AT TIME ZONE 'America/Lima',CASE WHEN $3='month' THEN 'YYYY-MM' ELSE 'YYYY-MM-DD' END) AS period,
   ` + reportTotals + ` AS stats FROM records GROUP BY 1)
   SELECT jsonb_build_object('groupBy',$3::text,'items',coalesce((SELECT jsonb_agg(jsonb_build_object('period',period)||stats ORDER BY period) FROM grouped),'[]'::jsonb),
   'totals',(SELECT ` + reportTotals + ` FROM records))`
	case "products":
		limit, err := queryInt(c, "limit", 20, 1, 100)
		if err != nil {
			return nil, err
		}
		args = append(args, limit)
		sql = `SELECT jsonb_build_object('items',coalesce(jsonb_agg(to_jsonb(g) ORDER BY quantity DESC,name,"productId"),'[]'::jsonb)) FROM (
   SELECT i."productId",i."productNameSnapshot" AS name,sum(i.quantity) AS quantity,sum(i.subtotal)::numeric(18,2)::text AS subtotal
   FROM order_items i JOIN orders o ON o.id=i."orderId" WHERE i.status='SENT' AND o.status='PAID' AND o."paidAt">=$1 AND o."paidAt"<$2
   AND EXISTS(SELECT 1 FROM payments WHERE "orderId"=o.id AND status='COMPLETED')
   GROUP BY 1,2 ORDER BY quantity DESC,name,"productId" LIMIT $3) g`
	case "waiters":
		sql = reportWindow + `, grouped AS (SELECT "createdById" AS id,username,` + reportTotals + ` AS stats FROM records GROUP BY 1,2)
   SELECT jsonb_build_object('items',coalesce(jsonb_agg(jsonb_build_object('userId',id,'username',username)||stats
    ORDER BY (stats->>'collected')::numeric DESC,coalesce(id::text,'')),'[]'::jsonb)) FROM grouped`
	case "payment-methods":
		sql = reportWindow + `, grouped AS (SELECT id,code,name,` + reportTotals + ` AS stats FROM records GROUP BY 1,2,3)
   SELECT jsonb_build_object('items',coalesce((SELECT jsonb_agg(jsonb_build_object('id',id,'code',code,'name',name)||stats ORDER BY code::text) FROM grouped),'[]'::jsonb),
   'totals',(SELECT ` + reportTotals + ` FROM records))`
	case "cash-sessions":
		args = append(args, c.Query("cashRegisterId"))
		sql = `SELECT jsonb_build_object('items',coalesce(jsonb_agg(jsonb_build_object('id',s.id,'openedAt',s."openedAt",'closedAt',s."closedAt",
    'openingAmount',s."openingAmount"::text,'expectedAmount',s."expectedAmount"::text,'actualAmount',s."actualAmount"::text,'difference',s.difference::text,
    'cashRegister',jsonb_build_object('id',r.id,'name',r.name)) ORDER BY s."closedAt" DESC,s.id DESC),'[]'::jsonb))
   FROM cash_register_sessions s JOIN cash_registers r ON r.id=s."cashRegisterId"
   WHERE s.status='CLOSED' AND s."closedAt">=$1 AND s."closedAt"<$2 AND (NULLIF($3,'') IS NULL OR r.id=NULLIF($3,'')::uuid)`
	}
	return readJSON(c.Context(), a.pool, sql, args...)
}
