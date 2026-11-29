-- name: ReadAuditPage :one
WITH matching AS (
 SELECT l.id,l."createdAt",to_jsonb(l)-'oldData'-'newData'-'ipAddress'-'userAgent'||jsonb_build_object('user',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=l."userId")) AS log
 FROM audit_logs l WHERE (sqlc.arg(arg_action)='' OR l.action::text=sqlc.arg(arg_action)) AND (sqlc.arg(arg_user_id)='' OR l."userId"=nullif(sqlc.arg(arg_user_id),'')::uuid)
 AND (sqlc.arg(arg_entity)='' OR l.entity=sqlc.arg(arg_entity)) AND (sqlc.arg(arg_entity_id)='' OR l."entityId"=sqlc.arg(arg_entity_id))
 AND (sqlc.narg(arg_from)::timestamp IS NULL OR l."createdAt">=sqlc.narg(arg_from)) AND (sqlc.narg(arg_to)::timestamp IS NULL OR l."createdAt"<sqlc.narg(arg_to))
 ), page AS (SELECT * FROM matching ORDER BY "createdAt" DESC,id DESC LIMIT sqlc.arg(arg_limit) OFFSET sqlc.arg(arg_offset))
 SELECT (jsonb_build_object('items',coalesce((SELECT jsonb_agg(log ORDER BY "createdAt" DESC,id DESC) FROM page),'[]'::jsonb),
 'total',(SELECT count(*) FROM matching),'limit',sqlc.arg(arg_limit)::int,'offset',sqlc.arg(arg_offset)::int))::jsonb AS payload;

-- name: ReadAuditEntry :one
SELECT (to_jsonb(l)||jsonb_build_object('user',(SELECT jsonb_build_object('id',u.id,'username',u.username) FROM users u WHERE u.id=l."userId")))::jsonb AS payload FROM audit_logs l WHERE l.id=sqlc.arg(arg_id)::text::uuid;
