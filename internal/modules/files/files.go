package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"time"

	"food-truck-api-go/internal/apperror"
	"food-truck-api-go/internal/postgres"
	"food-truck-api-go/internal/shared"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func (a *Service) presign(ctx context.Context, q postgres.Querier, id string) (string, error) {
	var bucket, key string
	if err := readFileLocation(ctx, q, id, &bucket, &key); err != nil {
		return "", err
	}
	u, err := a.storage.Sign(ctx, bucket, key)
	if err != nil {
		return "", err
	}
	return u, nil
}

func (a *Service) removeFile(ctx context.Context, routeID string) (any, error) {
	id := routeID
	return postgres.InTx(ctx, a.pool, func(tx pgx.Tx) (any, error) {
		var bucket, key string
		err := lockFileLocation(ctx, tx, id, &bucket, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperror.Missing("Archivo no encontrado")
		}
		if err != nil {
			return nil, err
		}
		var linked bool
		err = isFileLinked(ctx, tx, id, &linked)
		if err != nil {
			return nil, err
		}
		if linked {
			return nil, apperror.Conflict("El archivo esta asociado a un recurso y no puede eliminarse")
		}
		if err = a.storage.Remove(ctx, bucket, key); err != nil {
			return nil, err
		}
		_, err = deleteFileMetadata(ctx, tx, id)
		return shared.Object{"message": "Archivo eliminado correctamente"}, err
	})
}

func (a *Service) storeImage(ctx context.Context, kind string, f *multipart.FileHeader) (any, error) {
	if !shared.Contains([]string{"LOGO", "OTHER", "PRODUCT_IMAGE", "CATEGORY_IMAGE"}, kind) {
		return nil, apperror.Bad("type must be a valid enum value")
	}
	if f.Size > int64(a.storage.MaxSize()) {
		return nil, apperror.Bad(fmt.Sprintf("La imagen supera el limite de %d bytes", a.storage.MaxSize()))
	}
	file, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(a.storage.MaxSize())+1))
	if err != nil {
		return nil, err
	}
	if len(data) > a.storage.MaxSize() {
		return nil, apperror.Bad(fmt.Sprintf("La imagen supera el limite de %d bytes", a.storage.MaxSize()))
	}
	mime := http.DetectContentType(data)
	ext := map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp"}[mime]
	if ext == "" {
		return nil, apperror.Bad("Solo se permiten imagenes JPEG, PNG o WebP")
	}
	bucket := a.storage.ProductsBucket()
	if kind == "LOGO" || kind == "OTHER" {
		bucket = a.storage.BusinessBucket()
	}
	prefix := map[string]string{"LOGO": "logo", "OTHER": "other", "PRODUCT_IMAGE": "product_image", "CATEGORY_IMAGE": "category_image"}[kind]
	key := fmt.Sprintf("%s/%s/%s.%s", prefix, time.Now().UTC().Format("2006/01"), uuid.NewString(), ext)
	if err = a.storage.Put(ctx, bucket, key, bytes.NewReader(data), int64(len(data)), mime); err != nil {
		return nil, err
	}
	response, err := insertFileMetadata(ctx, a.pool, kind, filepath.Base(f.Filename), key, bucket, mime, len(data))
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = a.storage.Remove(cleanup, bucket, key)
	}
	return response, err
}
