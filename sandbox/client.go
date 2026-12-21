// Package sandbox is a client for the sandboxes of one Mirantis Agent Platform project.
package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Sandbox struct {
	ID     string            `json:"id"`
	State  string            `json:"state"`
	Labels map[string]string `json:"labels"`
}

// Finished reports whether the sandbox no longer runs its main command.
func (s Sandbox) Finished() bool {
	switch s.State {
	case "completed", "error", "stopped":
		return true
	}
	return false
}

type Client struct {
	sandboxesURL string
	token        string
	http         *http.Client
}

func NewClient(baseURL, projectID, token string) *Client {
	return &Client{
		sandboxesURL: fmt.Sprintf("%s/v1/projects/%s/sandboxes", strings.TrimRight(baseURL, "/"), projectID),
		token:        token,
		http:         &http.Client{Timeout: time.Minute},
	}
}

// Create creates a sandbox from a sandbox spec, as the platform API takes it.
func (c *Client) Create(ctx context.Context, spec map[string]any) (Sandbox, error) {
	var created Sandbox
	err := c.do(ctx, http.MethodPost, c.sandboxesURL, spec, &created)
	return created, err
}

func (c *Client) List(ctx context.Context) ([]Sandbox, error) {
	var list struct {
		Sandboxes []Sandbox `json:"sandboxes"`
	}
	err := c.do(ctx, http.MethodGet, c.sandboxesURL, nil, &list)
	return list.Sandboxes, err
}

// Delete deletes the sandbox and its volume. A sandbox that is already gone is not an error.
func (c *Client) Delete(ctx context.Context, id string) error {
	err := c.do(ctx, http.MethodDelete, c.sandboxesURL+"/"+id, nil, nil)
	if errors.Is(err, errNotFound) {
		return nil
	}
	return err
}

var errNotFound = errors.New("not found")

func (c *Client) do(ctx context.Context, method, url string, body, into any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%s %s: %w", method, url, errNotFound)
	}
	if resp.StatusCode >= 300 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s %s: %s: %s", method, url, resp.Status, bytes.TrimSpace(detail))
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(into)
}
