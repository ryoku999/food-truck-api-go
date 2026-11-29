-- name: ReadDashboardReport :one
WITH records AS (
 SELECT p."orderId",o."createdById",p."paidAt",p.status,p.amount,o.status AS order_status,
 m.id,m.code,m.name,u.username
 FROM payments p JOIN orders o ON o.id=p."orderId" JOIN payment_methods m ON m.id=p."paymentMethodId"
 LEFT JOIN users u ON u.id=o."createdById"
 WHERE p."paidAt">=sqlc.arg(arg_start) AND p."paidAt"<sqlc.arg(arg_end) AND p.status IN ('COMPLETED','CANCELLED','REFUNDED')
 ) SELECT (jsonb_build_object(
 'collected',coalesce(sum(amount) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),0)::numeric(18,2)::text,
 'cancelled',coalesce(sum(amount) FILTER(WHERE status='CANCELLED'),0)::numeric(18,2)::text,
 'refunded',coalesce(sum(amount) FILTER(WHERE status='REFUNDED'),0)::numeric(18,2)::text,
 'paymentCount',count(*) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),
 'orderCount',count(DISTINCT "orderId") FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')))||jsonb_build_object(
   'cancelledOrders',(SELECT count(*) FROM orders AS summary WHERE summary."openedAt">=sqlc.arg(arg_start) AND summary."openedAt"<sqlc.arg(arg_end) AND summary.status='CANCELLED'),
   'openOrders',(SELECT count(*) FROM orders AS summary WHERE summary."openedAt">=sqlc.arg(arg_start) AND summary."openedAt"<sqlc.arg(arg_end) AND summary.status='SENT')))::jsonb AS payload FROM records;

-- name: ReadSalesReport :one
WITH records AS (
 SELECT p."orderId",o."createdById",p."paidAt",p.status,p.amount,o.status AS order_status,
 m.id,m.code,m.name,u.username
 FROM payments p JOIN orders o ON o.id=p."orderId" JOIN payment_methods m ON m.id=p."paymentMethodId"
 LEFT JOIN users u ON u.id=o."createdById"
 WHERE p."paidAt">=sqlc.arg(arg_start) AND p."paidAt"<sqlc.arg(arg_end) AND p.status IN ('COMPLETED','CANCELLED','REFUNDED')
 ), grouped AS (
   SELECT to_char(("paidAt" AT TIME ZONE 'UTC') AT TIME ZONE 'America/Lima',CASE WHEN sqlc.arg(arg_group_by)='month' THEN 'YYYY-MM' ELSE 'YYYY-MM-DD' END) AS period,
   jsonb_build_object(
 'collected',coalesce(sum(amount) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),0)::numeric(18,2)::text,
 'cancelled',coalesce(sum(amount) FILTER(WHERE status='CANCELLED'),0)::numeric(18,2)::text,
 'refunded',coalesce(sum(amount) FILTER(WHERE status='REFUNDED'),0)::numeric(18,2)::text,
 'paymentCount',count(*) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),
 'orderCount',count(DISTINCT "orderId") FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED'))) AS stats FROM records GROUP BY 1)
   SELECT (jsonb_build_object('groupBy',sqlc.arg(arg_group_by)::text,'items',coalesce((SELECT jsonb_agg(jsonb_build_object('period',period)||stats ORDER BY period) FROM grouped),'[]'::jsonb),
   'totals',(SELECT jsonb_build_object(
 'collected',coalesce(sum(amount) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),0)::numeric(18,2)::text,
 'cancelled',coalesce(sum(amount) FILTER(WHERE status='CANCELLED'),0)::numeric(18,2)::text,
 'refunded',coalesce(sum(amount) FILTER(WHERE status='REFUNDED'),0)::numeric(18,2)::text,
 'paymentCount',count(*) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),
 'orderCount',count(DISTINCT "orderId") FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED'))) FROM records)))::jsonb AS payload;

-- name: ReadProductReport :one
SELECT (jsonb_build_object('items',coalesce(jsonb_agg(to_jsonb(g) ORDER BY quantity DESC,name,"productId"),'[]'::jsonb)))::jsonb AS payload FROM (
   SELECT i."productId",i."productNameSnapshot" AS name,sum(i.quantity) AS quantity,sum(i.subtotal)::numeric(18,2)::text AS subtotal
   FROM order_items i JOIN orders o ON o.id=i."orderId" WHERE i.status='SENT' AND o.status='PAID' AND o."paidAt">=sqlc.arg(arg_start) AND o."paidAt"<sqlc.arg(arg_end)
   AND EXISTS(SELECT 1 FROM payments WHERE "orderId"=o.id AND status='COMPLETED')
   GROUP BY 1,2 ORDER BY quantity DESC,name,"productId" LIMIT sqlc.arg(arg_limit)) g;

-- name: ReadWaiterReport :one
WITH records AS (
 SELECT p."orderId",o."createdById",p."paidAt",p.status,p.amount,o.status AS order_status,
 m.id,m.code,m.name,u.username
 FROM payments p JOIN orders o ON o.id=p."orderId" JOIN payment_methods m ON m.id=p."paymentMethodId"
 LEFT JOIN users u ON u.id=o."createdById"
 WHERE p."paidAt">=sqlc.arg(arg_start) AND p."paidAt"<sqlc.arg(arg_end) AND p.status IN ('COMPLETED','CANCELLED','REFUNDED')
 ), grouped AS (SELECT "createdById" AS id,username,jsonb_build_object(
 'collected',coalesce(sum(amount) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),0)::numeric(18,2)::text,
 'cancelled',coalesce(sum(amount) FILTER(WHERE status='CANCELLED'),0)::numeric(18,2)::text,
 'refunded',coalesce(sum(amount) FILTER(WHERE status='REFUNDED'),0)::numeric(18,2)::text,
 'paymentCount',count(*) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),
 'orderCount',count(DISTINCT "orderId") FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED'))) AS stats FROM records GROUP BY 1,2)
   SELECT (jsonb_build_object('items',coalesce(jsonb_agg(jsonb_build_object('userId',id,'username',username)||stats
    ORDER BY (stats->>'collected')::numeric DESC,coalesce(id::text,'')),'[]'::jsonb)))::jsonb AS payload FROM grouped;

-- name: ReadPaymentMethodReport :one
WITH records AS (
 SELECT p."orderId",o."createdById",p."paidAt",p.status,p.amount,o.status AS order_status,
 m.id,m.code,m.name,u.username
 FROM payments p JOIN orders o ON o.id=p."orderId" JOIN payment_methods m ON m.id=p."paymentMethodId"
 LEFT JOIN users u ON u.id=o."createdById"
 WHERE p."paidAt">=sqlc.arg(arg_start) AND p."paidAt"<sqlc.arg(arg_end) AND p.status IN ('COMPLETED','CANCELLED','REFUNDED')
 ), grouped AS (SELECT id,code,name,jsonb_build_object(
 'collected',coalesce(sum(amount) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),0)::numeric(18,2)::text,
 'cancelled',coalesce(sum(amount) FILTER(WHERE status='CANCELLED'),0)::numeric(18,2)::text,
 'refunded',coalesce(sum(amount) FILTER(WHERE status='REFUNDED'),0)::numeric(18,2)::text,
 'paymentCount',count(*) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),
 'orderCount',count(DISTINCT "orderId") FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED'))) AS stats FROM records GROUP BY 1,2,3)
   SELECT (jsonb_build_object('items',coalesce((SELECT jsonb_agg(jsonb_build_object('id',id,'code',code,'name',name)||stats ORDER BY code::text) FROM grouped),'[]'::jsonb),
   'totals',(SELECT jsonb_build_object(
 'collected',coalesce(sum(amount) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),0)::numeric(18,2)::text,
 'cancelled',coalesce(sum(amount) FILTER(WHERE status='CANCELLED'),0)::numeric(18,2)::text,
 'refunded',coalesce(sum(amount) FILTER(WHERE status='REFUNDED'),0)::numeric(18,2)::text,
 'paymentCount',count(*) FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED')),
 'orderCount',count(DISTINCT "orderId") FILTER(WHERE status='COMPLETED' AND order_status NOT IN ('DRAFT','CANCELLED'))) FROM records)))::jsonb AS payload;

-- name: ReadCashSessionsReport :one
SELECT (jsonb_build_object('items',coalesce(jsonb_agg(jsonb_build_object('id',s.id,'openedAt',s."openedAt",'closedAt',s."closedAt",
    'openingAmount',s."openingAmount"::text,'expectedAmount',s."expectedAmount"::text,'actualAmount',s."actualAmount"::text,'difference',s.difference::text,
    'cashRegister',jsonb_build_object('id',r.id,'name',r.name)) ORDER BY s."closedAt" DESC,s.id DESC),'[]'::jsonb)))::jsonb AS payload FROM cash_register_sessions s JOIN cash_registers r ON r.id=s."cashRegisterId"
   WHERE s.status='CLOSED' AND s."closedAt">=sqlc.arg(arg_start) AND s."closedAt"<sqlc.arg(arg_end) AND (NULLIF(sqlc.arg(arg_register_id),'') IS NULL OR r.id=NULLIF(sqlc.arg(arg_register_id),'')::uuid);
