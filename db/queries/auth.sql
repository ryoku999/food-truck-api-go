-- name: DatabaseHealth :one
SELECT true AS healthy;

-- name: PurgeExpiredTokens :exec
DELETE FROM refresh_tokens WHERE "expiresAt" <= CURRENT_TIMESTAMP;

-- name: CreateRefreshToken :exec
INSERT INTO refresh_tokens ("userId", "tokenHash", "expiresAt") VALUES ($1, $2, $3);

-- name: ConsumeRefreshToken :one
DELETE FROM refresh_tokens WHERE "tokenHash" = $1 RETURNING "userId";

-- name: FindSessionUser :one
SELECT id::text AS id, username, dni, "firstName", "lastName", "userRole", status FROM users WHERE id = $1;

-- name: FindLoginUser :one
SELECT id::text AS id, username, dni, "firstName", "lastName", "userRole", status, password FROM users WHERE username = $1;

-- name: LockRefreshToken :one
SELECT "userId", "expiresAt" FROM refresh_tokens WHERE "tokenHash" = $1 FOR UPDATE;
