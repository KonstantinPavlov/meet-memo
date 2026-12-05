package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
)

type Client struct {
	api      string
	basePath string
	token    string
	user     string
	http     *http.Client
}

type API interface {
	Me(ctx context.Context) (api.User, error)
	List(ctx context.Context, limit, offset int) ([]api.ListItem, error)
	Get(ctx context.Context, id string) (api.MeetingCard, error)
	Status(ctx context.Context, id string) (api.StatusView, error)
	Create(ctx context.Context, path, title string) (api.CreatedResponse, error)
	AddFile(ctx context.Context, meetingID, path string, part int) (api.AddFileResponse, error)
	Transcript(ctx context.Context, id string) (string, error)
	Summary(ctx context.Context, meetingID string) (string, error)
	Find(ctx context.Context, keyword string) ([]api.Found, error)
	Chat(ctx context.Context, meetingID, question string) (api.Answer, error)
	Retry(ctx context.Context, meetingID string) error
	Delete(ctx context.Context, meetingID string) error
}

const defaultTimeout = 30 * time.Second

func New(api, basePath, token, user string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = defaultTimeout
	}

	basePath = strings.TrimRight(strings.TrimSpace(basePath), "/")
	if basePath == "" {
		basePath = "/v1"
	}
	return &Client{
		api:      strings.TrimRight(api, "/"),
		basePath: basePath,
		token:    token,
		user:     user,
		http:     &http.Client{Timeout: timeout},
	}
}

func (c *Client) url(path string) string { return c.api + c.basePath + path }

func (c *Client) WithUser(user string) *Client {
	clone := *c
	clone.user = user
	return &clone
}

// Main client functions
func (c *Client) Me(ctx context.Context) (api.User, error) {
	var user api.User
	err := c.do(ctx, http.MethodGet, "/me", nil, 0, nil, &user)
	return user, err
}

func (c *Client) List(ctx context.Context, limit, offset int) ([]api.ListItem, error) {
	path := "/meetings?limit=" + strconv.Itoa(limit) + "&offset=" + strconv.Itoa(offset)
	var response api.ListResponse
	if err := c.do(ctx, http.MethodGet, path, nil, 0, nil, &response); err != nil {
		return nil, err
	}
	return response.Items, nil
}

func (c *Client) Get(ctx context.Context, id string) (api.MeetingCard, error) {
	var card api.MeetingCard
	err := c.do(ctx, http.MethodGet, "/meetings/"+id, nil, 0, nil, &card)
	return card, err
}

func (c *Client) Status(ctx context.Context, id string) (api.StatusView, error) {
	var status api.StatusView
	err := c.do(ctx, http.MethodGet, "/meetings/"+id+"/status", nil, 0, nil, &status)
	return status, err
}

func (c *Client) Create(ctx context.Context, path, title string) (api.CreatedResponse, error) {
	var resp api.CreatedResponse
	err := c.upload(ctx, "/meetings", path, title, -1, &resp)
	return resp, err
}

func (c *Client) AddFile(ctx context.Context, meetingID, path string, part int) (api.AddFileResponse, error) {
	var resp api.AddFileResponse
	err := c.upload(ctx, "/meetings/"+meetingID+"/files", path, "", part, &resp)
	return resp, err
}

func (c *Client) Transcript(ctx context.Context, id string) (string, error) {
	var text api.TextResponse
	err := c.do(ctx, http.MethodGet, "/meetings/"+id+"/transcript", nil, 0, nil, &text)
	return text.Text, err
}

func (c *Client) Summary(ctx context.Context, meetingID string) (string, error) {
	var text api.TextResponse
	err := c.do(ctx, http.MethodGet, "/meetings/"+meetingID+"/summary", nil, 0, nil, &text)
	return text.Text, err
}

func (c *Client) Find(ctx context.Context, keyword string) ([]api.Found, error) {
	path := "/search?q=" + url.QueryEscape(keyword)
	var resp api.FindResponse
	if err := c.do(ctx, http.MethodGet, path, nil, 0, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

func (c *Client) Chat(ctx context.Context, meetingID, question string) (api.Answer, error) {
	request := api.ChatRequest{Question: question}
	if meetingID != "" {
		request.MeetingID = meetingID
	}

	body, err := json.Marshal(request)
	if err != nil {
		return api.Answer{}, err
	}
	var answer api.Answer
	err = c.do(ctx, http.MethodPost, "/chat", strings.NewReader(string(body)), int64(len(body)), map[string]string{
		"Content-Type": "application/json",
	}, &answer)
	return answer, err
}

func (c *Client) Retry(ctx context.Context, meetingID string) error {
	return c.do(ctx, http.MethodPost, "/meetings/"+meetingID+"/retry", nil, 0, nil, nil)
}

func (c *Client) Delete(ctx context.Context, meetingID string) error {
	return c.do(ctx, http.MethodDelete, "/meetings/"+meetingID, nil, 0, nil, nil)
}

// usefull staff
func (c *Client) do(
	ctx context.Context,
	method, path string,
	body io.Reader,
	contentLenght int64,
	headers map[string]string,
	out any,
) error {
	request, err := http.NewRequestWithContext(ctx, method, c.url(path), body)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Accept", "application/json")
	if c.user != "" {
		request.Header.Set(api.HeaderUserID, c.user)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	if contentLenght >= 0 {
		request.ContentLength = contentLenght
	}
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return parseError(response)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(response.Body).Decode(out)
}

func (c *Client) upload(
	ctx context.Context,
	path, filePath, title string,
	part int,
	out any,
) error {
	file, size, checksum, contentType, err := prepareFile(filePath)
	if err != nil {
		return err
	}
	defer file.Close()
	headers := map[string]string{
		api.HeaderFilename: filepath.Base(filePath),
		api.HeaderChecksum: checksum,
		"Content-Type":     contentType,
	}
	if title != "" {
		headers[api.HeaderTitle] = title
	}
	if part >= 0 {
		headers[api.HeaderPart] = strconv.Itoa(part)
	}

	return c.do(ctx, http.MethodPost, path, file, size, headers, out)
}

func prepareFile(path string) (*os.File, int64, string, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, "", "", err
	}
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		file.Close()
		return nil, 0, "", "", err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, 0, "", "", err
	}
	return file, size, hex.EncodeToString(hash.Sum(nil)), api.ContentTypeForFilename(path), nil
}
