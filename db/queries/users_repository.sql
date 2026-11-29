-- name: IsLastActiveAdmin :one
SELECT EXISTS(SELECT 1 FROM users u WHERE u.id=sqlc.arg(arg_id)::text::uuid AND u."userRole"='ADMIN' AND u.status='ACTIVE') AND NOT EXISTS(SELECT 1 FROM users other WHERE other.id<>sqlc.arg(arg_id)::text::uuid AND other."userRole"='ADMIN' AND other.status='ACTIVE');

-- name: RevokeUserRefreshTokens :execresult
DELETE FROM refresh_tokens WHERE "userId"=sqlc.arg(arg_id)::text::uuid;

-- name: ReadPublicUser :one
SELECT (to_jsonb(u)-'password')::jsonb AS payload FROM users u WHERE id=sqlc.arg(arg_saved)::text::uuid;
