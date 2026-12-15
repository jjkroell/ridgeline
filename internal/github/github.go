// Package github is the little of GitHub's REST API Ridgeline uses: opening an
// issue for a suggestion an admin approved, and reading it back to see whether
// it has been closed. It needs a token allowed to read and write issues on the
// one repository (a fine-grained personal access token, Issues: read and
// write), nothing more.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client talks to one repository.
type Client struct {
	token, repo, base string
	http              *http.Client
}

// New returns a client for repo ("owner/name"), or nil when token or repo is
// empty (suggestions then stay in the admin inbox). base overrides
// https://api.github.com (tests).
func New(token, repo, base string) *Client {
	token, repo = strings.TrimSpace(token), strings.Trim(strings.TrimSpace(repo), "/")
	if token == "" || strings.Count(repo, "/") != 1 {
		return nil
	}
	if base == "" {
		base = "https://api.github.com"
	}
	return &Client{token: token, repo: repo, base: strings.TrimRight(base, "/"), http: &http.Client{Timeout: 20 * time.Second}}
}

// Repo is "owner/name".
func (c *Client) Repo() string { return c.repo }

// Issue is what Ridgeline needs to know about one.
type Issue struct {
	Number      int    `json:"number"`
	URL         string `json:"html_url"`
	State       string `json:"state"`        // open, closed
	StateReason string `json:"state_reason"` // completed, not_planned, reopened, duplicate…
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/repos/"+c.repo+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "ridgeline")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Message == "" {
			e.Message = http.StatusText(res.StatusCode)
		}
		return fmt.Errorf("github: %s (HTTP %d)", e.Message, res.StatusCode)
	}
	return json.Unmarshal(data, out)
}

// CreateIssue opens an issue. Labels that don't exist yet are created by
// GitHub, given a token that can write to the repository.
func (c *Client) CreateIssue(ctx context.Context, title, body string, labels []string) (Issue, error) {
	var out Issue
	err := c.do(ctx, http.MethodPost, "/issues", map[string]any{"title": title, "body": body, "labels": labels}, &out)
	return out, err
}

// GetIssue reads an issue's current state.
func (c *Client) GetIssue(ctx context.Context, number int) (Issue, error) {
	var out Issue
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/issues/%d", number), nil, &out)
	return out, err
}
