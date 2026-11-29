-- name: RecordAudit :exec
INSERT INTO audit_logs (action, entity, "entityId", "userId", description)
VALUES ($1, $2, NULLIF(sqlc.arg(entity_id)::text, ''), NULLIF(sqlc.arg(actor_id)::text, '')::uuid, NULLIF(sqlc.arg(details)::text, ''));
