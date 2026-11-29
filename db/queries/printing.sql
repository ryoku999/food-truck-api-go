-- name: TouchActivePrinterAgent :one
UPDATE printer_agents SET "lastSeenAt" = CURRENT_TIMESTAMP, "updatedAt" = CURRENT_TIMESTAMP
WHERE "tokenHash" = $1 AND active RETURNING id::text;
