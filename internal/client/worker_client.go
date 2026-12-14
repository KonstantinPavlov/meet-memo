package client

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
)

const defaultWorkerTimeout = 60 * time.Second

type WorkerClient struct {
	addr  string
	token string
	http  *http.Client
}

func NewWorkerClient(addr, token string, timeout time.Duration) *WorkerClient {
	if timeout <= 0 {
		timeout = defaultWorkerTimeout
	}
	return &WorkerClient{
		addr:  addr,
		token: token,
		http:  &http.Client{Timeout: timeout},
	}
}

func (c *WorkerClient) Ask(ctx context.Context, id identity.Identity, meetingID, question string) (api.Answer, error) {
	body, err := json.Marshal(api.ChatRequest{Question: question, MeetingID: meetingID})
	if err != nil {
		return api.Answer{}, err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.addr+"/chat", bytes.NewReader(body))
	if err != nil {
		return api.Answer{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(api.HeaderToken, c.token)
	request.Header.Set(api.HeaderUserSource, id.Source)
	request.Header.Set(api.HeaderUserID, id.ExternalID)

	response, err := c.http.Do(request)
	if err != nil {
		return api.Answer{}, err
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return api.Answer{}, parseError(response)
	}
	var answer api.Answer
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		return api.Answer{}, err
	}
	return answer, nil
}
