package api

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/jkrumm/rollhook/internal/db"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/token"
)

// jobVisible reports whether the caller may read job. Access-token callers see
// every job; deploy-token callers only see jobs whose image repository is the
// one they are scoped to — the same binding POST /deploy enforces.
func jobVisible(ctx context.Context, job *db.Job) bool {
	scope, scoped := token.DeployFromContext(ctx)
	return !scoped || dockerpkg.RepoFromRef(job.ImageTag) == scope.Repo
}

// redactForCaller drops what only an operator may read from job. A deploy token belongs to a
// CI run, whose log is public for a public repository, and the health check output of a failed
// container is the app's own output, which can hold secrets: the token sees the kind, message,
// hint, container ID and exit code, never the output (see GET /jobs/{id}/container-logs).
func redactForCaller(ctx context.Context, job db.Job) db.Job {
	if _, scoped := token.DeployFromContext(ctx); !scoped || job.Failure == nil || job.Failure.Container == nil {
		return job
	}
	failure := *job.Failure
	container := *failure.Container
	container.HealthOutput = ""
	failure.Container = &container
	job.Failure = &failure
	return job
}

// ambiguousJobError means a job ID prefix matched more than one job.
type ambiguousJobError struct {
	prefix string
	ids    []string
}

func (e *ambiguousJobError) Error() string {
	return fmt.Sprintf("%d jobs start with %q (%s): give more characters", len(e.ids), e.prefix, strings.Join(e.ids, ", "))
}

// resolveJob finds the job id names: an exact ID, else a prefix of db.MinIDPrefix or more
// characters that exactly one job visible to the caller starts with. It returns nil for no
// match and an *ambiguousJobError for several, so a deploy token never learns of a job outside its scope.
func resolveJob(ctx context.Context, store *db.Store, id string) (*db.Job, error) {
	job, err := store.Get(id)
	if err != nil {
		return nil, err
	}
	if job != nil {
		if jobVisible(ctx, job) {
			return job, nil
		}
		return nil, nil
	}
	if len(id) < db.MinIDPrefix {
		return nil, nil
	}
	matches, err := store.ByPrefix(id, 20)
	if err != nil {
		return nil, err
	}
	var visible []db.Job
	for _, m := range matches {
		if jobVisible(ctx, &m) {
			visible = append(visible, m)
		}
	}
	switch len(visible) {
	case 0:
		return nil, nil
	case 1:
		return &visible[0], nil
	}
	ids := make([]string, len(visible))
	for i, m := range visible {
		ids[i] = m.ID
	}
	return nil, &ambiguousJobError{prefix: strings.ToLower(id), ids: ids}
}

// jobLookupError turns a failed or empty resolveJob into the problem a huma handler returns.
func jobLookupError(id string, job *db.Job, err error) error {
	var amb *ambiguousJobError
	switch {
	case errors.As(err, &amb):
		return huma.NewError(http.StatusConflict, amb.Error())
	case err != nil:
		slog.Error("job lookup failed", "job", id, "error", err)
		return huma.NewError(http.StatusInternalServerError, err.Error())
	case job == nil:
		return huma.NewError(http.StatusNotFound, fmt.Sprintf("job %q not found", id))
	}
	return nil
}

type listJobsInput struct {
	App         string `query:"app" doc:"Filter by app name (the image name)"`
	Service     string `query:"service" doc:"Filter by Compose service (the com.docker.compose.service label discovery recorded on the job)"`
	ComposePath string `query:"compose_path" doc:"Filter by the compose file discovery recorded on the job: with service, one service of one project"`
	Project     string `query:"project" doc:"Filter by the Compose project discovery recorded on the job; a job that records none matches any project"`
	Status      string `query:"status" doc:"Filter by status: queued, running, success, or failed"`
	Limit       int    `query:"limit" doc:"Maximum results to return (default 50, at most 200)"`
}

type listJobsOutput struct {
	Body []db.Job
}

type getJobInput struct {
	ID string `path:"id" doc:"Job UUID returned by POST /deploy, or a prefix of 4 or more characters that one job starts with"`
}

type getJobOutput struct {
	Body db.Job
}

type getContainerLogsInput struct {
	ID string `path:"id" doc:"Job UUID returned by POST /deploy, or a prefix of 4 or more characters that one job starts with"`
}

type getContainerLogsOutput struct {
	ContentType string `header:"Content-Type"`
	Body        []byte
}

// RegisterJobsAPI registers the GET /jobs, GET /jobs/{id} and GET /jobs/{id}/container-logs handlers via huma.
// The SSE stream endpoint /jobs/{id}/logs is registered separately via StreamLogsHandler.
func RegisterJobsAPI(humaAPI huma.API, store *db.Store, dataDir string) {
	validStatuses := map[string]bool{
		string(db.StatusQueued):  true,
		string(db.StatusRunning): true,
		string(db.StatusSuccess): true,
		string(db.StatusFailed):  true,
	}

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-jobs",
		Method:      http.MethodGet,
		Path:        "/jobs",
		Summary:     "List deployment jobs",
		Description: "Returns deployment jobs ordered newest-first. Supports optional filters by app name (the image name), Compose service, compose file, Compose project and status. Default limit is 50, at most 200.",
		Tags:        []string{"Jobs"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(_ context.Context, input *listJobsInput) (*listJobsOutput, error) {
		if input.Status != "" && !validStatuses[input.Status] {
			return nil, huma.NewError(http.StatusBadRequest,
				fmt.Sprintf("invalid status %q: must be one of queued, running, success, failed", input.Status))
		}
		jobs, err := store.ListFiltered(db.JobFilter{App: input.App, Service: input.Service, ComposePath: input.ComposePath, Project: input.Project, Status: input.Status}, input.Limit)
		if err != nil {
			return nil, huma.NewError(http.StatusInternalServerError, err.Error())
		}
		if jobs == nil {
			jobs = []db.Job{}
		}
		out := &listJobsOutput{}
		out.Body = jobs
		return out, nil
	})

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-job-container-logs",
		Method:      http.MethodGet,
		Path:        "/jobs/{id}/container-logs",
		Summary:     "Get the output of the containers a failed rollout rolled back",
		Description: "Returns plain text: for each new container the rollout removed, its state, exit code, last healthcheck output and last log lines (at most 200 lines, 64 KB), saved before the rollback removed it. 404 when the job has none: it succeeded, it failed before a container started, or log retention removed the file. Requires an access token; deploy tokens get 403, because an app's crash output can hold secrets. The output is never part of GET /jobs/{id}/logs.",
		Tags:        []string{"Jobs"},
		Security:    []map[string][]string{{"bearer": {}}},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "Container output as plain text",
				Headers:     map[string]*huma.Param{"Content-Type": {Schema: &huma.Schema{Type: "string"}}},
				Content:     map[string]*huma.MediaType{"text/plain": {Schema: &huma.Schema{Type: "string"}}},
			},
		},
	}, func(ctx context.Context, input *getContainerLogsInput) (*getContainerLogsOutput, error) {
		job, err := resolveJob(ctx, store, input.ID)
		if lookupErr := jobLookupError(input.ID, job, err); lookupErr != nil {
			return nil, lookupErr
		}
		raw, err := os.ReadFile(db.ContainerLogPath(dataDir, job.ID))
		if err != nil {
			if os.IsNotExist(err) {
				return nil, huma.NewError(http.StatusNotFound, fmt.Sprintf("job %q has no container log: it did not fail in a rollout, or log retention removed it", input.ID))
			}
			return nil, huma.NewError(http.StatusInternalServerError, err.Error())
		}
		out := &getContainerLogsOutput{}
		out.ContentType = "text/plain; charset=utf-8"
		out.Body = raw
		return out, nil
	})

	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-job",
		Method:      http.MethodGet,
		Path:        "/jobs/{id}",
		Summary:     "Get job by ID",
		Description: "Returns a single deployment job by ID, or by a prefix of 4 or more characters: one match answers, several answer 409 naming each, none 404. compose_path, service and project are set once the service is known: at once for a rollback and a deploy token, else after discovery; error and failure are set only when status is failed; a deploy token does not receive failure.container.health_output.",
		Tags:        []string{"Jobs"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, input *getJobInput) (*getJobOutput, error) {
		// Out-of-scope jobs are reported as missing so their existence does not leak.
		job, err := resolveJob(ctx, store, input.ID)
		if lookupErr := jobLookupError(input.ID, job, err); lookupErr != nil {
			return nil, lookupErr
		}
		out := &getJobOutput{}
		out.Body = redactForCaller(ctx, *job)
		return out, nil
	})
}

func isTerminal(status db.JobStatus) bool {
	return status == db.StatusSuccess || status == db.StatusFailed
}

// LogFeed tells a log stream that its job wrote a line or finished: jobs.LogFeed.
type LogFeed interface {
	// Subscribe returns a channel that receives after the job's next news, and ends the subscription.
	Subscribe(jobID string) (wake <-chan struct{}, unsubscribe func())
}

// streamKeepAlive is the longest a log stream stays silent before it writes a keep-alive comment.
const streamKeepAlive = 15 * time.Second

// StreamLogsHandler returns an http.HandlerFunc that streams job logs as SSE.
// Register this directly on Chi (not through huma) to avoid response wrapping.
//
// The stream reads what the log file holds, then waits for the feed to say the job wrote
// more or finished. A finished job is read once and ends with [DONE].
func StreamLogsHandler(store *db.Store, dataDir string, feed LogFeed) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		job, err := resolveJob(r.Context(), store, chi.URLParam(r, "id"))
		var amb *ambiguousJobError
		if errors.As(err, &amb) {
			http.Error(w, amb.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			slog.Error("job lookup failed", "job", chi.URLParam(r, "id"), "error", err)
			http.Error(w, "job lookup failed", http.StatusInternalServerError)
			return
		}
		if job == nil {
			http.NotFound(w, r)
			return
		}
		id := job.ID

		// Subscribed before the job is read again, so a job that finishes in between wakes the loop below.
		wake, unsubscribe := feed.Subscribe(id)
		defer unsubscribe()
		if current, getErr := store.Get(id); getErr == nil && current != nil {
			job = current
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")

		// The client sees the stream open before the job has written anything.
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		keepAlive := time.NewTicker(streamKeepAlive)
		defer keepAlive.Stop()

		send := func(line string) {
			fmt.Fprintf(w, "data: %s\n\n", line)
			flusher.Flush()
		}

		var (
			logFile *os.File
			reader  *bufio.Reader
			pending string // the start of a line whose end has not been written yet
		)
		defer func() {
			if logFile != nil {
				logFile.Close()
			}
		}()
		for {
			// The status is read before the file: a job that is finished here has written all its lines.
			finished := isTerminal(job.Status)

			if reader == nil {
				if f, openErr := os.Open(db.LogPath(dataDir, id)); openErr == nil {
					logFile, reader = f, bufio.NewReader(f)
				}
			}
			if reader == nil && finished {
				// Not transient: the retention sweep removes the old log of a job it keeps as a rollback target.
				send("[log removed by retention policy — see ROLLHOOK_LOG_RETENTION_DAYS]")
				send("[DONE]")
				return
			}
			if reader != nil {
				var atEnd bool
				pending, atEnd = sendLines(reader, pending, send)
				if !atEnd {
					return // the file cannot be read
				}
			}
			if finished {
				if pending != "" {
					send(strings.TrimRight(pending, "\r\n"))
				}
				send("[DONE]")
				return
			}

			// Waits for news. A silent stretch gets a keep-alive comment, which clients ignore; a failed write ends the stream.
			for waiting := true; waiting; {
				select {
				case <-r.Context().Done():
					return
				case <-keepAlive.C:
					if _, err := io.WriteString(w, ": keep-alive\n\n"); err != nil {
						return
					}
					flusher.Flush()
				case <-wake:
					waiting = false
				}
			}
			// A failed read keeps the last known state: the next wake tries again.
			if current, getErr := store.Get(id); getErr == nil && current != nil {
				job = current
			}
		}
	}
}

// sendLines sends each complete line reader holds and returns the unfinished rest, and whether the
// read stopped at the end of the file (false: the file could not be read).
func sendLines(reader *bufio.Reader, pending string, send func(string)) (rest string, atEnd bool) {
	for {
		chunk, err := reader.ReadString('\n')
		pending += chunk
		if err != nil {
			return pending, errors.Is(err, io.EOF)
		}
		if line := strings.TrimRight(pending, "\r\n"); line != "" {
			send(line)
		}
		pending = ""
	}
}
