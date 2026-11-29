package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
)

type Error struct {
	Status int
	Detail api.ErrorDetail
}

func (e *Error) Error() string { return e.Detail.Code + ": " + e.Detail.Message }

func Describe(err error) string {
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr.Detail.Message + " (" + apiErr.Detail.Code + ")"
	}
	return "gateway not reachable: " + err.Error()
}

const maxErrorBody = 64 << 10

func parseError(resp *http.Response) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil {
		return &Error{
			Status: resp.StatusCode,
			Detail: api.ErrorDetail{
				Code:    "invalid_response",
				Message: fmt.Sprintf("gateway reponse %d", resp.StatusCode),
			},
		}
	}
	var body api.ErrorBody
	if err := json.Unmarshal(raw, &body); err != nil || body.Error.Code == "" {
		return &Error{
			Status: resp.StatusCode,
			Detail: api.ErrorDetail{
				Code:    "invalid_response",
				Message: fmt.Sprintf("gateway reponse %d", resp.StatusCode),
			},
		}
	}
	return &Error{
		Status: resp.StatusCode,
		Detail: body.Error,
	}
}
