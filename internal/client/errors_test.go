package client_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/client"
	"github.com/stretchr/testify/assert"
)

func TestError_ErrorAndDescribe(t *testing.T) {
	apiErr := &client.Error{
		Status: http.StatusUnauthorized,
		Detail: api.ErrorDetail{
			Code:    "unauthorized",
			Message: "invalid token",
		},
	}

	assert.Equal(t, "unauthorized: invalid token", apiErr.Error())
	assert.Equal(t, "invalid token (unauthorized)", client.Describe(apiErr))

	wrapped := fmt.Errorf("request failed: %w", apiErr)
	assert.Equal(t, "invalid token (unauthorized)", client.Describe(wrapped))

	netErr := errors.New("connection refused")
	assert.Equal(t, "gateway not reachable: connection refused", client.Describe(netErr))
}
