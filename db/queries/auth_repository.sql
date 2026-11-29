-- name: LockAdminUsers :execresult
LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE;

-- name: InsertInitialAdmin :one
INSERT INTO users (username,dni,password,"firstName","userRole")
  SELECT sqlc.arg(arg_username),sqlc.arg(arg_dni),sqlc.arg(arg_password_hash),NULLIF(sqlc.arg(arg_first_name),''),'ADMIN' WHERE NOT EXISTS
    (SELECT 1 FROM users WHERE "userRole"='ADMIN' AND status='ACTIVE') RETURNING id::text;
