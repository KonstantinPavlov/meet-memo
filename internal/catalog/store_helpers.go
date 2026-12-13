package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/domain"
	"github.com/KonstantinPavlov/meet-memo/internal/filestore"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/google/uuid"
)

type countingWriter struct {
	n int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}

func buildStorageKey(fileID uuid.UUID, filename string) string {
	return fileID.String() + filepath.Ext(filename)
}

func validateUploadConstraints(existing []domain.MeetingFile, checksum string, pos int) error {
	for _, f := range existing {
		if checksum != "" && strings.EqualFold(f.Checksum, checksum) {
			return &api.Fault{Code: "duplicate_file", Message: "file already exists"}
		}
		if pos != -1 && f.Position == pos {
			return &api.Fault{Code: "position_taken", Message: "position is already taken"}
		}
	}
	return nil
}

func saveFileToStore(ctx context.Context, store filestore.Store, key string, upload Upload) (string, int64, error) {
	body := upload.Body
	if body == nil {
		body = strings.NewReader("")
	}
	hasher := sha256.New()

	cw := &countingWriter{}
	reader := io.TeeReader(body, io.MultiWriter(hasher, cw))

	if store != nil {
		obj := filestore.Object{
			Key:         key,
			Size:        upload.Size,
			ContentType: upload.ContentType,
		}
		if err := store.Put(ctx, obj, reader); err != nil {
			return "", 0, fmt.Errorf("failed to store file: %w", err)
		}
	} else {
		if _, err := io.Copy(io.Discard, reader); err != nil {
			return "", 0, fmt.Errorf("failed to read file: %w", err)
		}
	}

	calculatedSum := hex.EncodeToString(hasher.Sum(nil))
	if upload.Checksum != "" && !strings.EqualFold(upload.Checksum, calculatedSum) {
		_ = deleteFileFromStore(ctx, store, key)
		return "", 0, &api.Fault{Code: "checksum_mismatch", Message: "sha256 checksum mismatch"}
	}

	size := cw.n
	if upload.Size > 0 {
		size = upload.Size
	}
	return calculatedSum, size, nil
}

func deleteFileFromStore(ctx context.Context, store filestore.Store, key string) error {
	if store == nil || key == "" {
		return nil
	}
	return store.Delete(ctx, key)
}

func compensateDelete(ctx context.Context, store filestore.Store, l *logger.Logger, key string) {
	dctx := context.WithoutCancel(ctx)
	if err := deleteFileFromStore(dctx, store, key); err != nil {
		l.Warn("failed to delete file from store", "storage_key", key, "err", err)
	}
}

func nextPosition(existing []domain.MeetingFile) int {
	next := 0
	for _, f := range existing {
		if f.Position >= next {
			next = f.Position + 1
		}
	}
	return next
}
