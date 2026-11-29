package files

import (
	"context"
	"errors"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/postgres/sqlc"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func readFileLocation(ctx context.Context, q postgres.Querier, id string, bucket *string, key *string) error {
	row, err := db.New(q).ReadFileLocation(ctx, id)
	if err != nil {
		return err
	}
	*bucket = row.Bucket
	*key = row.ObjectKey
	return nil
}

func lockFileLocation(ctx context.Context, q postgres.Querier, id string, bucket *string, key *string) error {
	row, err := db.New(q).LockFileLocation(ctx, id)
	if err != nil {
		return err
	}
	*bucket = row.Bucket
	*key = row.ObjectKey
	return nil
}

func isFileLinked(ctx context.Context, q postgres.Querier, fileID string, linked *bool) error {
	row, err := db.New(q).IsFileLinked(ctx, fileID)
	if err != nil {
		return err
	}
	*linked = row.Bool
	return nil
}

func deleteFileMetadata(ctx context.Context, q postgres.Querier, id string) (pgconn.CommandTag, error) {
	return db.New(q).DeleteFileMetadata(ctx, id)
}

func lockFileKind(ctx context.Context, q postgres.Querier, id string, found *string) error {
	row, err := db.New(q).LockFileKind(ctx, id)
	if err != nil {
		return err
	}
	*found = string(row)
	return nil
}

func insertFileMetadata(ctx context.Context, q postgres.Querier, kind string, filename string, key string, bucket string, mime string, size int) (any, error) {
	return postgres.JSONResult(db.New(q).InsertFileMetadata(ctx, db.InsertFileMetadataParams{ArgKind: db.FileType(kind), ArgFilename: filename, ArgKey: key, ArgBucket: bucket, ArgMime: pgtype.Text{String: mime, Valid: true}, ArgSize: pgtype.Int4{Int32: int32(size), Valid: true}}))
}

func readFileMetadata(ctx context.Context, q postgres.Querier, id string) (any, error) {
	return postgres.JSONResult(db.New(q).ReadFileMetadata(ctx, id))
}

const publicFile = `to_jsonb(f)-'bucket'-'objectKey'`

func Require(ctx context.Context, q postgres.Querier, id, kind string) error {
	var found string
	err := lockFileKind(ctx, q, id, &found)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperror.Missing("Archivo no encontrado")
	}
	if err == nil && found != kind {
		return apperror.Bad("El tipo de archivo no es valido para este recurso")
	}
	return err
}

func (a *Service) findFile(ctx context.Context, id string) (any, error) {
	return readFileMetadata(ctx, a.pool, id)
}
