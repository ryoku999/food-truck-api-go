-- name: ReadBusinessLogoLocation :one
SELECT f.bucket,f."objectKey",f.size FROM businesses b JOIN files f ON f.id=b."logoFileId"
  WHERE b.id=sqlc.arg(arg_business_id)::text::uuid AND f.type='LOGO';

-- name: ReadPaymentOrder :one
SELECT "orderId"::text FROM payments WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: ReadTicketBusiness :one
SELECT coalesce(nullif("tradeName",''),name),"documentNumber",address,phone FROM businesses ORDER BY "createdAt" LIMIT 1;

-- name: ReadBillPartTitle :one
SELECT name,total::text FROM bill_parts WHERE id=sqlc.arg(arg_part_id)::text::uuid AND "orderId"=sqlc.arg(arg_order_id)::text::uuid;

-- name: FindMatchingPrintJob :one
SELECT (to_jsonb(j))::jsonb AS payload FROM print_jobs j WHERE "documentKey"=sqlc.arg(arg_key) OR
    (sqlc.arg(arg_include_tracked) AND "documentKey" LIKE sqlc.arg(arg_key_prefix)||'%' AND status IN ('PENDING','PROCESSING','FAILED')) ORDER BY ("documentKey"=sqlc.arg(arg_key)) DESC,"createdAt" DESC LIMIT 1;

-- name: ReadTicketNumber :one
SELECT number FROM payment_ticket_numbers WHERE key=sqlc.arg(arg_number_key);

-- name: ReserveTicketNumber :one
INSERT INTO payment_ticket_numbers (key) VALUES (sqlc.arg(arg_number_key)) ON CONFLICT (key) DO UPDATE SET key=EXCLUDED.key RETURNING number;

-- name: LinkPrintJobItem :execresult
INSERT INTO print_job_items ("printJobId","orderItemId") VALUES (sqlc.arg(arg_job_id)::text::uuid,sqlc.arg(arg_item_id)::text::uuid);

-- name: LockOrderItem :one
SELECT status,coalesce("productId"::text,'')::text,"productVariantId",quantity,notes
   FROM order_items WHERE id=sqlc.arg(arg_item_id)::text::uuid AND "orderId"=sqlc.arg(arg_order_id)::text::uuid FOR UPDATE;

-- name: DeleteOrderItem :execresult
DELETE FROM order_items WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: SplitCancelledItem :one
INSERT INTO order_items ("orderId","productId","productVariantId","productNameSnapshot","variantNameSnapshot",
    quantity,"unitPrice","modifiersPrice",subtotal,notes,status,"productionArea","sentAt","cancelledAt","createdById","cancelledById","cancellationReason")
    SELECT "orderId","productId","productVariantId","productNameSnapshot","variantNameSnapshot",
    sqlc.arg(arg_count)::integer,"unitPrice","modifiersPrice",("unitPrice"+"modifiersPrice")*sqlc.arg(arg_count)::integer,notes,'CANCELLED',"productionArea","sentAt",CURRENT_TIMESTAMP,"createdById",sqlc.arg(arg_actor)::text::uuid,sqlc.arg(arg_reason)
    FROM order_items AS source WHERE source.id=sqlc.arg(arg_id)::text::uuid RETURNING id::text;

-- name: CancelOrderItem :execresult
UPDATE order_items SET status='CANCELLED',"cancelledAt"=CURRENT_TIMESTAMP,"cancelledById"=sqlc.arg(arg_actor)::text::uuid,
    "cancellationReason"=sqlc.arg(arg_reason),"updatedAt"=CURRENT_TIMESTAMP WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: ReadItemModifierIDs :one
SELECT (coalesce(jsonb_agg("modifierOptionId") FILTER (WHERE "modifierOptionId" IS NOT NULL),'[]'::jsonb))::jsonb AS payload FROM order_item_modifiers WHERE "orderItemId"=sqlc.arg(arg_id)::text::uuid;

-- name: ReadItemComboSelections :one
SELECT (coalesce(jsonb_agg(jsonb_build_object('comboGroupId',s.g,'comboGroupItemIds',s.ids)),'[]'::jsonb))::jsonb AS payload FROM (
    SELECT ci."comboGroupId" AS g,jsonb_agg(ci.id) AS ids FROM order_item_combo_selections os JOIN combo_group_items ci ON ci.id=os."comboGroupItemId"
    WHERE os."orderItemId"=sqlc.arg(arg_id)::text::uuid GROUP BY ci."comboGroupId") s;

-- name: ReadItemProduct :one
SELECT p.name,p."basePrice"::text,coalesce(pa.code,ca.code,'NONE')::text,
 p.active AND p.available AND c.active AND coalesce(pa.active,true) AND coalesce(ca.active,true)
 FROM products p JOIN categories c ON c.id=p."categoryId"
 LEFT JOIN production_areas pa ON pa.id=p."productionAreaId" LEFT JOIN production_areas ca ON ca.id=c."productionAreaId" WHERE p.id=sqlc.arg(arg_product_id)::text::uuid;

-- name: ReadItemVariant :one
SELECT name,price::text,active AND available FROM product_variants WHERE id=sqlc.arg(arg_variant_id)::text::uuid AND "productId"=sqlc.arg(arg_product_id)::text::uuid;

-- name: ValidateModifierCounts :one
SELECT NOT EXISTS(SELECT 1 FROM product_modifier_groups l JOIN modifier_groups g ON g.id=l."modifierGroupId"
 CROSS JOIN LATERAL(SELECT count(*) AS n FROM modifier_options mo WHERE mo."modifierGroupId"=g.id AND mo.id=ANY(sqlc.arg(arg_ids)::text[]::uuid[])) sel
 WHERE l."productId"=sqlc.arg(arg_product)::text::uuid AND g.active AND ((g.required OR sel.n>0) AND sel.n<g."minSelections" OR sel.n>g."maxSelections"));

-- name: DeleteItemModifiers :execresult
DELETE FROM order_item_modifiers WHERE "orderItemId"=sqlc.arg(arg_id)::text::uuid;

-- name: DeleteItemCombos :execresult
DELETE FROM order_item_combo_selections WHERE "orderItemId"=sqlc.arg(arg_id)::text::uuid;

-- name: InsertItemModifier :execresult
INSERT INTO order_item_modifiers ("orderItemId","modifierOptionId","groupNameSnapshot","optionNameSnapshot","priceDelta") VALUES (sqlc.arg(arg_item_id)::text::uuid,sqlc.arg(arg_option_id)::text::uuid,sqlc.arg(arg_group),sqlc.arg(arg_option),sqlc.arg(arg_price)::text::numeric);

-- name: InsertItemComboSelection :execresult
INSERT INTO order_item_combo_selections ("orderItemId","comboGroupItemId","groupNameSnapshot","productNameSnapshot","additionalPrice") VALUES (sqlc.arg(arg_item_id)::text::uuid,sqlc.arg(arg_combo_item_id)::text::uuid,sqlc.arg(arg_group),sqlc.arg(arg_product),sqlc.arg(arg_price)::text::numeric);

-- name: CheckDraftItemAvailability :one
SELECT count(*),coalesce(bool_and(p.active AND p.available AND c.active AND coalesce(pa.active,true) AND coalesce(ca.active,true)
  AND (i."productVariantId" IS NULL OR v.active AND v.available)),true)::boolean
  FROM order_items i LEFT JOIN products p ON p.id=i."productId" LEFT JOIN categories c ON c.id=p."categoryId"
  LEFT JOIN production_areas pa ON pa.id=p."productionAreaId" LEFT JOIN production_areas ca ON ca.id=c."productionAreaId"
  LEFT JOIN product_variants v ON v.id=i."productVariantId" WHERE i."orderId"=sqlc.arg(arg_id)::text::uuid AND i.status='DRAFT';

-- name: CountOrderTables :one
SELECT count(*) FROM order_tables WHERE "orderId"=sqlc.arg(arg_order_id)::text::uuid;

-- name: NextOrderRound :one
SELECT greatest(date_trunc('milliseconds',clock_timestamp() AT TIME ZONE 'UTC'),max("sentAt")+interval '1 millisecond')::timestamp,
  (count(DISTINCT "sentAt")+1)::bigint FROM order_items WHERE "orderId"=sqlc.arg(arg_id)::text::uuid;

-- name: MarkDraftItemsSent :execresult
UPDATE order_items SET status='SENT',"sentAt"=sqlc.arg(arg_sent),"updatedAt"=CURRENT_TIMESTAMP WHERE "orderId"=sqlc.arg(arg_id)::text::uuid AND status='DRAFT';

-- name: ListCommandPrinters :one
SELECT ARRAY(SELECT p.id::text FROM printers p JOIN printer_agents a ON a.id=p."printerAgentId"
  WHERE p.active AND p.status='ACTIVE' AND a.active AND p.purpose='GENERAL' LIMIT 2)::text[];

-- name: ReadCommandItemQuantity :one
SELECT quantity,status<>'CANCELLED' FROM order_items WHERE id=sqlc.arg(arg_item_id)::text::uuid;

-- name: CancelPrintJob :execresult
UPDATE print_jobs SET status='CANCELLED' WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: HasTablesInOpenOrders :one
SELECT EXISTS(SELECT 1 FROM order_tables ot JOIN orders o ON o.id=ot."orderId"
  WHERE ot."tableId"=ANY(sqlc.arg(arg_ids)::text[]::uuid[]) AND o.id<>sqlc.arg(arg_order_id)::text::uuid AND o.status IN ('DRAFT','SENT'));

-- name: DeleteOrderTables :execresult
DELETE FROM order_tables WHERE "orderId"=sqlc.arg(arg_order_id)::text::uuid;

-- name: InsertOrderTables :execresult
INSERT INTO order_tables ("orderId","tableId") SELECT sqlc.arg(arg_order_id)::text::uuid,x FROM unnest(sqlc.arg(arg_ids)::text[]::uuid[]) AS x;

-- name: LockOrderNumber :execresult
SELECT pg_advisory_xact_lock(190341, 1);

-- name: CancelOrderRecord :execresult
UPDATE orders SET status='CANCELLED',"closedAt"=CURRENT_TIMESTAMP,"closedById"=sqlc.arg(arg_actor_id)::text::uuid,"updatedAt"=CURRENT_TIMESTAMP WHERE id=sqlc.arg(arg_order_id)::text::uuid;

-- name: HasDraftOrderItems :one
SELECT EXISTS(SELECT 1 FROM order_items WHERE "orderId"=sqlc.arg(arg_id)::text::uuid AND status='DRAFT');

-- name: ReadOrderPaymentBalances :one
SELECT o.total::text,(coalesce((SELECT sum(p.amount) FROM payments p WHERE p."orderId"=o.id AND p.status='COMPLETED'),0))::text,EXISTS(SELECT 1 FROM bill_parts WHERE "orderId"=o.id) FROM orders o WHERE o.id=sqlc.arg(arg_order_id)::text::uuid;

-- name: ReadBillPartBalance :one
SELECT (b.total-coalesce((SELECT sum(p.amount) FROM payments p WHERE p."billPartId"=b.id AND status='COMPLETED'),0))::text
    FROM bill_parts b WHERE b.id=sqlc.arg(arg_part)::text::uuid AND b."orderId"=sqlc.arg(arg_order)::text::uuid;

-- name: InsertSaleMovement :execresult
INSERT INTO cash_movements ("cashSessionId",type,amount,description,"paymentId","userId")
    VALUES (sqlc.arg(arg_session_id)::text::uuid,'SALE',sqlc.arg(arg_amount)::text::numeric,sqlc.arg(arg_description),sqlc.arg(arg_payment_id)::text::uuid,sqlc.arg(arg_actor_id)::text::uuid);

-- name: MarkOrderPaid :execresult
UPDATE orders SET status='PAID',"paidAt"=CURRENT_TIMESTAMP,"closedAt"=CURRENT_TIMESTAMP,"closedById"=sqlc.arg(arg_actor)::text::uuid,"updatedAt"=CURRENT_TIMESTAMP WHERE id=sqlc.arg(arg_order)::text::uuid;

-- name: ReadPaymentLinks :one
SELECT "orderId"::text,"cashSessionId","billPartId" FROM payments WHERE id=sqlc.arg(arg_payment_id)::text::uuid;

-- name: LockPaymentState :one
SELECT status,amount::text FROM payments WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: OrderTablesReassigned :one
SELECT EXISTS(SELECT 1 FROM order_tables original JOIN order_tables other USING ("tableId")
    JOIN orders o ON o.id=other."orderId" WHERE original."orderId"=sqlc.arg(arg_id)::text::uuid AND o.id<>sqlc.arg(arg_id)::text::uuid AND o.status IN ('DRAFT','SENT'));

-- name: ReopenPaidOrder :execresult
UPDATE orders SET status='SENT',"paidAt"=NULL,"closedAt"=NULL,"closedById"=NULL,"updatedAt"=CURRENT_TIMESTAMP WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: RestoreOrderTables :execresult
UPDATE "tables" t SET status='OCCUPIED',"updatedAt"=CURRENT_TIMESTAMP FROM order_tables l WHERE l."orderId"=sqlc.arg(arg_id)::text::uuid AND l."tableId"=t.id;

-- name: CancelPaymentRecord :execresult
UPDATE payments SET status='CANCELLED',"updatedAt"=CURRENT_TIMESTAMP WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: CancelPaymentDocuments :execresult
UPDATE print_jobs SET status='CANCELLED',error='Pago anulado' WHERE "orderId"=sqlc.arg(arg_order_id)::text::uuid AND status IN ('PENDING','FAILED') AND
   (type='CUSTOMER_TICKET' OR "documentKey"=sqlc.arg(arg_payment_key) OR "documentKey" LIKE sqlc.arg(arg_part_key));

-- name: ReverseCashMovement :execresult
UPDATE cash_movements SET type='ADJUSTMENT',amount=0,description=sqlc.arg(arg_description),"userId"=sqlc.arg(arg_actor_id)::text::uuid WHERE "paymentId"=sqlc.arg(arg_payment_id)::text::uuid;

-- name: HasUnassignedPayments :one
SELECT EXISTS(SELECT 1 FROM payments WHERE "orderId"=sqlc.arg(arg_id)::text::uuid AND status='COMPLETED' AND "billPartId" IS NULL);

-- name: InsertBillPart :one
INSERT INTO bill_parts ("orderId",name,total)
  SELECT sqlc.arg(arg_order_id)::text::uuid,coalesce(nullif(sqlc.arg(arg_name),''),'Parte '||(count(*)+1)::text),sqlc.arg(arg_total)::text::numeric FROM bill_parts WHERE "orderId"=sqlc.arg(arg_order_id)::text::uuid RETURNING id::text;

-- name: InsertBillPartItem :execresult
INSERT INTO bill_part_items ("billPartId","orderItemId",quantity,amount) VALUES (sqlc.arg(arg_part_id)::text::uuid,sqlc.arg(arg_item_id)::text::uuid,sqlc.arg(arg_quantity),sqlc.arg(arg_amount)::text::numeric);

-- name: BillPartHasPayments :one
SELECT EXISTS(SELECT 1 FROM payments WHERE "billPartId"=sqlc.arg(arg_part)::text::uuid AND status<>'CANCELLED');

-- name: RemoveBillPart :execresult
DELETE FROM bill_parts WHERE id=sqlc.arg(arg_part)::text::uuid AND "orderId"=sqlc.arg(arg_id)::text::uuid;

-- name: ReadPrinterAgent :one
SELECT (jsonb_build_object('id',a.id,'name',a.name,'active',a.active,'lastSeenAt',a."lastSeenAt",'createdAt',a."createdAt",'updatedAt',a."updatedAt"))::jsonb AS payload FROM printer_agents a WHERE a.id=sqlc.arg(arg_id)::text::uuid;

-- name: LockPrinter :one
SELECT (to_jsonb(p))::jsonb AS payload FROM printers p WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: ReadPrinter :one
SELECT (to_jsonb(p))::jsonb AS payload FROM printers p WHERE id=sqlc.arg(arg_saved)::text::uuid;

-- name: LockPrinterHistory :one
SELECT name,EXISTS(SELECT 1 FROM print_jobs WHERE "printerId"=sqlc.arg(arg_id)::text::uuid) FROM printers WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: DeletePrinterRecord :execresult
DELETE FROM printers WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: ReadPrintJobPage :one
WITH matching AS (
  SELECT j.id,j."createdAt",to_jsonb(j)||jsonb_build_object('printer',jsonb_build_object('name',p.name),
 'order',(SELECT jsonb_build_object('number',o.number,'type',o.type,
 'tables',coalesce((SELECT jsonb_agg(jsonb_build_object('table',jsonb_build_object('name',t.name,'number',t.number))) FROM order_tables l JOIN "tables" t ON t.id=l."tableId" WHERE l."orderId"=o.id),'[]'::jsonb)) FROM orders o WHERE o.id=j."orderId")) AS job FROM print_jobs j JOIN printers p ON p.id=j."printerId"
  LEFT JOIN orders o ON o.id=j."orderId" WHERE (sqlc.arg(arg_status)='' OR j.status::text=sqlc.arg(arg_status)) AND (sqlc.arg(arg_order_id)='' OR j."orderId"::text=sqlc.arg(arg_order_id)) AND (sqlc.arg(arg_number)::integer=0 OR o.number=sqlc.arg(arg_number))
  AND (sqlc.arg(arg_ticket)::integer=0 OR EXISTS(SELECT 1 FROM payment_ticket_numbers n WHERE n.number=sqlc.arg(arg_ticket) AND
   (j."documentKey"=n.key OR j."documentKey" LIKE n.key||':%' OR j.type='CUSTOMER_TICKET' AND split_part(n.key,':',2)=o.id::text AND j.payload->>'paymentFingerprint'=split_part(n.key,':',3))))
  ), page AS (SELECT * FROM matching ORDER BY "createdAt" DESC,id DESC LIMIT sqlc.arg(arg_limit) OFFSET sqlc.arg(arg_offset))
  SELECT (jsonb_build_object('items',coalesce((SELECT jsonb_agg(job ORDER BY "createdAt" DESC,id DESC) FROM page),'[]'::jsonb),
  'total',(SELECT count(*) FROM matching),'limit',sqlc.arg(arg_limit)::int,'offset',sqlc.arg(arg_offset)::int))::jsonb AS payload;

-- name: ClaimPendingPrintJob :one
WITH next AS (
   SELECT j.id FROM print_jobs j JOIN printers p ON p.id=j."printerId"
   WHERE j.status='PENDING' AND p.active AND p.status='ACTIVE' AND p."printerAgentId"=sqlc.arg(arg_agent_id)::text::uuid
   ORDER BY j."createdAt",j.id LIMIT 1 FOR UPDATE OF j SKIP LOCKED)
   UPDATE print_jobs j SET status='PROCESSING',"processingAt"=CURRENT_TIMESTAMP,attempts=j.attempts+1
   FROM next,printers p WHERE j.id=next.id AND p.id=j."printerId"
   RETURNING j.id::text,j."printerId"::text,j."orderId",j.type,j.status,j.attempts,j.payload,to_jsonb(p),
    (SELECT "createdById" FROM orders WHERE id=j."orderId");

-- name: HasRecordedPrintResult :one
SELECT EXISTS(SELECT 1 FROM print_jobs j JOIN printers p ON p.id=j."printerId"
   WHERE j.id=sqlc.arg(arg_id)::text::uuid AND j.attempts=sqlc.arg(arg_attempt) AND p."printerAgentId"=sqlc.arg(arg_agent)::text::uuid AND j.status=sqlc.arg(arg_status));

-- name: FindRetryablePrebill :one
SELECT "printerId"::text FROM print_jobs WHERE id=sqlc.arg(arg_id)::text::uuid AND type='PREBILL' AND status='FAILED' AND error LIKE 'RETRYABLE: %';

-- name: ListEligibleRetryPrinters :one
SELECT (coalesce(jsonb_agg(jsonb_build_object('id',p.id,'name',p.name) ORDER BY p.name),'[]'::jsonb))::jsonb AS payload FROM printers p JOIN printer_agents a ON a.id=p."printerAgentId" WHERE p.active AND p.status='ACTIVE' AND a.active AND p.purpose='CASHIER' AND p.id<>sqlc.arg(arg_existing)::text::uuid;

-- name: LockRetryPrintJob :one
SELECT j.id::text,j."printerId"::text,j."orderId",j.type,j.status,coalesce(j.error,''),o."createdById"
   FROM print_jobs j LEFT JOIN orders o ON o.id=j."orderId" WHERE j.id=sqlc.arg(arg_job_id)::text::uuid AND j.status='FAILED' FOR UPDATE OF j;

-- name: ResetRetryPrintJob :one
UPDATE print_jobs j SET status='PENDING',error=NULL,"failedAt"=NULL,"processingAt"=NULL,"printerId"=sqlc.arg(arg_printer)::text::uuid WHERE id=sqlc.arg(arg_id)::text::uuid RETURNING (to_jsonb(j))::jsonb AS payload;

-- name: CopyItemModifiers :exec
INSERT INTO order_item_modifiers ("orderItemId","modifierOptionId","groupNameSnapshot","optionNameSnapshot","priceDelta",quantity)
     SELECT sqlc.arg(arg_cancelled_id)::text::uuid,"modifierOptionId","groupNameSnapshot","optionNameSnapshot","priceDelta",quantity FROM order_item_modifiers AS source WHERE source."orderItemId"=sqlc.arg(arg_item_id)::text::uuid;

-- name: CopyItemComboSelections :exec
INSERT INTO order_item_combo_selections ("orderItemId","comboGroupItemId","groupNameSnapshot","productNameSnapshot","additionalPrice")
     SELECT sqlc.arg(arg_cancelled_id)::text::uuid,"comboGroupItemId","groupNameSnapshot","productNameSnapshot","additionalPrice" FROM order_item_combo_selections AS source WHERE source."orderItemId"=sqlc.arg(arg_item_id)::text::uuid;

-- name: DecreaseOrderItemQuantity :exec
UPDATE order_items SET quantity=quantity-sqlc.arg(arg_count),subtotal=("unitPrice"+"modifiersPrice")*(quantity-sqlc.arg(arg_count)),"updatedAt"=CURRENT_TIMESTAMP WHERE id=sqlc.arg(arg_item_id)::text::uuid;

-- name: ReadOrderDetail :one
SELECT (to_jsonb(o)-'createdById'-'closedById'||jsonb_build_object('subtotal',trim_scale(o.subtotal)::text,'discount',trim_scale(o.discount)::text,'total',trim_scale(o.total)::text,
 'createdBy',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=o."createdById"),
 'closedBy',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=o."closedById"),
 'tables',coalesce((SELECT jsonb_agg(jsonb_build_object('id',t.id,'number',t.number,'name',t.name,'joinedAt',ot."joinedAt",'diningArea',jsonb_build_object('id',da.id,'name',da.name)) ORDER BY ot."joinedAt",t.number)
 FROM order_tables ot JOIN "tables" t ON t.id=ot."tableId" JOIN dining_areas da ON da.id=t."diningAreaId" WHERE ot."orderId"=o.id),'[]'::jsonb),
 'items',coalesce((SELECT jsonb_agg(to_jsonb(i)-'orderId'-'createdById'-'cancelledById'||jsonb_build_object(
 'unitPrice',trim_scale(i."unitPrice")::text,'modifiersPrice',trim_scale(i."modifiersPrice")::text,'subtotal',trim_scale(i.subtotal)::text,
 'roundNumber',CASE WHEN i."sentAt" IS NULL THEN NULL ELSE (SELECT count(DISTINCT ri."sentAt") FROM order_items ri WHERE ri."orderId"=o.id AND ri."sentAt"<=i."sentAt") END,
 'createdBy',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=i."createdById"),
 'cancelledBy',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=i."cancelledById"),
 'modifiers',coalesce((SELECT jsonb_agg(to_jsonb(m)-'orderItemId'-'createdAt'||jsonb_build_object('priceDelta',trim_scale(m."priceDelta")::text) ORDER BY m."createdAt",m.id) FROM order_item_modifiers m WHERE m."orderItemId"=i.id),'[]'::jsonb),
 'comboSelections',coalesce((SELECT jsonb_agg(to_jsonb(s)-'orderItemId'-'createdAt'||jsonb_build_object('additionalPrice',trim_scale(s."additionalPrice")::text) ORDER BY s."createdAt",s.id) FROM order_item_combo_selections s WHERE s."orderItemId"=i.id),'[]'::jsonb)
 ) ORDER BY i."createdAt",i.id) FROM order_items i WHERE i."orderId"=o.id),'[]'::jsonb)))::jsonb AS payload FROM orders o WHERE o.id=sqlc.arg(arg_order_id)::text::uuid;

-- name: ReadOrderSummary :one
SELECT (jsonb_build_object('id',o.id,'number',o.number,'status',o.status,'subtotal',trim_scale(o.subtotal)::text,
 'total',trim_scale(o.total)::text,'discount',trim_scale(o.discount)::text,'paid',trim_scale(coalesce((SELECT sum(p.amount) FROM payments p WHERE p."orderId"=o.id AND p.status='COMPLETED'),0))::text,'pending',trim_scale(o.total-coalesce((SELECT sum(p.amount) FROM payments p WHERE p."orderId"=o.id AND p.status='COMPLETED'),0))::text,
 'itemCount',(SELECT count(*) FROM order_items i WHERE i."orderId"=o.id),
 'cancelledItemCount',(SELECT count(*) FROM order_items i WHERE i."orderId"=o.id AND i.status='CANCELLED')))::jsonb AS payload FROM orders o WHERE o.id=sqlc.arg(arg_order_id)::text::uuid;

-- name: ReadOrderCommandJobs :one
SELECT (coalesce((SELECT jsonb_agg(jsonb_build_object('id',j.id,'type',j.type,'status',j.status,'roundNumber',j.payload->'roundNumber') ORDER BY j."createdAt" DESC,j.id DESC)
 FROM print_jobs j WHERE j."orderId"=o.id AND j.type IN ('KITCHEN_COMMAND','BAR_COMMAND')),'[]'::jsonb))::jsonb AS payload FROM orders o WHERE o.id=sqlc.arg(arg_order_id)::text::uuid AND (sqlc.arg(arg_role)<>'WAITER' OR o."createdById"=sqlc.arg(arg_user_id)::text::uuid);

-- name: LockOrderState :one
SELECT type,status,coalesce("createdById"::text,'')::text,number FROM orders WHERE id=sqlc.arg(arg_order_id)::text::uuid FOR UPDATE;

-- name: HasOrderBilling :one
SELECT EXISTS(SELECT 1 FROM bill_parts b WHERE b."orderId"=sqlc.arg(arg_order_id)::text::uuid) OR EXISTS(SELECT 1 FROM payments p WHERE p."orderId"=sqlc.arg(arg_order_id)::text::uuid AND p.status='COMPLETED');

-- name: RefreshOrderTotals :execresult
UPDATE orders o SET subtotal=s.amount,total=greatest(0,s.amount-o.discount),"updatedAt"=CURRENT_TIMESTAMP
 FROM (SELECT coalesce(sum(subtotal),0) AS amount FROM order_items i WHERE i."orderId"=sqlc.arg(arg_order_id)::text::uuid AND i.status<>'CANCELLED') s WHERE o.id=sqlc.arg(arg_order_id)::text::uuid;

-- name: ReadOrderPayments :one
SELECT (jsonb_build_object('items',
 coalesce((SELECT jsonb_agg(to_jsonb(p)-'paymentMethodId'-'userId'||jsonb_build_object(
 'orderNumber',o.number,'orderStatus',o.status,'amount',trim_scale(p.amount)::text,
 'receivedAmount',trim_scale(p."receivedAmount")::text,'changeAmount',trim_scale(p."changeAmount")::text,
 'pendingAfter',trim_scale(p."pendingAfter")::text,
 'paymentMethod',jsonb_build_object('id',m.id,'code',m.code,'name',m.name),
 'user',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=p."userId"),
 'cashMovement',(SELECT to_jsonb(cm)-'paymentId'-'userId'-'createdAt'||jsonb_build_object('amount',trim_scale(cm.amount)::text)
 FROM cash_movements cm WHERE cm."paymentId"=p.id)) ORDER BY p."paidAt" DESC,p.id) FROM payments p JOIN payment_methods m ON m.id=p."paymentMethodId" JOIN orders o ON o.id=p."orderId" WHERE p."orderId"=ord.id),'[]'::jsonb),
 'summary',jsonb_build_object('orderTotal',trim_scale(ord.total)::text,'paid',trim_scale(s.paid)::text,'pending',trim_scale(ord.total-s.paid)::text)))::jsonb AS payload FROM orders ord CROSS JOIN LATERAL(SELECT coalesce(sum(amount),0) AS paid FROM payments WHERE "orderId"=ord.id AND status='COMPLETED') s WHERE ord.id=sqlc.arg(arg_order_id)::text::uuid;

-- name: ReadPaymentDetail :one
SELECT (to_jsonb(p)-'paymentMethodId'-'userId'||jsonb_build_object(
 'orderNumber',o.number,'orderStatus',o.status,'amount',trim_scale(p.amount)::text,
 'receivedAmount',trim_scale(p."receivedAmount")::text,'changeAmount',trim_scale(p."changeAmount")::text,
 'pendingAfter',trim_scale(p."pendingAfter")::text,
 'paymentMethod',jsonb_build_object('id',m.id,'code',m.code,'name',m.name),
 'user',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=p."userId"),
 'cashMovement',(SELECT to_jsonb(cm)-'paymentId'-'userId'-'createdAt'||jsonb_build_object('amount',trim_scale(cm.amount)::text)
 FROM cash_movements cm WHERE cm."paymentId"=p.id)))::jsonb AS payload FROM payments p JOIN payment_methods m ON m.id=p."paymentMethodId" JOIN orders o ON o.id=p."orderId" WHERE p.id=sqlc.arg(arg_payment_id)::text::uuid;

-- name: ReadPrinterAgents :one
SELECT (coalesce(jsonb_agg(jsonb_build_object('id',a.id,'name',a.name,'active',a.active,'lastSeenAt',a."lastSeenAt",'createdAt',a."createdAt",'updatedAt',a."updatedAt")||jsonb_build_object('online',a.active AND a."lastSeenAt" IS NOT NULL AND a."lastSeenAt">CURRENT_TIMESTAMP-interval '30 seconds') ORDER BY a.name,a.id),'[]'::jsonb))::jsonb AS payload FROM printer_agents a;

-- name: ReadPrinters :one
SELECT (coalesce(jsonb_agg(to_jsonb(p) ORDER BY p.name,p.id),'[]'::jsonb))::jsonb AS payload FROM printers p WHERE (sqlc.arg(arg_purpose)='' OR p.purpose::text=sqlc.arg(arg_purpose)) AND (NULLIF(sqlc.arg(arg_agent_id),'') IS NULL OR p."printerAgentId"=NULLIF(sqlc.arg(arg_agent_id),'')::uuid);

-- name: FindEligiblePrinter :one
SELECT p.id::text FROM printers p JOIN printer_agents a ON a.id=p."printerAgentId" WHERE p.active AND p.status='ACTIVE' AND a.active AND (NULLIF(sqlc.arg(arg_printer_id),'') IS NULL OR p.id=NULLIF(sqlc.arg(arg_printer_id),'')::uuid) AND (sqlc.arg(arg_purpose)='' OR p.purpose::text=sqlc.arg(arg_purpose)) ORDER BY p.purpose,p.id LIMIT 1;

-- name: ReadPrintJob :one
SELECT (to_jsonb(j)||jsonb_build_object('printer',jsonb_build_object('name',p.name),
 'order',(SELECT jsonb_build_object('number',o.number,'type',o.type,
 'tables',coalesce((SELECT jsonb_agg(jsonb_build_object('table',jsonb_build_object('name',t.name,'number',t.number))) FROM order_tables l JOIN "tables" t ON t.id=l."tableId" WHERE l."orderId"=o.id),'[]'::jsonb)) FROM orders o WHERE o.id=j."orderId")))::jsonb AS payload FROM print_jobs j JOIN printers p ON p.id=j."printerId" WHERE j.id=sqlc.arg(arg_job_id)::text::uuid;

-- name: ListBillPartLines :many
SELECT "orderItemId"::text AS item_id,quantity,amount::text AS amount FROM bill_part_items WHERE "billPartId"=sqlc.arg(arg_part_id)::text::uuid;

-- name: ListSelectedModifiers :many
SELECT mo.id::text AS id,g.name AS group_name,mo.name AS option_name,mo."priceDelta"::text AS price,(mo.active AND mo.available AND g.active)::boolean AS available
 FROM modifier_options mo JOIN modifier_groups g ON g.id=mo."modifierGroupId" JOIN product_modifier_groups link ON link."modifierGroupId"=g.id
 WHERE link."productId"=sqlc.arg(arg_product_id)::text::uuid AND mo.id=ANY(sqlc.arg(arg_option_i_ds)::text[]::uuid[]) ORDER BY link."sortOrder",mo."sortOrder",mo.id;

-- name: ListProductComboGroups :many
SELECT id::text AS id,name,"minSelections","maxSelections" FROM combo_groups WHERE "comboProductId"=sqlc.arg(arg_product_id)::text::uuid ORDER BY "sortOrder",id;

-- name: ListSelectedComboItems :many
SELECT ci.id::text AS id,ci."productNameSnapshot" AS product,ci."additionalPrice"::text AS price,(ci.active AND p.active AND p.available)::boolean AS available
   FROM combo_group_items ci JOIN products p ON p.id=ci."productId" WHERE ci."comboGroupId"=sqlc.arg(arg_group_id)::text::uuid AND ci.id=ANY(sqlc.arg(arg_option_i_ds)::text[]::uuid[]) ORDER BY ci."sortOrder",ci.id;

-- name: OccupyOrderTables :many
UPDATE "tables" t SET status='OCCUPIED',"updatedAt"=CURRENT_TIMESTAMP FROM order_tables l
  WHERE l."orderId"=sqlc.arg(arg_order_id)::text::uuid AND l."tableId"=t.id RETURNING t.id::text;

-- name: ListSelectedComboAreas :many
SELECT ci.id::text AS id,coalesce(pa.code,ca.code,'NONE')::text AS area
  FROM order_item_combo_selections os JOIN order_items i ON i.id=os."orderItemId" JOIN combo_group_items ci ON ci.id=os."comboGroupItemId"
  JOIN products p ON p.id=ci."productId" JOIN categories c ON c.id=p."categoryId"
  LEFT JOIN production_areas pa ON pa.id=p."productionAreaId" LEFT JOIN production_areas ca ON ca.id=c."productionAreaId"
  WHERE i."orderId"=sqlc.arg(arg_order_id)::text::uuid AND i."sentAt"=sqlc.arg(arg_sent_at);

-- name: LockJobsForItem :many
SELECT j.id::text AS id,j.payload FROM print_jobs j JOIN print_job_items link ON link."printJobId"=j.id
  WHERE link."orderItemId"=sqlc.arg(arg_item_id)::text::uuid AND j.type IN ('KITCHEN_COMMAND','BAR_COMMAND') AND (j.status='PENDING' OR j.status='FAILED' AND j.error LIKE 'RETRYABLE: %')
  FOR UPDATE OF j;

-- name: LockTablesForOrder :many
SELECT t.active,t.status FROM "tables" t WHERE t.id=ANY(sqlc.arg(arg_table_i_ds)::text[]::uuid[]) ORDER BY t.id FOR UPDATE;

-- name: CancelOrderCommandJobs :many
UPDATE print_jobs SET status='CANCELLED' WHERE "orderId"=sqlc.arg(arg_order_id)::text::uuid AND type IN ('KITCHEN_COMMAND','BAR_COMMAND') AND (status='PENDING' OR status='FAILED' AND error LIKE 'RETRYABLE: %') RETURNING id::text AS id,"printerId"::text AS printer_id,type,status;

-- name: ReleaseOccupiedTables :many
UPDATE "tables" t SET status='AVAILABLE',"updatedAt"=CURRENT_TIMESTAMP
 FROM order_tables ot WHERE ot."orderId"=sqlc.arg(arg_order_id)::text::uuid AND ot."tableId"=t.id AND t.active RETURNING t.id::text;

-- name: LockTablesForPaymentCancellation :many
SELECT t.id::text AS id,(t.active AND t.status<>'DISABLED')::boolean AS available FROM "tables" t JOIN order_tables l ON l."tableId"=t.id
    WHERE l."orderId"=sqlc.arg(arg_order_id)::text::uuid ORDER BY t.id FOR UPDATE OF t;

-- name: ListCommandEvents :many
SELECT j.id::text AS id,j."printerId"::text AS printer_id,j.type,j.status
		FROM print_jobs j JOIN print_job_items l ON l."printJobId"=j.id
		WHERE j."orderId"=sqlc.arg(arg_order_id)::text::uuid AND l."orderItemId"=sqlc.arg(arg_item_id)::text::uuid AND j.type IN ('KITCHEN_COMMAND','BAR_COMMAND');

-- name: ReadPaymentMethod :one
SELECT code,active FROM payment_methods WHERE id=sqlc.arg(method_id)::text::uuid;

-- name: InsertOrder :one
INSERT INTO orders (number,type,"customerName","customerPhone",notes,"createdById")
SELECT coalesce(max(number),0)+1,sqlc.arg(kind)::"OrderType",sqlc.narg(customer_name)::text,
 sqlc.narg(customer_phone)::text,sqlc.narg(order_notes)::text,sqlc.arg(actor_id)::text::uuid FROM orders RETURNING id::text;

-- name: CancelAllOrderItems :execresult
UPDATE order_items SET status='CANCELLED',"cancelledAt"=CURRENT_TIMESTAMP,
 "cancelledById"=sqlc.arg(actor_id)::text::uuid,"cancellationReason"=sqlc.narg(reason)::text,"updatedAt"=CURRENT_TIMESTAMP
WHERE "orderId"=sqlc.arg(order_id)::text::uuid AND status<>'CANCELLED';

-- name: UpdateItemQuantity :execresult
UPDATE order_items SET quantity=sqlc.arg(item_quantity)::integer,notes=sqlc.narg(item_notes)::text,
 subtotal=("unitPrice"+"modifiersPrice")*sqlc.arg(item_quantity)::integer,"updatedAt"=CURRENT_TIMESTAMP
WHERE id=sqlc.arg(item_id)::text::uuid;

-- name: MarkOrderSent :execresult
UPDATE orders SET status='SENT',"sentAt"=coalesce("sentAt",sqlc.arg(sent_at)::timestamp),
 notes=coalesce(sqlc.narg(order_notes)::text,notes),"updatedAt"=CURRENT_TIMESTAMP
WHERE id=sqlc.arg(order_id)::text::uuid;

-- name: InsertCommandJob :one
INSERT INTO print_jobs ("documentKey","printerId","orderId",type,payload)
VALUES (sqlc.arg(document_key),sqlc.arg(printer_id)::text::uuid,sqlc.arg(order_id)::text::uuid,sqlc.arg(kind),sqlc.arg(job_payload)::jsonb)
RETURNING id::text;

-- name: WriteCommandPayload :execresult
UPDATE print_jobs SET payload=sqlc.arg(job_payload)::jsonb WHERE id=sqlc.arg(job_id)::text::uuid;

-- name: ReadCommandPayload :one
SELECT payload FROM print_jobs WHERE id=sqlc.arg(job_id)::text::uuid;

-- name: InsertPrintJob :one
INSERT INTO print_jobs AS j (id,"documentKey","printerId","orderId",type,payload)
VALUES (sqlc.arg(job_id)::text::uuid,NULLIF(sqlc.arg(document_key)::text,''),sqlc.arg(printer_id)::text::uuid,
 NULLIF(sqlc.arg(order_id)::text,'')::uuid,sqlc.arg(kind),sqlc.arg(job_payload)::jsonb)
RETURNING to_jsonb(j)::jsonb AS payload;

-- name: UpdatePrintJobResult :one
UPDATE print_jobs j SET status=sqlc.arg(result)::"PrintJobStatus",
 "printedAt"=CASE WHEN sqlc.arg(result)::"PrintJobStatus"='PRINTED' THEN CURRENT_TIMESTAMP END,
 "failedAt"=CASE WHEN sqlc.arg(result)::"PrintJobStatus"='FAILED' THEN CURRENT_TIMESTAMP END,error=sqlc.narg(failure)::text
FROM printers p WHERE j.id=sqlc.arg(job_id)::text::uuid AND j.attempts=sqlc.arg(attempt)::bigint::integer
 AND p.id=j."printerId" AND p."printerAgentId"=sqlc.arg(agent_id)::text::uuid AND j.status='PROCESSING'
RETURNING j.id::text AS id,j."printerId"::text AS printer_id,j."orderId",j.type,j.status,
 (SELECT o."createdById" FROM orders o WHERE o.id=j."orderId") AS owner_id;

-- name: ReadPrintedReceipt :one
SELECT o.id::text AS order_id,j.type,coalesce(j."documentKey",'')::text AS document_key,o.status,j.payload
FROM print_jobs j JOIN orders o ON o.id=j."orderId"
WHERE j.id=sqlc.arg(job_id)::text::uuid AND j.status='PRINTED' AND j.type IN ('CUSTOMER_TICKET','PART_TICKET');

-- name: InsertPayment :one
INSERT INTO payments ("orderId","paymentMethodId",amount,"receivedAmount","changeAmount",reference,notes,"userId","billPartId","pendingAfter","cashSessionId")
VALUES (sqlc.arg(order_id)::text::uuid,sqlc.arg(method_id)::text::uuid,sqlc.arg(amount)::text::numeric,
 sqlc.narg(received)::text::numeric,sqlc.narg(change_amount)::text::numeric,sqlc.narg(reference)::text,sqlc.narg(payment_notes)::text,
 sqlc.arg(actor_id)::text::uuid,NULLIF(sqlc.arg(part_id)::text,'')::uuid,sqlc.arg(pending)::text::numeric,sqlc.arg(session_id)::text::uuid)
RETURNING id::text;

-- name: ListDocumentPayments :many
SELECT p.id::text AS id,m.name AS method,p.amount::text AS amount,
 coalesce(nullif(concat_ws(' ',u."firstName",u."lastName"),''),u.username,'')::text AS person,
 coalesce(p."receivedAmount"::text,'')::text AS received,coalesce(p."changeAmount"::text,'')::text AS change_amount,
 p.reference,b.name AS part_name,p."paidAt"
FROM payments p JOIN payment_methods m ON m.id=p."paymentMethodId"
 LEFT JOIN users u ON u.id=p."userId" LEFT JOIN bill_parts b ON b.id=p."billPartId"
WHERE p."orderId"=sqlc.arg(order_id)::text::uuid AND p.status='COMPLETED'
 AND (sqlc.arg(part_id)::text='' OR p."billPartId"=NULLIF(sqlc.arg(part_id)::text,'')::uuid)
ORDER BY p."paidAt",p.id;

-- name: ReadPaymentRemainder :one
SELECT coalesce("pendingAfter"::text,'')::text FROM payments WHERE id=sqlc.arg(payment_id)::text::uuid;
