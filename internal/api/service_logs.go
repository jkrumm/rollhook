package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	jobspkg "github.com/jkrumm/rollhook/internal/jobs"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

// ReplicaLogs is the end of one replica's output.
type ReplicaLogs struct {
	ID        string   `json:"id" doc:"Short container ID (12 characters), as GET /services lists it"`
	Lines     []string `json:"lines" doc:"Output lines, oldest first, stdout and stderr merged"`
	Truncated bool     `json:"truncated,omitempty" doc:"True when the 64 KB cap cut the output: the oldest lines are missing"`
	Error     string   `json:"error,omitempty" doc:"Why the output could not be read; lines is empty"`
}

// ServiceLogs is the body of GET /services/{project}/{service}/logs.
type ServiceLogs struct {
	Project  string        `json:"project"`
	Service  string        `json:"service"`
	Replicas []ReplicaLogs `json:"replicas" doc:"Newest replica first; none while the service is stopped or not deployed"`
}

type getServiceLogsInput struct {
	Project string `path:"project" doc:"Compose project (com.docker.compose.project)"`
	Service string `path:"service" doc:"Compose service (com.docker.compose.service)"`
	Tail    int    `query:"tail" default:"200" minimum:"1" maximum:"10000" doc:"Lines of each replica to return, from the end"`
}

type getServiceLogsOutput struct {
	Body ServiceLogs
}

// registerServiceLogs registers GET /services/{project}/{service}/logs.
func registerServiceLogs(humaAPI huma.API, cli dockerpkg.API, appsDir string) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "get-service-logs",
		Method:      http.MethodGet,
		Path:        "/services/{project}/{service}/logs",
		Summary:     "Read what the replicas of a service print",
		Description: "Returns the last ?tail lines (default 200) of the output of each running replica of a deployable service, newest replica first, at most 64 KB each (truncated says so). 404 with the names of every deployable service when none matches, as GET /services does. A service with no running replica answers an empty replicas list: a failed rollout's own container output is GET /jobs/{id}/container-logs. The output is the app's own and can hold secrets: requires an access token; deploy tokens get 403. Environment variables and labels are never returned.",
		Tags:        []string{"Services"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, in *getServiceLogsInput) (*getServiceLogsOutput, error) {
		filter := serviceFilter{service: in.Service, project: in.Project}
		found, err := candidates(ctx, cli, appsDir, filter)
		if err != nil {
			return nil, servicesFailure(cli, err)
		}
		if len(found) == 0 {
			return nil, unknownService(ctx, cli, appsDir, filter)
		}
		out := &getServiceLogsOutput{}
		out.Body = ServiceLogs{Project: in.Project, Service: in.Service, Replicas: replicaLogs(ctx, cli, found[0].group, in.Tail)}
		return out, nil
	})
}

// replicaLogs reads the end of the output of each replica in group, newest first.
func replicaLogs(ctx context.Context, cli dockerpkg.API, group []dockerpkg.Container, tail int) []ReplicaLogs {
	slices.SortFunc(group, jobspkg.CurrentFirst)
	replicas := []ReplicaLogs{}
	for _, c := range group {
		if !dockerpkg.IsReplica(c) {
			continue
		}
		r := ReplicaLogs{ID: shortContainerID(c.ID), Lines: []string{}}
		raw, err := cli.ContainerLogs(ctx, c.ID, tail)
		switch {
		case errors.Is(err, dockerpkg.ErrNotFound):
			continue // removed between the list and the read
		case err != nil:
			slog.Warn("reading a replica's output failed", "container", r.ID, "error", err)
			r.Error = "reading the output failed: " + err.Error()
		default:
			r.Lines, r.Truncated = splitLogLines(raw)
		}
		replicas = append(replicas, r)
	}
	return replicas
}

// splitLogLines cuts raw to the last steps.ContainerLogMaxBytes and returns its lines. A cut drops the line it split.
func splitLogLines(raw []byte) (lines []string, truncated bool) {
	if len(raw) > steps.ContainerLogMaxBytes {
		raw = raw[len(raw)-steps.ContainerLogMaxBytes:]
		if i := slices.Index(raw, '\n'); i >= 0 {
			raw = raw[i+1:]
		} else {
			raw = nil
		}
		truncated = true
	}
	text := strings.ToValidUTF8(strings.TrimRight(string(raw), "\n"), "\uFFFD")
	if text == "" {
		return []string{}, truncated
	}
	lines = strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines, truncated
}
