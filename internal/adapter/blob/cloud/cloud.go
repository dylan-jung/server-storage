// Package cloud stores blobs in an object store (S3 and compatibles, Google
// Cloud Storage, Azure Blob) through the Go CDK, selected by URL:
//
//	s3://bucket?region=ap-northeast-2
//	s3://bucket?endpoint=https://<account>.r2.cloudflarestorage.com&region=auto
//	gs://bucket
//	azblob://container
//
// Credentials come from each provider's usual environment variables.
package cloud

import (
	"context"
	"errors"
	"io"

	"gocloud.dev/blob"
	_ "gocloud.dev/blob/azureblob"
	_ "gocloud.dev/blob/gcsblob"
	_ "gocloud.dev/blob/memblob"
	_ "gocloud.dev/blob/s3blob"
	"gocloud.dev/gcerrors"

	"github.com/dylan-jung/server-storage/internal/domain"
)

type Store struct {
	bucket *blob.Bucket
}

func Open(ctx context.Context, url string) (*Store, error) {
	b, err := blob.OpenBucket(ctx, url)
	if err != nil {
		return nil, err
	}
	return &Store{bucket: b}, nil
}

func (s *Store) Close() error { return s.bucket.Close() }

func notFound(err error) bool { return gcerrors.Code(err) == gcerrors.NotFound }

func (s *Store) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	// Cancelling the writer's context before Close aborts the upload, so a
	// failed Put leaves no object behind.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w, err := s.bucket.NewWriter(ctx, key, nil)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(w, r)
	if err != nil {
		cancel()
		_ = w.Close()
		return 0, err
	}
	if err := w.Close(); err != nil {
		return 0, err
	}
	return n, nil
}

func (s *Store) Get(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	r, err := s.bucket.NewRangeReader(ctx, key, offset, length, nil)
	if err != nil {
		if notFound(err) {
			return nil, domain.ErrNotFound
		}
		return nil, err
	}
	return r, nil
}

func (s *Store) Delete(ctx context.Context, key string) error {
	if err := s.bucket.Delete(ctx, key); err != nil && !notFound(err) {
		return err
	}
	return nil
}

func (s *Store) Stat(ctx context.Context, key string) (int64, error) {
	attrs, err := s.bucket.Attributes(ctx, key)
	if err != nil {
		if notFound(err) {
			return 0, domain.ErrNotFound
		}
		return 0, err
	}
	return attrs.Size, nil
}

func (s *Store) List(ctx context.Context, fn func(key string, size int64) error) error {
	it := s.bucket.List(nil)
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if obj.IsDir {
			continue
		}
		if err := fn(obj.Key, obj.Size); err != nil {
			return err
		}
	}
}
