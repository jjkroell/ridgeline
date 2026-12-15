// Package github is the little of GitHub's REST API Ridgeline uses: opening an
// issue for a suggestion an admin approved, opening a pull request for a
// suggested text edit, and reading them back to see whether they were closed
// or merged. It needs a fine-grained personal access token for the one
// repository with Issues, Contents and Pull requests: read and write.
package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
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
	return c.doRepo(ctx, method, path, body, out)
}

// doRepo calls /repos/<repo><path>.
func (c *Client) doRepo(ctx context.Context, method, path string, body any, out any) error {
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

// --- Files and pull requests, for suggested text edits ---

// DefaultBranch is the repository's main branch name.
func (c *Client) DefaultBranch(ctx context.Context) (string, error) {
	var out struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.doRepo(ctx, http.MethodGet, "", nil, &out); err != nil {
		return "", err
	}
	return out.DefaultBranch, nil
}

// File is one file's text and its blob sha (needed to update it).
type File struct {
	Text string
	SHA  string
}

// GetFile reads a text file at ref (a branch or commit).
func (c *Client) GetFile(ctx context.Context, path, ref string) (File, error) {
	var out struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		SHA      string `json:"sha"`
	}
	if err := c.do(ctx, http.MethodGet, "/contents/"+escapePath(path)+"?ref="+url.QueryEscape(ref), nil, &out); err != nil {
		return File{}, err
	}
	if out.Encoding != "base64" {
		return File{}, fmt.Errorf("github: %s: unexpected encoding %q (file too large?)", path, out.Encoding)
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(out.Content, "\n", ""))
	if err != nil {
		return File{}, err
	}
	return File{Text: string(b), SHA: out.SHA}, nil
}

// BranchSHA is the commit a branch points at.
func (c *Client) BranchSHA(ctx context.Context, branch string) (string, error) {
	var out struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	err := c.do(ctx, http.MethodGet, "/git/ref/heads/"+escapePath(branch), nil, &out)
	return out.Object.SHA, err
}

// CreateBranch makes branch at commit sha.
func (c *Client) CreateBranch(ctx context.Context, branch, sha string) error {
	var out map[string]any
	return c.do(ctx, http.MethodPost, "/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": sha}, &out)
}

// UpdateFile commits new text for path on branch; sha is the blob being replaced.
func (c *Client) UpdateFile(ctx context.Context, path, branch, text, sha, message string) error {
	var out map[string]any
	return c.do(ctx, http.MethodPut, "/contents/"+escapePath(path), map[string]string{
		"message": message, "content": base64.StdEncoding.EncodeToString([]byte(text)), "sha": sha, "branch": branch,
	}, &out)
}

// Pull is what Ridgeline needs to know about a pull request.
type Pull struct {
	Number int    `json:"number"`
	URL    string `json:"html_url"`
	State  string `json:"state"` // open, closed
	Merged bool   `json:"merged"`
}

// CreatePull opens a pull request from head into base.
func (c *Client) CreatePull(ctx context.Context, title, body, head, base string) (Pull, error) {
	var out Pull
	err := c.do(ctx, http.MethodPost, "/pulls", map[string]any{"title": title, "body": body, "head": head, "base": base}, &out)
	return out, err
}

// GetPull reads a pull request's state.
func (c *Client) GetPull(ctx context.Context, number int) (Pull, error) {
	var out Pull
	err := c.do(ctx, http.MethodGet, fmt.Sprintf("/pulls/%d", number), nil, &out)
	return out, err
}

// AddLabels puts labels on an issue or pull request.
func (c *Client) AddLabels(ctx context.Context, number int, labels []string) error {
	var out any
	return c.do(ctx, http.MethodPost, fmt.Sprintf("/issues/%d/labels", number), map[string]any{"labels": labels}, &out)
}

// escapePath escapes each segment of a repository path ("web/src/+page.svelte").
func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}
