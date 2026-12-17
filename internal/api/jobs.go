package api

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/go-chi/chi/v5"
	"github.com/jkrumm/rollhook/internal/db"
	"github.com/jkrumm/rollhook/internal/deploytoken"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// jobVisible reports whether the caller may read job. Static-secret callers see
// every job; deploy-token callers only see jobs whose image repository is the
// one they are scoped to — the same binding POST /deploy enforces.
func jobVisible(ctx context.Context, job *db.Job) bool {
	scope, scoped := deploytoken.ScopeFromContext(ctx)
	return !scoped || steps.ExtractImageName(job.ImageTag) == scope.Repo
}

// redactForCaller drops what only an operator may read from job. A deploy token belongs to a
// CI run, whose log is public for a public repository, and the health check output of a failed
// container is the app's own output, which can hold secrets: the token sees the kind, message,
// hint, container ID and exit code, never the output (see GET /jobs/{id}/container-logs).
func redactForCaller(ctx context.Context, job db.Job) db.Job {
	if _, scoped := deploytoken.ScopeFromContext(ctx); !scoped || job.Failure == nil || job.Failure.Container == nil {
		return job
	}
	failure := *job.Failure
	container := *failure.Container
	container.HealthOutput = ""
	failure.Container = &container
	job.Failure = &failure
	return job
}

type listJobsInput struct {
	App    string `query:"app" doc:"Filter by app name"`
	Status string `query:"status" doc:"Filter by status: queued, running, success, or failed"`
	Limit  int    `query:"limit" doc:"Maximum results to return (default 50)"`
}

type listJobsOutput struct {
	Body []db.Job
}

type getJobInput struct {
	ID string `path:"id" doc:"Job UUID returned by POST /deploy"`
}

type getJobOutput struct {
	Body db.Job
}

type getContainerLogsInput struct {
	ID string `path:"id" doc:"Job UUID returned by POST /deploy"`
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
		Description: "Returns deployment jobs ordered newest-first. Supports optional filters by app name and status. Default limit is 50.",
		Tags:        []string{"Jobs"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(_ context.Context, input *listJobsInput) (*listJobsOutput, error) {
		if input.Status != "" && !validStatuses[input.Status] {
			return nil, huma.NewError(http.StatusBadRequest,
				fmt.Sprintf("invalid status %q: must be one of queued, running, success, failed", input.Status))
		}
		jobs, err := store.List(input.App, input.Status, input.Limit)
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
		Description: "Returns plain text: for each new container the rollout removed, its state, exit code, last healthcheck output and last log lines (at most 200 lines, 64 KB), saved before the rollback removed it. 404 when the job has none: it succeeded, it failed before a container started, or log retention removed the file. Requires ROLLHOOK_SECRET or a read or operate access token; deploy tokens get 403, because an app's crash output can hold secrets. The output is never part of GET /jobs/{id}/logs.",
		Tags:        []string{"Jobs"},
		Security:    []map[string][]string{{"bearer": {}}},
		Responses: map[string]*huma.Response{
			"200": {
				Description: "Container output as plain text",
				Headers:     map[string]*huma.Param{"Content-Type": {Schema: &huma.Schema{Type: "string"}}},
				Content:     map[string]*huma.MediaType{"text/plain": {Schema: &huma.Schema{Type: "string"}}},
			},
		},
	}, func(_ context.Context, input *getContainerLogsInput) (*getContainerLogsOutput, error) {
		job, err := store.Get(input.ID)
		if err != nil {
			return nil, huma.NewError(http.StatusInternalServerError, err.Error())
		}
		if job == nil {
			return nil, huma.NewError(http.StatusNotFound, fmt.Sprintf("job %q not found", input.ID))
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
		Description: "Returns a single deployment job by ID. Returns 404 if not found. compose_path and service are populated after discovery completes; error and failure are set only when status is failed; a deploy token does not receive failure.container.health_output.",
		Tags:        []string{"Jobs"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, input *getJobInput) (*getJobOutput, error) {
		job, err := store.Get(input.ID)
		if err != nil {
			return nil, huma.NewError(http.StatusInternalServerError, err.Error())
		}
		// Out-of-scope jobs are reported as missing so their existence does not leak.
		if job == nil || !jobVisible(ctx, job) {
			return nil, huma.NewError(http.StatusNotFound, fmt.Sprintf("job %q not found", input.ID))
		}
		out := &getJobOutput{}
		out.Body = redactForCaller(ctx, *job)
		return out, nil
	})
}

func isTerminal(status db.JobStatus) bool {
	return status == db.StatusSuccess || status == db.StatusFailed
}

// StreamLogsHandler returns an http.HandlerFunc that streams job logs as SSE.
// Register this directly on Chi (not through huma) to avoid response wrapping.
func StreamLogsHandler(store *db.Store, dataDir string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")

		job, err := store.Get(id)
		if err != nil || job == nil || !jobVisible(r.Context(), job) {
			http.NotFound(w, r)
			return
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")

		logPath := db.LogPath(dataDir, id)

		f, err := os.Open(logPath)
		if err != nil && isTerminal(job.Status) {
			// Job already finished and its log is gone — the retention reaper
			// removes log files but keeps job rows, so this is not transient.
			// Retrying would just burn 2s holding the connection open.
			fmt.Fprintf(w, "data: [log removed by retention policy — see ROLLHOOK_LOG_RETENTION_DAYS]\n\n")
			flusher.Flush()
			fmt.Fprintf(w, "data: [DONE]\n\n")
			flusher.Flush()
			return
		}

		// The executor writes the first log line synchronously in Submit before
		// returning the job_id to the client. Still retry briefly in case of
		// filesystem latency or a queued job that hasn't started yet. The first
		// attempt above already counts toward the 20, so this covers the rest.
		for i := 1; err != nil && i < 20; i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			f, err = os.Open(logPath)
		}
		if err != nil {
			// Log file never appeared — send [DONE] so clients don't hang.
			fmt.Fprintf(w, "data: [DONE]\n\n")
			flusher.Flush()
			return
		}
		defer f.Close()

		reader := bufio.NewReader(f)
		for {
			line, readErr := reader.ReadString('\n')
			if readErr == nil {
				// Complete line (includes the '\n' delimiter).
				line = strings.TrimRight(line, "\r\n")
				if line != "" {
					fmt.Fprintf(w, "data: %s\n\n", line)
					flusher.Flush()
				}
				continue
			}
			if readErr != io.EOF {
				return // Unexpected read error.
			}

			// At EOF: check if job has reached a terminal state.
			current, _ := store.Get(id)
			if current != nil && isTerminal(current.Status) {
				// Flush any partial line that arrived without a newline.
				if line != "" {
					fmt.Fprintf(w, "data: %s\n\n", strings.TrimRight(line, "\r\n"))
					flusher.Flush()
				}
				fmt.Fprintf(w, "data: [DONE]\n\n")
				flusher.Flush()
				return
			}

			// Job still running — wait for more data.
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
}
