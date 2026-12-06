package local_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore/local"
	"github.com/stretchr/testify/assert"
)

func TestNew(t *testing.T) {
	t.Run("creates root directory if not exists", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "nested", "storage")

		store, err := local.New(root)
		assert.NoError(t, err)
		assert.NotNil(t, store)

		info, err := os.Stat(root)
		assert.NoError(t, err)
		assert.True(t, info.IsDir())
	})

	t.Run("fails if root path is an existing file", func(t *testing.T) {
		filePath := filepath.Join(t.TempDir(), "some-file")
		assert.NoError(t, os.WriteFile(filePath, []byte("data"), 0o600))

		store, err := local.New(filePath)
		assert.Error(t, err)
		assert.Nil(t, store)
	})
}

func TestStore_PutOpenDelete_Success(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	store, err := local.New(root)
	assert.NoError(t, err)

	key := "2026/12/audio.mp3"
	content := []byte("fake audio binary content")
	obj := filestore.Object{
		Key:         key,
		Size:        int64(len(content)),
		ContentType: "audio/mpeg",
	}

	// 1. Put
	err = store.Put(ctx, obj, bytes.NewReader(content))
	assert.NoError(t, err)

	// Проверяем, что файл физически появился на диске
	fullPath := filepath.Join(root, filepath.FromSlash(key))
	_, err = os.Stat(fullPath)
	assert.NoError(t, err)

	// 2. Open & Read
	rc, err := store.Open(ctx, key)
	assert.NoError(t, err)

	gotContent, err := io.ReadAll(rc)
	assert.NoError(t, err)
	assert.Equal(t, content, gotContent)
	assert.NoError(t, rc.Close())

	// 3. Delete
	err = store.Delete(ctx, key)
	assert.NoError(t, err)

	// Проверяем, что сам файл удален
	_, err = os.Stat(fullPath)
	assert.ErrorIs(t, err, os.ErrNotExist)

	// Проверяем, что пустые родительские директории подчистились, а root остался
	_, err = os.Stat(filepath.Join(root, "2026"))
	assert.ErrorIs(t, err, os.ErrNotExist)

	_, err = os.Stat(root)
	assert.NoError(t, err)
}

func TestStore_Delete_KeepsNonEmptyDirectories(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	store, err := local.New(root)
	assert.NoError(t, err)

	// Кладем два файла в одну папку
	assert.NoError(t, store.Put(ctx, filestore.Object{Key: "dir/file1.txt"}, bytes.NewReader([]byte("1"))))
	assert.NoError(t, store.Put(ctx, filestore.Object{Key: "dir/file2.txt"}, bytes.NewReader([]byte("2"))))

	// Удаляем первый
	assert.NoError(t, store.Delete(ctx, "dir/file1.txt"))

	// Папка dir и второй файл должны остаться
	_, err = os.Stat(filepath.Join(root, "dir", "file2.txt"))
	assert.NoError(t, err)
}

func TestStore_InvalidKeys(t *testing.T) {
	ctx := context.Background()
	store, err := local.New(t.TempDir())
	assert.NoError(t, err)

	invalidKeys := []string{
		"",
		"/leading/slash.txt",
		"../outside.txt",
		"sub/../../outside.txt",
		"..",
	}

	for _, key := range invalidKeys {
		t.Run("key: "+key, func(t *testing.T) {
			err := store.Put(ctx, filestore.Object{Key: key}, bytes.NewReader([]byte("data")))
			assert.ErrorContains(t, err, "invalid storage key")

			rc, err := store.Open(ctx, key)
			assert.ErrorContains(t, err, "invalid storage key")
			assert.Nil(t, rc)

			err = store.Delete(ctx, key)
			assert.ErrorContains(t, err, "invalid storage key")
		})
	}
}

func TestStore_NotFoundErrors(t *testing.T) {
	ctx := context.Background()
	store, err := local.New(t.TempDir())
	assert.NoError(t, err)

	t.Run("open non-existent", func(t *testing.T) {
		rc, err := store.Open(ctx, "missing.txt")
		assert.ErrorIs(t, err, os.ErrNotExist)
		assert.Nil(t, rc)
	})

	t.Run("delete non-existent", func(t *testing.T) {
		err := store.Delete(ctx, "missing.txt")
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}

type failingReader struct{}

func (failingReader) Read(_ []byte) (int, error) {
	return 0, errors.New("read stream broken")
}

func TestStore_Put_CleansUpOnReadError(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	store, err := local.New(root)
	assert.NoError(t, err)

	key := "broken/upload.bin"
	err = store.Put(ctx, filestore.Object{Key: key}, failingReader{})
	assert.Error(t, err)
	assert.ErrorContains(t, err, "failed to write object")

	// Битый файл не должен остаться на диске
	_, statErr := os.Stat(filepath.Join(root, "broken", "upload.bin"))
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}
