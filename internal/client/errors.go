package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
)

func Describe(err error) string {
	var fault *api.Fault
	if errors.As(err, &fault) {
		return fault.Message + " (" + fault.Code + ")"
	}
	return "gateway not reachable: " + err.Error()
}

const maxErrorBody = 64 << 10

func parseError(resp *http.Response) error {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil {
		return invalidResponse(resp.StatusCode)
	}
	var body api.ErrorBody
	if err := json.Unmarshal(raw, &body); err != nil || body.Error.Code == "" {
		return invalidResponse(resp.StatusCode)
	}
	return &api.Fault{
		Code:       body.Error.Code,
		Message:    body.Error.Message,
		Details:    body.Error.Details,
		HTTPStatus: resp.StatusCode,
	}
}

func invalidResponse(statusCode int) *api.Fault {
	return &api.Fault{
		Code:       "invalid_response",
		Message:    fmt.Sprintf("gateway response %d", statusCode),
		HTTPStatus: statusCode,
	}
}
