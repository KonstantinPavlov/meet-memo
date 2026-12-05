package minio_test

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/stretchr/testify/assert"

	s3store "github.com/KonstantinPavlov/meet-memo/internal/filestore/minio"
)

func TestNew_Validation(t *testing.T) {
	ctx := context.Background()

	t.Run("empty endpoint", func(t *testing.T) {
		store, err := s3store.New(ctx, s3store.S3Config{
			Bucket:           "test-bucket",
			AutoCreateBucket: false,
		})
		assert.Error(t, err)
		assert.EqualError(t, err, "storage.s3.endpoint is empty")
		assert.Nil(t, store)
	})

	t.Run("empty bucket", func(t *testing.T) {
		store, err := s3store.New(ctx, s3store.S3Config{
			Endpoint:         "localhost:9000",
			AutoCreateBucket: false,
		})
		assert.Error(t, err)
		assert.EqualError(t, err, "storage.s3.bucket is empty")
		assert.Nil(t, store)
	})

	t.Run("valid config without autoCreate", func(t *testing.T) {
		store, err := s3store.New(ctx, s3store.S3Config{
			Endpoint:         "localhost:9000",
			AccessKey:        "minioadmin",
			SecretKey:        "minioadmin",
			Bucket:           "test-bucket",
			AutoCreateBucket: false,
		})
		assert.NoError(t, err)
		assert.NotNil(t, store)
	})
}

func TestNew_AutoCreateBucket(t *testing.T) {
	ctx := context.Background()

	t.Run("creates bucket successfully", func(t *testing.T) {
		var calledMethod, calledPath string

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calledMethod = r.Method
			calledPath = r.URL.Path
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		store, err := s3store.New(ctx, s3store.S3Config{
			Endpoint:         strings.TrimPrefix(srv.URL, "http://"),
			AccessKey:        "minioadmin",
			SecretKey:        "minioadmin",
			Bucket:           "my-bucket",
			AutoCreateBucket: false,
		})

		assert.NoError(t, err)
		assert.NotNil(t, store)
		assert.Equal(t, http.MethodPut, calledMethod)
		assert.Equal(t, "/my-bucket/", calledPath)
	})

	t.Run("ignores BucketAlreadyOwnedByYou error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<Error>
	<Code>BucketAlreadyOwnedByYou</Code>
	<Message>Bucket already exists</Message>
</Error>`))
		}))
		defer srv.Close()

		store, err := s3store.New(ctx, s3store.S3Config{
			Endpoint:         strings.TrimPrefix(srv.URL, "http://"),
			AccessKey:        "minioadmin",
			SecretKey:        "minioadmin",
			Bucket:           "my-bucket",
			AutoCreateBucket: true,
		})

		assert.NoError(t, err)
		assert.NotNil(t, store)
	})

	t.Run("fails on unexpected S3 error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<Error>
	<Code>AccessDenied</Code>
	<Message>Access Denied</Message>
</Error>`))
		}))
		defer srv.Close()

		store, err := s3store.New(ctx, s3store.S3Config{
			Endpoint:         strings.TrimPrefix(srv.URL, "http://"),
			AccessKey:        "minioadmin",
			SecretKey:        "minioadmin",
			Bucket:           "my-bucket",
			AutoCreateBucket: true,
		})

		assert.Error(t, err)
		assert.ErrorContains(t, err, `failed to create bucket "my-bucket"`)
		assert.Nil(t, store)
	})
}

// decodeAWSChunked извлекает чистые байты из тела запроса, если minio-go отправил его с chunk-signature
func decodeAWSChunked(r *http.Request) ([]byte, error) {
	if r.Header.Get("X-Amz-Content-Sha256") != "STREAMING-AWS4-HMAC-SHA256-PAYLOAD" {
		return io.ReadAll(r.Body)
	}

	br := bufio.NewReader(r.Body)
	var out bytes.Buffer
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sizeHex, _, _ := strings.Cut(line, ";")
		size, err := strconv.ParseInt(sizeHex, 16, 64)
		if err != nil {
			return nil, err
		}
		if size == 0 {
			break
		}
		if _, err := io.CopyN(&out, br, size); err != nil {
			return nil, err
		}
		_, _ = br.ReadString('\n') // пропускаем завершающий \r\n чанка
	}
	return out.Bytes(), nil
}

func TestStore_Operations(t *testing.T) {
	ctx := context.Background()
	fakeStorage := make(map[string][]byte)
	var lastContentType string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("location") {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint>us-east-1</LocationConstraint>`))
			return
		}

		key := strings.TrimPrefix(r.URL.Path, "/test-bucket/")

		switch r.Method {
		case http.MethodPut:
			lastContentType = r.Header.Get("Content-Type")
			data, err := decodeAWSChunked(r)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fakeStorage[key] = data
			w.Header().Set("ETag", `"d41d8cd98f00b204e9800998ecf8427e"`)
			w.WriteHeader(http.StatusOK)

		case http.MethodGet, http.MethodHead:
			data, ok := fakeStorage[key]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>NoSuchKey</Code></Error>`))
				return
			}
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			w.Header().Set("ETag", `"d41d8cd98f00b204e9800998ecf8427e"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(data)
			}

		case http.MethodDelete:
			delete(fakeStorage, key)
			w.WriteHeader(http.StatusNoContent)

		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	store, err := s3store.New(ctx, s3store.S3Config{
		Endpoint:         strings.TrimPrefix(srv.URL, "http://"),
		AccessKey:        "minioadmin",
		SecretKey:        "minioadmin",
		Bucket:           "test-bucket",
		AutoCreateBucket: false,
	})
	assert.NoError(t, err)

	obj := filestore.Object{
		Key:         "meetings/2026/record.ogg",
		Size:        13,
		ContentType: "audio/ogg",
	}
	payload := []byte("hello minio!!")

	t.Run("Put", func(t *testing.T) {
		err := store.Put(ctx, obj, bytes.NewReader(payload))
		assert.NoError(t, err)
		assert.Equal(t, payload, fakeStorage[obj.Key])
		assert.Equal(t, "audio/ogg", lastContentType)
	})

	t.Run("Open", func(t *testing.T) {
		rc, err := store.Open(ctx, obj.Key)
		assert.NoError(t, err)
		defer rc.Close()

		got, err := io.ReadAll(rc)
		assert.NoError(t, err)
		assert.Equal(t, payload, got)
	})

	t.Run("Delete", func(t *testing.T) {
		err := store.Delete(ctx, obj.Key)
		assert.NoError(t, err)
		_, exists := fakeStorage[obj.Key]
		assert.False(t, exists)
	})
}

func TestStore_Errors(t *testing.T) {
	ctx := context.Background()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("location") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<LocationConstraint>us-east-1</LocationConstraint>`))
			return
		}
		// Возвращаем 403 Forbidden вместо 500, чтобы minio-go не тратил секунды на ретраи
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`))
	}))
	defer srv.Close()

	store, err := s3store.New(ctx, s3store.S3Config{
		Endpoint:         strings.TrimPrefix(srv.URL, "http://"),
		AccessKey:        "minioadmin",
		SecretKey:        "minioadmin",
		Bucket:           "test-bucket",
		AutoCreateBucket: false,
	})
	assert.NoError(t, err)

	t.Run("Put error", func(t *testing.T) {
		err := store.Put(ctx, filestore.Object{Key: "fail.txt", Size: 4}, bytes.NewReader([]byte("test")))
		assert.Error(t, err)
		assert.ErrorContains(t, err, `failed to put object "fail.txt"`)
	})

	t.Run("Delete error", func(t *testing.T) {
		err := store.Delete(ctx, "fail.txt")
		assert.Error(t, err)
		assert.ErrorContains(t, err, `failed to delete object "fail.txt"`)
	})
}
