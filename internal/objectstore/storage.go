package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"time"

	"food-truck-api-go/internal/config"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type Storage struct {
	client             *s3.Client
	signer             *s3.PresignClient
	business, products string
	expiry             time.Duration
	maxSize            int
}

func Open(ctx context.Context) (*Storage, error) {
	accessKey := config.Get("RUSTFS_ACCESS_KEY", "")
	secretKey := config.Get("RUSTFS_SECRET_KEY", "")
	if accessKey == "" || secretKey == "" {
		return nil, errors.New("RUSTFS_ACCESS_KEY y RUSTFS_SECRET_KEY son obligatorios")
	}
	cfg := aws.Config{
		Region:                     config.Get("RUSTFS_REGION", "us-east-1"),
		Credentials:                aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(accessKey, secretKey, "")),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
	}
	connect := func(raw string) (*s3.Client, error) {
		endpoint, err := url.Parse(raw)
		if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return nil, errors.New("endpoint RustFS inválido")
		}
		return s3.NewFromConfig(cfg, func(o *s3.Options) {
			o.BaseEndpoint = aws.String(endpoint.String())
			o.UsePathStyle = true
		}), nil
	}

	public := config.Get("RUSTFS_PUBLIC_ENDPOINT", "http://localhost:9000")
	client, err := connect(config.Get("RUSTFS_ENDPOINT", public))
	if err != nil {
		return nil, err
	}
	publicClient, err := connect(public)
	if err != nil {
		return nil, err
	}
	expiry, err := strconv.Atoi(config.Get("RUSTFS_PRESIGNED_URL_EXPIRY_SECONDS", "900"))
	if err != nil || expiry < 1 || expiry > 604800 {
		return nil, errors.New("RUSTFS_PRESIGNED_URL_EXPIRY_SECONDS inválido")
	}
	maxSize, err := strconv.Atoi(config.Get("RUSTFS_MAX_IMAGE_SIZE", "5242880"))
	if err != nil || maxSize < 1 || maxSize > 50*1024*1024 {
		return nil, errors.New("RUSTFS_MAX_IMAGE_SIZE inválido")
	}
	storage := &Storage{
		client: client, signer: s3.NewPresignClient(publicClient),
		business: config.Get("RUSTFS_BUSINESS_BUCKET", "business"),
		products: config.Get("RUSTFS_PRODUCTS_BUCKET", "products"),
		expiry:   time.Duration(expiry) * time.Second, maxSize: maxSize,
	}
	if err := storage.checkBuckets(ctx); err != nil {
		return nil, err
	}
	return storage, nil
}

func (s *Storage) Healthy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return s.checkBuckets(ctx, func(opts *s3.Options) {
		opts.Retryer = aws.NopRetryer{}
	}) == nil
}

func (s *Storage) checkBuckets(ctx context.Context, opts ...func(*s3.Options)) error {
	for _, bucket := range []string{s.business, s.products} {
		if _, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket)}, opts...); err != nil {
			return fmt.Errorf("no se pudo verificar el bucket RustFS %q: %w", bucket, err)
		}
	}
	return nil
}

func (s *Storage) MaxSize() int           { return s.maxSize }
func (s *Storage) ProductsBucket() string { return s.products }
func (s *Storage) BusinessBucket() string { return s.business }
func (s *Storage) Expiry() time.Duration  { return s.expiry }

func (s *Storage) Sign(ctx context.Context, bucket, key string) (string, error) {
	req, err := s.signer.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}, s3.WithPresignExpires(s.expiry))
	if err != nil {
		return "", err
	}
	return req.URL, nil
}

func (s *Storage) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (s *Storage) Put(ctx context.Context, bucket, key string, body io.Reader, size int64, mime string) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(key), Body: body,
		ContentLength: aws.Int64(size), ContentType: aws.String(mime),
	})
	return err
}

func (s *Storage) Remove(ctx context.Context, bucket, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	return err
}
