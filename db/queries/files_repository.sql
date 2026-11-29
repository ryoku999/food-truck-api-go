-- name: ReadFileLocation :one
SELECT bucket,"objectKey" FROM files WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: LockFileLocation :one
SELECT bucket,"objectKey" FROM files WHERE id=sqlc.arg(arg_id)::text::uuid FOR UPDATE;

-- name: IsFileLinked :one
SELECT EXISTS(SELECT 1 FROM businesses WHERE "logoFileId"=sqlc.arg(arg_file_id)::text::uuid)
   OR EXISTS(SELECT 1 FROM product_images WHERE "fileId"=sqlc.arg(arg_file_id)::text::uuid)
   OR EXISTS(SELECT 1 FROM category_images WHERE "fileId"=sqlc.arg(arg_file_id)::text::uuid);

-- name: DeleteFileMetadata :execresult
DELETE FROM files WHERE id=sqlc.arg(arg_id)::text::uuid;

-- name: LockFileKind :one
SELECT type FROM files WHERE id=sqlc.arg(arg_id)::text::uuid FOR KEY SHARE;

-- name: InsertFileMetadata :one
INSERT INTO files AS f (type,"originalName","objectKey",bucket,"mimeType",size) VALUES (sqlc.arg(arg_kind),sqlc.arg(arg_filename),sqlc.arg(arg_key),sqlc.arg(arg_bucket),sqlc.arg(arg_mime),sqlc.arg(arg_size)) RETURNING (to_jsonb(f)-'bucket'-'objectKey')::jsonb AS payload;

-- name: ReadFileMetadata :one
SELECT (to_jsonb(f)-'bucket'-'objectKey')::jsonb AS payload FROM files f WHERE id=sqlc.arg(arg_id)::text::uuid;
