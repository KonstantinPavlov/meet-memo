package api

import (
	"errors"
	"net/http"
	"testing"
	"github.com/stretchr/testify/assert"
)

func TestFault_Error(t *testing.T) {
	tests := []struct {
		name  string
		fault *Fault
		want  string
	}{
		{
			name: "standard code and message",
			fault: &Fault{
				Code:    "not_found",
				Message: "meeting not found",
			},
			want: "not_found: meeting not found",
		},
		{
			name:  "empty fields",
			fault: &Fault{},
			want:  ": ",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.fault.Error())

			var err error = tt.fault
			var target *Fault
			assert.True(t, errors.As(err, &target))
			assert.Equal(t, tt.fault.Code, target.Code)
		})
	}
}

func TestFault_Status(t *testing.T) {
	tests := []struct {
		name string
		code string
		status int
		want int
	}{
		{
			name: "not_found returns 404",
			code: "not_found",
			want: http.StatusNotFound,
		},
		{
			name: "invalid_argument returns 400",
			code: "invalid_argument",
			want: http.StatusBadRequest,
		},
		{
			name: "checksum_mismatch returns 400",
			code: "checksum_mismatch",
			want: http.StatusBadRequest,
		},
		{
			name: "duplicate_file returns 409",
			code: "duplicate_file",
			want: http.StatusConflict,
		},
		{
			name: "position_taken returns 409",
			code: "position_taken",
			want: http.StatusConflict,
		},
		{
			name: "meeting_failed returns 409",
			code: "meeting_failed",
			want: http.StatusConflict,
		},
		{
			name: "retry_not_allowed returns 409",
			code: "retry_not_allowed",
			want: http.StatusConflict,
		},
		{
			name: "not_ready returns 409",
			code: "not_ready",
			want: http.StatusConflict,
		},
		{
			name: "no_materials returns 409",
			code: "no_materials",
			want: http.StatusConflict,
		},
		{
			name: "file_too_large returns 413",
			code: "file_too_large",
			want: http.StatusRequestEntityTooLarge,
		},
		{
			name: "payload_too_large returns 413",
			code: "payload_too_large",
			want: http.StatusRequestEntityTooLarge,
		},
		{
			name: "unsupported_media_type returns 415",
			code: "unsupported_media_type",
			want: http.StatusUnsupportedMediaType,
		},
		{
			name: "unknown code returns 500",
			code: "internal_error",
			want: http.StatusInternalServerError,
		},
		{
			name: "HTTPStatus overrides code",
			code: "invalid_response",
			status: http.StatusUnprocessableEntity,
			want: http.StatusUnprocessableEntity,
		},
		{
			name: "empty code returns 500",
			code: "",
			want: http.StatusInternalServerError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &Fault{Code: tt.code, HTTPStatus: tt.status}
			assert.Equal(t, tt.want, f.Status())
		})
	}
}

func TestNotFound(t *testing.T) {
	f := NotFound()

	assert.NotNil(t, f)
	assert.Equal(t, "not_found", f.Code)
	assert.Equal(t, "meeting not found", f.Message)
	assert.Nil(t, f.Details)
	assert.Equal(t, http.StatusNotFound, f.Status())
	assert.Equal(t, "not_found: meeting not found", f.Error())
}

func TestConflict(t *testing.T) {
	details := map[string]any{
		"position": 2,
		"reason":   "already exists",
	}

	f := Conflict("position_taken", "position is already occupied", details)

	assert.NotNil(t, f)
	assert.Equal(t, "position_taken", f.Code)
	assert.Equal(t, "position is already occupied", f.Message)
	assert.Equal(t, details, f.Details)
	assert.Equal(t, http.StatusConflict, f.Status())
	assert.Equal(t, "position_taken: position is already occupied", f.Error())
}