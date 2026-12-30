package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Replica is one container of a service, as GET /services reports it.
type Replica struct {
	ID        string     `json:"id"`
	Health    string     `json:"health"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

// ServiceJob is the newest deploy job of a service.
type ServiceJob struct {
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	ImageTag   string     `json:"image_tag"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// Commit is the commit the job's image was built from, as the deploy sent it; absent when none was sent.
	Commit *Commit `json:"commit,omitempty"`
	// Failure is why a failed job failed: the kind and the fix.
	Failure *ServiceJobFailure `json:"failure,omitempty"`
	// HasContainerLog is true when `rollhook logs <id> --container` has output to show.
	HasContainerLog bool `json:"has_container_log,omitempty"`
}

// ServiceJobFailure is the kind and hint of a failed job, as GET /services reports them.
type ServiceJobFailure struct {
	Kind string `json:"kind"`
	Hint string `json:"hint"`
}

// Service is one entry of GET /services.
type Service struct {
	Project    string      `json:"project"`
	Service    string      `json:"service"`
	Image      string      `json:"image"`
	Version    string      `json:"version"`
	Digest     string      `json:"digest"`
	State      string      `json:"state"`
	Replicas   []Replica   `json:"replicas"`
	LastJob    *ServiceJob `json:"last_job,omitempty"`
	RollbackTo []string    `json:"rollback_to"`
}

// ContainerFailure is the new container a failed rollout gave up on.
type ContainerFailure struct {
	ID           string `json:"id"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	HealthOutput string `json:"health_output,omitempty"`
}

// Failure is why a job failed: a kind to branch on, the message, one sentence naming the fix.
type Failure struct {
	Kind      string            `json:"kind"`
	Message   string            `json:"message"`
	Hint      string            `json:"hint"`
	Container *ContainerFailure `json:"container,omitempty"`
}

// Job is one entry of GET /jobs and the body of GET /jobs/{id}.
type Job struct {
	ID          string    `json:"id"`
	App         string    `json:"app"`
	Status      string    `json:"status"`
	ImageTag    string    `json:"image_tag"`
	Trigger     string    `json:"trigger,omitempty"`
	Commit      *Commit   `json:"commit,omitempty"`
	ComposePath *string   `json:"compose_path,omitempty"`
	Service     *string   `json:"service,omitempty"`
	Project     *string   `json:"project,omitempty"`
	Error       *string   `json:"error,omitempty"`
	Failure     *Failure  `json:"failure,omitempty"`
	TraceID     string    `json:"trace_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (j Job) finished() bool { return j.Status == "success" || j.Status == "failed" }

// isOtherJob reports whether a job the server returned is of another service, project or compose file than the
// question names (an empty service, project or compose path is not asked). A field the job does not record is not held
// against the question: a job from before the server recorded it has none.
func isOtherJob(j Job, project, service, composePath string) bool {
	switch {
	case service != "" && j.Service != nil && *j.Service != service:
		return true
	case project != "" && j.Project != nil && *j.Project != project:
		return true
	case composePath != "" && j.ComposePath != nil && *j.ComposePath != composePath:
		return true
	}
	return false
}

// Commit is the commit an image was built from: what ship sends with its deploy, and what a job or a service reports.
type Commit struct {
	SHA     string `json:"sha,omitempty"`
	Message string `json:"message,omitempty"`
	Author  string `json:"author,omitempty"`
	URL     string `json:"url,omitempty"`
}

// DeployResult is the body of POST /deploy?async=true.
type DeployResult struct {
	JobID  string  `json:"job_id"`
	App    string  `json:"app"`
	Status string  `json:"status"`
	Error  *string `json:"error,omitempty"`
}

// Problem is one thing that stands in the way of a deploy, as the dry run and validate report it.
type Problem struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
}

// DryRunResult is the body of POST /deploy/check.
type DryRunResult struct {
	OK          bool      `json:"ok"`
	Service     string    `json:"service"`
	ComposePath string    `json:"compose_path"`
	Current     string    `json:"current"`
	Next        string    `json:"next"`
	Problems    []Problem `json:"problems"`
}

// RollbackResult is the body of POST /rollback?async=true.
type RollbackResult struct {
	JobID    string  `json:"job_id"`
	App      string  `json:"app"`
	ImageTag string  `json:"image_tag"`
	Status   string  `json:"status"`
	Error    *string `json:"error,omitempty"`
}

// apiError is a non-2xx answer of the server.
type apiError struct {
	status int
	path   string
	detail string
	body   []byte // the answer itself: /health and /ready say what is wrong in a 503
}

func (e *apiError) Error() string {
	return fmt.Sprintf("%s answered %d: %s", e.path, e.status, e.detail)
}

// networkError is a request that got no answer.
type networkError struct{ err error }

func (e *networkError) Error() string { return e.err.Error() }
func (e *networkError) Unwrap() error { return e.err }

// decodeError is a 2xx answer this CLI cannot read: the server speaks another version of the API.
type decodeError struct {
	path string
	err  error
}

func (e *decodeError) Error() string {
	return fmt.Sprintf("%s returned a body this CLI cannot read: %v", e.path, e.err)
}

// requestTimeout bounds every request that is not a log stream.
const requestTimeout = 30 * time.Second

// Client talks to one RollHook server with one bearer token.
type Client struct {
	base  string
	token string
	agent string
	httpc *http.Client
}

func newClient(base, token, version string) *Client {
	httpc := &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: requestTimeout,
	}}
	return &Client{base: strings.TrimRight(base, "/"), token: token, agent: "rollhook-cli/" + version, httpc: httpc}
}

func (c *Client) newRequest(ctx context.Context, method, path string, query url.Values, body any) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(raw)
	}
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", c.agent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// A caller that is itself in a trace (a CI step, a wrapper) passes it on in TRACEPARENT:
	// the server's spans for this request then join it.
	if tp := os.Getenv("TRACEPARENT"); traceparentPattern.MatchString(tp) {
		req.Header.Set("traceparent", tp)
		if ts := os.Getenv("TRACESTATE"); ts != "" {
			req.Header.Set("tracestate", ts)
		}
	}
	return req, nil
}

// traceparentPattern is the W3C Trace Context traceparent header; anything else is not sent.
var traceparentPattern = regexp.MustCompile(`^[0-9a-f]{2}-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)

// do sends one request and decodes a 2xx JSON body into out (nil: ignore the body). A *string
// out asks for plain text and takes the body as it is.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := c.newRequest(ctx, method, path, query, body)
	if err != nil {
		return err
	}
	text, plain := out.(*string)
	if plain {
		req.Header.Set("Accept", "text/plain")
	}
	res, err := c.httpc.Do(req)
	if err != nil {
		return &networkError{err}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return &networkError{err}
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return &apiError{status: res.StatusCode, path: path, detail: errorDetail(res.StatusCode, raw), body: raw}
	}
	if out == nil {
		return nil
	}
	if plain {
		*text = string(raw)
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &decodeError{path: path, err: err}
	}
	return nil
}

// errorDetail reads the problem document huma answers with, else the status text.
func errorDetail(status int, raw []byte) string {
	var problem struct {
		Detail string `json:"detail"`
		Title  string `json:"title"`
	}
	if json.Unmarshal(raw, &problem) == nil {
		if problem.Detail != "" {
			return problem.Detail
		}
		if problem.Title != "" {
			return problem.Title
		}
	}
	return strings.ToLower(http.StatusText(status))
}

// services lists the services, or only those of name when it is set: "service", or "project/service".
// A server that predates the filter ignores it and answers every service.
func (c *Client) services(ctx context.Context, name string) ([]Service, error) {
	var query url.Values
	if name != "" {
		query = url.Values{}
		if project, service, ok := strings.Cut(name, "/"); ok {
			query.Set("project", project)
			name = service
		}
		query.Set("service", name)
	}
	var out []Service
	if err := c.do(ctx, http.MethodGet, "/services", query, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// serverHealth is the body of GET /health.
type serverHealth struct {
	Status  string `json:"status"`
	Version string `json:"version"`
}

// serverReady is the body of GET /ready.
type serverReady struct {
	Status string `json:"status"`
	Docker string `json:"docker"`
}

// whoami is the body of GET /whoami.
type whoami struct {
	Kind  string `json:"kind"`
	Scope string `json:"scope"`
	Name  string `json:"name"`
	// Platform is the server's Docker os/arch; "" from a server that predates the field or whose Docker is silent.
	Platform string `json:"platform"`
}

// probe reads /health or /ready, whose 503 carries the same body as their 200 and names the fault. valid says whether
// a body is that answer: a 503 of the proxy in front of a stopped server is not.
func (c *Client) probe(ctx context.Context, path string, out any, valid func() bool) error {
	err := c.do(ctx, http.MethodGet, path, nil, nil, out)
	var ae *apiError
	if errors.As(err, &ae) && ae.status == http.StatusServiceUnavailable && json.Unmarshal(ae.body, out) == nil && valid() {
		return nil
	}
	if err == nil && !valid() {
		return &decodeError{path: path, err: errors.New("it has no status")}
	}
	return err
}

func (c *Client) health(ctx context.Context) (serverHealth, error) {
	var out serverHealth
	err := c.probe(ctx, "/health", &out, func() bool { return out.Status != "" })
	return out, err
}

func (c *Client) ready(ctx context.Context) (serverReady, error) {
	var out serverReady
	err := c.probe(ctx, "/ready", &out, func() bool { return out.Docker != "" })
	return out, err
}

func (c *Client) whoami(ctx context.Context) (whoami, error) {
	var out whoami
	err := c.do(ctx, http.MethodGet, "/whoami", nil, nil, &out)
	return out, err
}

// jobsQuery is what GET /jobs filters by; an empty field keeps everything.
type jobsQuery struct {
	app, service, composePath, project, status string
	limit                                      int
}

func (c *Client) jobs(ctx context.Context, f jobsQuery) ([]Job, error) {
	q := url.Values{}
	if f.app != "" {
		q.Set("app", f.app)
	}
	if f.service != "" {
		q.Set("service", f.service)
	}
	if f.composePath != "" {
		q.Set("compose_path", f.composePath)
	}
	if f.project != "" {
		q.Set("project", f.project)
	}
	status, limit := f.status, f.limit
	if status != "" {
		q.Set("status", status)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprint(limit))
	}
	var out []Job
	if err := c.do(ctx, http.MethodGet, "/jobs", q, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ReplicaLogs is the end of one replica's output, as GET /services/{project}/{service}/logs reports it.
type ReplicaLogs struct {
	ID        string   `json:"id"`
	Lines     []string `json:"lines"`
	Truncated bool     `json:"truncated,omitempty"`
	Error     string   `json:"error,omitempty"`
}

// ServiceLogs is the body of GET /services/{project}/{service}/logs.
type ServiceLogs struct {
	Project  string        `json:"project"`
	Service  string        `json:"service"`
	Replicas []ReplicaLogs `json:"replicas"`
}

// serviceLogs reads the last tail lines of each running replica of a service.
func (c *Client) serviceLogs(ctx context.Context, project, service string, tail int) (ServiceLogs, error) {
	q := url.Values{}
	if tail > 0 {
		q.Set("tail", fmt.Sprint(tail))
	}
	var out ServiceLogs
	err := c.do(ctx, http.MethodGet, "/services/"+url.PathEscape(project)+"/"+url.PathEscape(service)+"/logs", q, nil, &out)
	return out, err
}

func (c *Client) job(ctx context.Context, id string) (Job, error) {
	var out Job
	err := c.do(ctx, http.MethodGet, "/jobs/"+url.PathEscape(id), nil, nil, &out)
	return out, err
}

// containerLogs reads GET /jobs/{id}/container-logs: the saved output of the containers a
// failed rollout rolled back, as plain text.
func (c *Client) containerLogs(ctx context.Context, id string) (string, error) {
	var out string
	err := c.do(ctx, http.MethodGet, "/jobs/"+url.PathEscape(id)+"/container-logs", nil, nil, &out)
	return out, err
}

type deployRequest struct {
	ImageTag string `json:"image_tag"`
	Project  string `json:"project,omitempty"`
	Service  string `json:"service,omitempty"`
	// Commit is sent with POST /deploy only: POST /deploy/check takes no commit, so ship sets it after the check.
	Commit *Commit `json:"commit,omitempty"`
}

// deploy queues a deploy and returns at once with the job.
func (c *Client) deploy(ctx context.Context, req deployRequest) (DeployResult, error) {
	var out DeployResult
	err := c.do(ctx, http.MethodPost, "/deploy", url.Values{"async": {"true"}}, req, &out)
	return out, err
}

// deployDryRun asks what the deploy would run into; no job is created. It needs only a read token.
func (c *Client) deployDryRun(ctx context.Context, req deployRequest) (DryRunResult, error) {
	var out DryRunResult
	err := c.do(ctx, http.MethodPost, "/deploy/check", nil, req, &out)
	if out.Problems == nil {
		out.Problems = []Problem{}
	}
	return out, err
}

type rollbackRequest struct {
	Service string `json:"service"`
	Project string `json:"project,omitempty"`
	To      string `json:"to,omitempty"`
}

// rollback queues a rollback and returns at once with the job.
func (c *Client) rollback(ctx context.Context, req rollbackRequest) (RollbackResult, error) {
	var out RollbackResult
	err := c.do(ctx, http.MethodPost, "/rollback", url.Values{"async": {"true"}}, req, &out)
	return out, err
}

// sseDone is what the server ends a finished job's log stream with.
const sseDone = "[DONE]"

// streamLogs reads the job's log as server-sent events and calls onLine for each line until the server ends the stream
// with [DONE]. A stream that stops any other way (the connection broke, ctx ended) returns the error, if there was one.
func (c *Client) streamLogs(ctx context.Context, id string, onLine func(string)) error {
	path := "/jobs/" + url.PathEscape(id) + "/logs"
	req, err := c.newRequest(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	res, err := c.httpc.Do(req)
	if err != nil {
		return &networkError{err}
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return &apiError{status: res.StatusCode, path: path, detail: errorDetail(res.StatusCode, raw)}
	}
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimPrefix(data, " ")
		if data == sseDone {
			return nil
		}
		onLine(data)
	}
	if err := sc.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return &networkError{err}
	}
	return nil
}
