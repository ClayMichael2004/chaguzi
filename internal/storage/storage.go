package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ObjectStore stores and retrieves tenant-scoped media and certified PDF reports.
type ObjectStore interface {
	Put(ctx context.Context, key string, data []byte, contentType string) error
	Get(ctx context.Context, key string) ([]byte, error)
	DeletePrefix(ctx context.Context, prefix string) error
	PublicURL(key string) string
}

// LocalStore stores objects on local disk for development and tests.
type LocalStore struct {
	RootDir string
	BaseURL string
}

func NewLocalStore(rootDir, baseURL string) (*LocalStore, error) {
	if err := os.MkdirAll(rootDir, 0o750); err != nil {
		return nil, fmt.Errorf("create local storage dir: %w", err)
	}
	return &LocalStore{
		RootDir: rootDir,
		BaseURL: strings.TrimRight(baseURL, "/"),
	}, nil
}

func (l *LocalStore) safePath(key string) (string, error) {
	cleaned := filepath.Clean(strings.TrimLeft(key, "/\\"))
	if cleaned == "." || strings.HasPrefix(cleaned, "..") || filepath.IsAbs(cleaned) {
		return "", errors.New("invalid object key")
	}
	full := filepath.Join(l.RootDir, cleaned)
	absRoot, err := filepath.Abs(l.RootDir)
	if err != nil {
		return "", err
	}
	absFull, err := filepath.Abs(full)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(absFull, absRoot+string(filepath.Separator)) && absFull != absRoot {
		return "", errors.New("path traversal blocked")
	}
	return absFull, nil
}

func (l *LocalStore) Put(_ context.Context, key string, data []byte, _ string) error {
	p, err := l.safePath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o640)
}

func (l *LocalStore) Get(_ context.Context, key string) ([]byte, error) {
	p, err := l.safePath(key)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

func (l *LocalStore) DeletePrefix(_ context.Context, prefix string) error {
	p, err := l.safePath(prefix)
	if err != nil {
		return err
	}
	return os.RemoveAll(p)
}

func (l *LocalStore) PublicURL(key string) string {
	cleaned := strings.TrimLeft(strings.ReplaceAll(key, "\\", "/"), "/")
	if cleaned == "" {
		return ""
	}
	return l.BaseURL + "/" + cleaned
}

// S3Store implements ObjectStore for Cloudflare R2, Backblaze B2, and MinIO.
type S3Store struct {
	client       *s3.Client
	bucket       string
	publicBase   string
}

func NewS3Store(ctx context.Context, bucket, region, endpoint, accessKey, secretKey, publicBase string) (*S3Store, error) {
	if region == "" {
		region = "auto"
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion(region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(accessKey, secretKey, "")),
	)
	if err != nil {
		return nil, fmt.Errorf("load aws config: %w", err)
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if endpoint != "" {
			o.BaseEndpoint = aws.String(endpoint)
			o.UsePathStyle = true
		}
	})
	return &S3Store{
		client:     client,
		bucket:     bucket,
		publicBase: strings.TrimRight(publicBase, "/"),
	}, nil
}

func (s *S3Store) Put(ctx context.Context, key string, data []byte, contentType string) error {
	key = strings.TrimLeft(key, "/")
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(data),
		ContentType: aws.String(contentType),
	})
	return err
}

func (s *S3Store) Get(ctx context.Context, key string) ([]byte, error) {
	key = strings.TrimLeft(key, "/")
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, err
	}
	defer out.Body.Close()
	return io.ReadAll(out.Body)
}

func (s *S3Store) DeletePrefix(ctx context.Context, prefix string) error {
	prefix = strings.TrimLeft(prefix, "/")
	paginator := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(s.bucket),
		Prefix: aws.String(prefix),
	})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, obj := range page.Contents {
			if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
				Bucket: aws.String(s.bucket),
				Key:    obj.Key,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *S3Store) PublicURL(key string) string {
	cleaned := strings.TrimLeft(key, "/")
	if cleaned == "" {
		return ""
	}
	return s.publicBase + "/" + cleaned
}
