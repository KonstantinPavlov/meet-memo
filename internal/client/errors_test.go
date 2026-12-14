package client

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/stretchr/testify/assert"
)

func TestError_ErrorAndDescribe(t *testing.T) {
	apiErr := &Error{
		Status: http.StatusUnauthorized,
		Detail: api.ErrorDetail{
			Code:    "unauthorized",
			Message: "invalid token",
		},
	}

	assert.Equal(t, "unauthorized: invalid token", apiErr.Error())
	assert.Equal(t, "invalid token (unauthorized)", Describe(apiErr))

	wrapped := fmt.Errorf("request failed: %w", apiErr)
	assert.Equal(t, "invalid token (unauthorized)", Describe(wrapped))

	netErr := errors.New("connection refused")
	assert.Equal(t, "gateway not reachable: connection refused", Describe(netErr))
}
