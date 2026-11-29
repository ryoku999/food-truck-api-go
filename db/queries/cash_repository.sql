-- name: ReadCashRegisters :one
SELECT (coalesce(jsonb_agg(to_jsonb(r)||jsonb_build_object('sessionCount',(SELECT count(*) FROM cash_register_sessions WHERE "cashRegisterId"=r.id),
 'currentSession',(SELECT jsonb_build_object('id',s.id,'openedAt',s."openedAt",'openedBy',jsonb_build_object('id',u.id,'username',u.username)) FROM cash_register_sessions s
 JOIN users u ON u.id=s."openedById" WHERE s."cashRegisterId"=r.id AND s.status='OPEN' ORDER BY s."openedAt" DESC LIMIT 1)) ORDER BY r.name,r.id),'[]'::jsonb))::jsonb AS payload FROM cash_registers r WHERE (sqlc.narg(arg_active)::boolean IS NULL OR r.active=sqlc.narg(arg_active)) AND (sqlc.arg(arg_search)='' OR strpos(lower(r.name),lower(sqlc.arg(arg_search)))>0);

-- name: LockCashRegister :one
SELECT id::text FROM cash_registers WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: HasOpenCashRegisterSession :one
SELECT EXISTS(SELECT 1 FROM cash_register_sessions WHERE "cashRegisterId"=sqlc.arg(arg_id)::text::uuid AND status='OPEN');

-- name: ReadCashRegister :one
SELECT (to_jsonb(r)||jsonb_build_object('sessionCount',(SELECT count(*) FROM cash_register_sessions WHERE "cashRegisterId"=r.id),
 'currentSession',(SELECT jsonb_build_object('id',s.id,'openedAt',s."openedAt",'openedBy',jsonb_build_object('id',u.id,'username',u.username)) FROM cash_register_sessions s
 JOIN users u ON u.id=s."openedById" WHERE s."cashRegisterId"=r.id AND s.status='OPEN' ORDER BY s."openedAt" DESC LIMIT 1)))::jsonb AS payload FROM cash_registers r WHERE r.id=sqlc.arg(arg_saved)::text::uuid;

-- name: ReadCashSession :one
SELECT (to_jsonb(s)-'openedById'-'closedById'||jsonb_build_object(
 'cashRegister',jsonb_build_object('id',r.id,'name',r.name,'active',r.active),
 'openingAmount',trim_scale(s."openingAmount")::text,'expectedAmount',trim_scale(s."expectedAmount")::text,
 'actualAmount',trim_scale(s."actualAmount")::text,'difference',trim_scale(s.difference)::text,
 'openedBy',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=s."openedById"),
 'closedBy',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=s."closedById"),
 'liveExpectedAmount',trim_scale(s."openingAmount"+coalesce((SELECT sum(CASE WHEN cm.type IN ('EXPENSE','WITHDRAWAL') THEN -cm.amount ELSE cm.amount END)
 FROM cash_movements cm WHERE cm."cashSessionId"=s.id AND cm.type<>'OPENING'),0))::text,'collections',(SELECT jsonb_build_object(
 'total',coalesce(sum(p.amount) FILTER(WHERE p.status='COMPLETED'),0)::numeric(14,2)::text,
 'cash',coalesce(sum(p.amount) FILTER(WHERE p.status='COMPLETED' AND EXISTS(SELECT 1 FROM cash_movements m WHERE m."paymentId"=p.id)),0)::numeric(14,2)::text,
 'nonCash',coalesce(sum(p.amount) FILTER(WHERE p.status='COMPLETED' AND NOT EXISTS(SELECT 1 FROM cash_movements m WHERE m."paymentId"=p.id)),0)::numeric(14,2)::text,
 'cancelled',coalesce(sum(p.amount) FILTER(WHERE p.status='CANCELLED'),0)::numeric(14,2)::text,
 'refunded',coalesce(sum(p.amount) FILTER(WHERE p.status='REFUNDED'),0)::numeric(14,2)::text,
 'methods',coalesce((SELECT jsonb_agg(to_jsonb(methods) ORDER BY code) FROM (
  SELECT m.id,m.code,m.name,count(*) FILTER(WHERE p2.status='COMPLETED') AS count,
   coalesce(sum(p2.amount) FILTER(WHERE p2.status='COMPLETED'),0)::numeric(14,2)::text AS amount,
   coalesce(sum(p2.amount) FILTER(WHERE p2.status='CANCELLED'),0)::numeric(14,2)::text AS cancelled,
   coalesce(sum(p2.amount) FILTER(WHERE p2.status='REFUNDED'),0)::numeric(14,2)::text AS refunded
  FROM payments p2 JOIN payment_methods m ON m.id=p2."paymentMethodId" WHERE p2."cashSessionId"=s.id GROUP BY m.id
 ) methods),'[]'::jsonb))
 FROM payments p WHERE p."cashSessionId"=s.id),
 'summary',(SELECT jsonb_object_agg(k,trim_scale(coalesce((SELECT sum(cm.amount) FROM cash_movements cm WHERE cm."cashSessionId"=s.id AND cm.type=k),0))::text)
 FROM unnest(enum_range(NULL::"CashMovementType")) k),
 'movements',coalesce((SELECT jsonb_agg(to_jsonb(cm)-'userId'||jsonb_build_object('amount',trim_scale(cm.amount)::text,
 'user',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=cm."userId")) ORDER BY cm."createdAt" DESC,cm.id) FROM cash_movements cm WHERE cm."cashSessionId"=s.id),'[]'::jsonb)))::jsonb AS payload FROM cash_register_sessions s JOIN cash_registers r ON r.id=s."cashRegisterId" WHERE s.id=sqlc.arg(arg_id)::text::uuid;

-- name: FindOpenCashSession :one
SELECT (to_jsonb(s)-'openedById'-'closedById'||jsonb_build_object(
 'cashRegister',jsonb_build_object('id',r.id,'name',r.name,'active',r.active),
 'openingAmount',trim_scale(s."openingAmount")::text,'expectedAmount',trim_scale(s."expectedAmount")::text,
 'actualAmount',trim_scale(s."actualAmount")::text,'difference',trim_scale(s.difference)::text,
 'openedBy',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=s."openedById"),
 'closedBy',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=s."closedById"),
 'liveExpectedAmount',trim_scale(s."openingAmount"+coalesce((SELECT sum(CASE WHEN cm.type IN ('EXPENSE','WITHDRAWAL') THEN -cm.amount ELSE cm.amount END)
 FROM cash_movements cm WHERE cm."cashSessionId"=s.id AND cm.type<>'OPENING'),0))::text,'collections',(SELECT jsonb_build_object(
 'total',coalesce(sum(p.amount) FILTER(WHERE p.status='COMPLETED'),0)::numeric(14,2)::text,
 'cash',coalesce(sum(p.amount) FILTER(WHERE p.status='COMPLETED' AND EXISTS(SELECT 1 FROM cash_movements m WHERE m."paymentId"=p.id)),0)::numeric(14,2)::text,
 'nonCash',coalesce(sum(p.amount) FILTER(WHERE p.status='COMPLETED' AND NOT EXISTS(SELECT 1 FROM cash_movements m WHERE m."paymentId"=p.id)),0)::numeric(14,2)::text,
 'cancelled',coalesce(sum(p.amount) FILTER(WHERE p.status='CANCELLED'),0)::numeric(14,2)::text,
 'refunded',coalesce(sum(p.amount) FILTER(WHERE p.status='REFUNDED'),0)::numeric(14,2)::text,
 'methods',coalesce((SELECT jsonb_agg(to_jsonb(methods) ORDER BY code) FROM (
  SELECT m.id,m.code,m.name,count(*) FILTER(WHERE p2.status='COMPLETED') AS count,
   coalesce(sum(p2.amount) FILTER(WHERE p2.status='COMPLETED'),0)::numeric(14,2)::text AS amount,
   coalesce(sum(p2.amount) FILTER(WHERE p2.status='CANCELLED'),0)::numeric(14,2)::text AS cancelled,
   coalesce(sum(p2.amount) FILTER(WHERE p2.status='REFUNDED'),0)::numeric(14,2)::text AS refunded
  FROM payments p2 JOIN payment_methods m ON m.id=p2."paymentMethodId" WHERE p2."cashSessionId"=s.id GROUP BY m.id
 ) methods),'[]'::jsonb))
 FROM payments p WHERE p."cashSessionId"=s.id),
 'summary',(SELECT jsonb_object_agg(k,trim_scale(coalesce((SELECT sum(cm.amount) FROM cash_movements cm WHERE cm."cashSessionId"=s.id AND cm.type=k),0))::text)
 FROM unnest(enum_range(NULL::"CashMovementType")) k),
 'movements',coalesce((SELECT jsonb_agg(to_jsonb(cm)-'userId'||jsonb_build_object('amount',trim_scale(cm.amount)::text,
 'user',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=cm."userId")) ORDER BY cm."createdAt" DESC,cm.id) FROM cash_movements cm WHERE cm."cashSessionId"=s.id),'[]'::jsonb)))::jsonb AS payload FROM cash_register_sessions s JOIN cash_registers r ON r.id=s."cashRegisterId" WHERE s."cashRegisterId"=sqlc.arg(arg_id)::text::uuid AND s.status='OPEN' ORDER BY s."openedAt" DESC LIMIT 1;

-- name: LockCashSessionStatus :one
SELECT status FROM cash_register_sessions WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: LockCashRegisterDetails :one
SELECT name,active FROM cash_registers WHERE id=sqlc.arg(arg_register)::text::uuid FOR UPDATE;

-- name: InsertOpeningMovement :execresult
INSERT INTO cash_movements ("cashSessionId",type,amount,description,"userId") VALUES (sqlc.arg(arg_session)::text::uuid,'OPENING',sqlc.arg(arg_amount)::text::numeric,'Fondo inicial',sqlc.arg(arg_actor)::text::uuid);

-- name: InsertCashMovement :one
INSERT INTO cash_movements ("cashSessionId",type,amount,description,"userId") VALUES (sqlc.arg(arg_session_id)::text::uuid,sqlc.arg(arg_kind),sqlc.arg(arg_amount)::text::numeric,sqlc.arg(arg_description),sqlc.arg(arg_actor_id)::text::uuid) RETURNING id::text;

-- name: ReadCashMovement :one
SELECT (to_jsonb(cm)-'userId'||jsonb_build_object('amount',trim_scale(cm.amount)::text,
 'user',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=cm."userId")))::jsonb AS payload FROM cash_movements cm WHERE cm.id=sqlc.arg(arg_movement)::text::uuid;

-- name: ReadCashClosingBalance :one
SELECT (s."openingAmount"+coalesce((SELECT sum(CASE WHEN cm.type IN ('EXPENSE','WITHDRAWAL') THEN -cm.amount ELSE cm.amount END)
 FROM cash_movements cm WHERE cm."cashSessionId"=s.id AND cm.type<>'OPENING'),0))::text,r.name FROM cash_register_sessions s JOIN cash_registers r ON r.id=s."cashRegisterId" WHERE s.id=sqlc.arg(arg_id)::text::uuid;

-- name: InsertCashSession :one
INSERT INTO cash_register_sessions ("cashRegisterId","openingAmount","openedById",notes)
VALUES (sqlc.arg(register_id)::text::uuid,sqlc.arg(amount)::text::numeric,sqlc.arg(actor_id)::text::uuid,sqlc.narg(session_notes)) RETURNING id::text;

-- name: MarkCashSessionClosed :execresult
UPDATE cash_register_sessions SET status='CLOSED',"expectedAmount"=sqlc.arg(expected)::text::numeric,
 "actualAmount"=sqlc.arg(actual)::text::numeric,difference=sqlc.arg(diff)::text::numeric,
 "closedById"=sqlc.arg(actor_id)::text::uuid,"closedAt"=CURRENT_TIMESTAMP,"updatedAt"=CURRENT_TIMESTAMP,
 notes=coalesce(sqlc.narg(session_notes)::text,notes) WHERE id=sqlc.arg(session_id)::text::uuid;
