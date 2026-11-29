-- name: DatabaseHealth :one
SELECT true AS healthy;

-- name: PurgeExpiredTokens :exec
DELETE FROM refresh_tokens WHERE "expiresAt" <= CURRENT_TIMESTAMP;

-- name: CreateRefreshToken :exec
INSERT INTO refresh_tokens ("userId", "tokenHash", "expiresAt") VALUES ($1, $2, $3);

-- name: ConsumeRefreshToken :one
DELETE FROM refresh_tokens WHERE "tokenHash" = $1 RETURNING "userId";
