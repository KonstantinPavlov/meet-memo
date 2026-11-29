package catalog

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/KonstantinPavlov/meet-memo/internal/gateway/auth"
	"github.com/labstack/echo/v5"
)

func writeFault(w http.ResponseWriter, err error) {
	var (
		fault    *Fault
		apiErr   *client.Error
		tooLarge *http.MaxBytesError
	)
	var status int
	var detail api.ErrorDetail
	switch {
	case errors.As(err, &fault):
		status = fault.Status()
		detail = api.ErrorDetail{Code: fault.Code, Message: fault.Message, Details: fault.Details}
	case errors.As(err, &apiErr):
		status = apiErr.Status
		detail = apiErr.Detail
	case errors.As(err, &tooLarge):
		status = http.StatusRequestEntityTooLarge
		detail = api.ErrorDetail{Code: "file_too_large", Message: "file is too large"}
	case errors.Is(err, auth.ErrUnautorized):
		status = http.StatusUnauthorized
		detail = api.ErrorDetail{Code: "unauthorized", Message: "not authorized: check token"}
	case errors.Is(err, auth.ErrUserIDRequired):
		status = http.StatusBadRequest
		detail = api.ErrorDetail{Code: "invalid_argument", Message: "user not specified"}
	default:
		status = http.StatusInternalServerError
		detail = api.ErrorDetail{Code: "internal", Message: "internal server error"}
	}

	w.Header().Set("Contetn-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(api.ErrorBody{Error: detail})
}

func writeError(c *echo.Context, err error) error {
	writeFault(c.Response(), err)
	return nil
}

func createUpload(r *http.Request, limit int64) (Upload, error) {
	u := Upload{
		Filename:    r.Header.Get(api.HeaderFilename),
		Title:       strings.TrimSpace(r.Header.Get(api.HeaderTitle)),
		ContentType: r.Header.Get("Content-Type"),
		Checksum:    r.Header.Get(api.HeaderChecksum),
		Size:        r.ContentLength,
		Part:        -1,
		Body:        r.Body,
	}
	if u.Filename == "" {
		return Upload{}, &client.Error{Status: 400, Detail: api.ErrorDetail{Code: "invalid_argument", Message: "filename not specified"}}
	}
	if len(u.Title) > 200 {
		return Upload{}, &client.Error{Status: 400, Detail: api.ErrorDetail{Code: "invalid_argument", Message: "title is more than 200 symbols"}}
	}
	if !api.AllowedMediaType(u.ContentType) {
		return Upload{}, &client.Error{Status: 415, Detail: api.ErrorDetail{Code: "unsupported_media_type", Message: "file type is not supported"}}
	}
	if r.ContentLength > limit {
		return Upload{}, &client.Error{Status: 413, Detail: api.ErrorDetail{Code: "file_too_large", Message: "file too large"}}
	}
	if raw := r.Header.Get(api.HeaderPart); raw != "" {
		part, err := strconv.Atoi(raw)
		if err != nil || part < 0 {
			return Upload{}, &client.Error{Status: 400, Detail: api.ErrorDetail{Code: "invalid_argument", Message: "invalid part number"}}
		}
		u.Part = part
	}
	return u, nil
}
