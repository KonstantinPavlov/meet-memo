package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/KonstantinPavlov/meet-memo/internal/auth"
	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
)

func TestWriteFault(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		expectedStatus int
		expectedCode   string
		expectedMsg    string
	}{
		{
			name:           "catalog Fault not_found",
			err:            &api.Fault{Code: "not_found", Message: "meeting not found"},
			expectedStatus: http.StatusNotFound,
			expectedCode:   "not_found",
			expectedMsg:    "meeting not found",
		},
		{
			name:           "catalog Fault conflict",
			err:            &api.Fault{Code: "duplicate_file", Message: "file already exists"},
			expectedStatus: http.StatusConflict,
			expectedCode:   "duplicate_file",
			expectedMsg:    "file already exists",
		},
		{
			name: "client.Error",
			err: &client.Error{
				Status: http.StatusBadRequest,
				Detail: api.ErrorDetail{Code: "bad_req", Message: "custom bad request"},
			},
			expectedStatus: http.StatusBadRequest,
			expectedCode:   "bad_req",
			expectedMsg:    "custom bad request",
		},
		{
			name:           "http.MaxBytesError",
			err:            &http.MaxBytesError{Limit: 1024},
			expectedStatus: http.StatusRequestEntityTooLarge,
			expectedCode:   "file_too_large",
			expectedMsg:    "file is too large",
		},
		{
			name:           "auth unauthorized",
			err:            fmt.Errorf("wrapped: %w", auth.ErrUnautorized),
			expectedStatus: http.StatusUnauthorized,
			expectedCode:   "unauthorized",
			expectedMsg:    "not authorized: check token",
		},
		{
			name:           "auth user id required",
			err:            fmt.Errorf("wrapped: %w", auth.ErrUserIDRequired),
			expectedStatus: http.StatusBadRequest,
			expectedCode:   "invalid_argument",
			expectedMsg:    "user not specified",
		},
		{
			name:           "unknown internal error",
			err:            errors.New("unexpected db failure"),
			expectedStatus: http.StatusInternalServerError,
			expectedCode:   "internal",
			expectedMsg:    "internal server error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeFault(rec, tc.err)

			assert.Equal(t, tc.expectedStatus, rec.Code)

			var body api.ErrorBody
			err := json.Unmarshal(rec.Body.Bytes(), &body)
			assert.NoError(t, err)
			assert.Equal(t, tc.expectedCode, body.Error.Code)
			assert.Equal(t, tc.expectedMsg, body.Error.Message)
		})
	}
}

func TestWriteError(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	err := writeError(c, api.NotFound())
	assert.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, rec.Code)

	var body api.ErrorBody
	assert.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "not_found", body.Error.Code)
}

func TestCreateUpload(t *testing.T) {
	const limit int64 = 1024

	t.Run("valid upload with all headers", func(t *testing.T) {
		payload := []byte("audio-data")
		req := httptest.NewRequest(http.MethodPost, "/meetings", bytes.NewReader(payload))
		req.Header.Set(api.HeaderFilename, "meeting.mp3")
		req.Header.Set(api.HeaderTitle, "   Weekly Sync   ")
		req.Header.Set("Content-Type", "audio/mpeg")
		req.Header.Set(api.HeaderChecksum, "sha256:abc")
		req.Header.Set(api.HeaderPart, "2")

		u, err := createUpload(req, limit)
		assert.NoError(t, err)
		assert.Equal(t, "meeting.mp3", u.Filename)
		assert.Equal(t, "Weekly Sync", u.Title)
		assert.Equal(t, "audio/mpeg", u.ContentType)
		assert.Equal(t, "sha256:abc", u.Checksum)
		assert.Equal(t, int64(len(payload)), u.Size)
		assert.Equal(t, 2, u.Part)
		assert.NotNil(t, u.Body)
	})

	t.Run("valid upload without part header sets Part to -1", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/meetings", bytes.NewReader([]byte("data")))
		req.Header.Set(api.HeaderFilename, "meeting.mp3")
		req.Header.Set("Content-Type", "audio/mpeg")

		u, err := createUpload(req, limit)
		assert.NoError(t, err)
		assert.Equal(t, -1, u.Part)
	})

	t.Run("missing filename", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/meetings", nil)
		req.Header.Set("Content-Type", "audio/mpeg")

		_, err := createUpload(req, limit)
		var apiErr *client.Error
		assert.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.Status)
		assert.Equal(t, "invalid_argument", apiErr.Detail.Code)
	})

	t.Run("title exceeds 200 characters", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/meetings", nil)
		req.Header.Set(api.HeaderFilename, "meeting.mp3")
		req.Header.Set(api.HeaderTitle, strings.Repeat("a", 201))
		req.Header.Set("Content-Type", "audio/mpeg")

		_, err := createUpload(req, limit)
		var apiErr *client.Error
		assert.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.Status)
	})

	t.Run("unsupported media type", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/meetings", nil)
		req.Header.Set(api.HeaderFilename, "doc.pdf")
		req.Header.Set("Content-Type", "application/pdf")

		_, err := createUpload(req, limit)
		var apiErr *client.Error
		assert.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusUnsupportedMediaType, apiErr.Status)
		assert.Equal(t, "unsupported_media_type", apiErr.Detail.Code)
	})

	t.Run("content length exceeds limit", func(t *testing.T) {
		bigBody := make([]byte, limit+1)
		req := httptest.NewRequest(http.MethodPost, "/meetings", bytes.NewReader(bigBody))
		req.Header.Set(api.HeaderFilename, "huge.mp3")
		req.Header.Set("Content-Type", "audio/mpeg")

		_, err := createUpload(req, limit)
		var apiErr *client.Error
		assert.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusRequestEntityTooLarge, apiErr.Status)
		assert.Equal(t, "file_too_large", apiErr.Detail.Code)
	})

	t.Run("invalid part header - non-integer", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/meetings", nil)
		req.Header.Set(api.HeaderFilename, "meeting.mp3")
		req.Header.Set("Content-Type", "audio/mpeg")
		req.Header.Set(api.HeaderPart, "abc")

		_, err := createUpload(req, limit)
		var apiErr *client.Error
		assert.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.Status)
	})

	t.Run("invalid part header - negative number", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/meetings", nil)
		req.Header.Set(api.HeaderFilename, "meeting.mp3")
		req.Header.Set("Content-Type", "audio/mpeg")
		req.Header.Set(api.HeaderPart, "-1")

		_, err := createUpload(req, limit)
		var apiErr *client.Error
		assert.ErrorAs(t, err, &apiErr)
		assert.Equal(t, http.StatusBadRequest, apiErr.Status)
	})
}
