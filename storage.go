package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type fileStorage struct {
	client             *minio.Client
	public             *minio.Client
	business, products string
	expiry             time.Duration
	maxSize            int
}

func newStorage(ctx context.Context) (*fileStorage, error) {
	public := env("RUSTFS_PUBLIC_ENDPOINT", "http://localhost:9000")
	connect := func(raw string) (*minio.Client, error) {
		endpoint, err := url.Parse(raw)
		if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
			return nil, errors.New("endpoint RustFS inválido")
		}
		return minio.New(endpoint.Host, &minio.Options{
			Creds:  credentials.NewStaticV4(env("RUSTFS_ACCESS_KEY", ""), env("RUSTFS_SECRET_KEY", ""), ""),
			Secure: endpoint.Scheme == "https", Region: env("RUSTFS_REGION", "us-east-1"), BucketLookup: minio.BucketLookupPath,
		})
	}
	client, err := connect(env("RUSTFS_ENDPOINT", public))
	if err != nil {
		return nil, err
	}
	signer, err := connect(public)
	if err != nil {
		return nil, err
	}
	expiry, err := strconv.Atoi(env("RUSTFS_PRESIGNED_URL_EXPIRY_SECONDS", "900"))
	if err != nil || expiry < 1 || expiry > 604800 {
		return nil, errors.New("RUSTFS_PRESIGNED_URL_EXPIRY_SECONDS inválido")
	}
	maxSize, err := strconv.Atoi(env("RUSTFS_MAX_IMAGE_SIZE", "5242880"))
	if err != nil || maxSize < 1 || maxSize > 50*1024*1024 {
		return nil, errors.New("RUSTFS_MAX_IMAGE_SIZE inválido")
	}
	s := &fileStorage{client: client, public: signer, business: env("RUSTFS_BUSINESS_BUCKET", "business"), products: env("RUSTFS_PRODUCTS_BUCKET", "products"), expiry: time.Duration(expiry) * time.Second, maxSize: maxSize}
	for _, bucket := range []string{s.business, s.products} {
		ok, err := client.BucketExists(ctx, bucket)
		if err != nil || !ok {
			return nil, fmt.Errorf("no se pudo verificar el bucket RustFS %q", bucket)
		}
	}
	return s, nil
}

func (a *application) presign(ctx context.Context, q querier, id string) (string, error) {
	var bucket, key string
	if err := q.QueryRow(ctx, `SELECT bucket,"objectKey" FROM files WHERE id=$1`, id).Scan(&bucket, &key); err != nil {
		return "", err
	}
	u, err := a.storage.public.PresignedGetObject(ctx, bucket, key, a.storage.expiry, nil)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

const publicFile = `to_jsonb(f)-'bucket'-'objectKey'`

func (a *application) fileRoutes(r fiber.Router) {
	route(r, "POST", "/files/images", 201, a.uploadImage, a.auth(managers))
	route(r, "GET", "/files/:id", 200, func(c fiber.Ctx) (any, error) {
		return readJSON(c.Context(), a.pool, `SELECT `+publicFile+` FROM files f WHERE id=$1`, c.Params("id"))
	}, a.auth())
	route(r, "GET", "/files/:id/url", 200, func(c fiber.Ctx) (any, error) {
		u, err := a.presign(c.Context(), a.pool, c.Params("id"))
		return object{"url": u, "expiresInSeconds": int(a.storage.expiry / time.Second)}, err
	}, a.auth())
	route(r, "DELETE", "/files/:id", 200, a.removeFile, a.auth(managers))
}

func (a *application) uploadImage(c fiber.Ctx) (any, error) {
	form, err := c.MultipartForm()
	if err != nil || len(form.File["file"]) != 1 {
		return nil, bad("La imagen es obligatoria")
	}
	for k := range form.Value {
		if k != "type" {
			return nil, bad("property " + k + " should not exist")
		}
	}
	kind := c.FormValue("type")
	if !has([]string{"LOGO", "OTHER", "PRODUCT_IMAGE", "CATEGORY_IMAGE"}, kind) {
		return nil, bad("type must be a valid enum value")
	}
	f := form.File["file"][0]
	if f.Size > int64(a.storage.maxSize) {
		return nil, bad(fmt.Sprintf("La imagen supera el limite de %d bytes", a.storage.maxSize))
	}
	file, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, int64(a.storage.maxSize)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > a.storage.maxSize {
		return nil, bad(fmt.Sprintf("La imagen supera el limite de %d bytes", a.storage.maxSize))
	}
	mime := http.DetectContentType(data)
	ext := map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp"}[mime]
	if ext == "" {
		return nil, bad("Solo se permiten imagenes JPEG, PNG o WebP")
	}
	bucket := a.storage.products
	if kind == "LOGO" || kind == "OTHER" {
		bucket = a.storage.business
	}
	prefix := map[string]string{"LOGO": "logo", "OTHER": "other", "PRODUCT_IMAGE": "product_image", "CATEGORY_IMAGE": "category_image"}[kind]
	key := fmt.Sprintf("%s/%s/%s.%s", prefix, time.Now().UTC().Format("2006/01"), uuid.NewString(), ext)
	ctx := c.Context()
	if _, err = a.storage.client.PutObject(ctx, bucket, key, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{ContentType: mime}); err != nil {
		return nil, err
	}
	response, err := readJSON(ctx, a.pool, `INSERT INTO files AS f (type,"originalName","objectKey",bucket,"mimeType",size) VALUES ($1,$2,$3,$4,$5,$6) RETURNING `+publicFile, kind, filepath.Base(f.Filename), key, bucket, mime, len(data))
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = a.storage.client.RemoveObject(cleanup, bucket, key, minio.RemoveObjectOptions{})
	}
	return response, err
}

func (a *application) removeFile(c fiber.Ctx) (any, error) {
	ctx := c.Context()
	id := c.Params("id")
	return inTx(ctx, a, func(tx pgx.Tx) (any, error) {
		var bucket, key string
		err := tx.QueryRow(ctx, `SELECT bucket,"objectKey" FROM files WHERE id=$1 FOR UPDATE`, id).Scan(&bucket, &key)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, missing("Archivo no encontrado")
		}
		if err != nil {
			return nil, err
		}
		var linked bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM businesses WHERE "logoFileId"=$1)
   OR EXISTS(SELECT 1 FROM product_images WHERE "fileId"=$1)
   OR EXISTS(SELECT 1 FROM category_images WHERE "fileId"=$1)`, id).Scan(&linked)
		if err != nil {
			return nil, err
		}
		if linked {
			return nil, conflict("El archivo esta asociado a un recurso y no puede eliminarse")
		}
		if err = a.storage.client.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{}); err != nil {
			return nil, err
		}
		_, err = tx.Exec(ctx, `DELETE FROM files WHERE id=$1`, id)
		return object{"message": "Archivo eliminado correctamente"}, err
	})
}
