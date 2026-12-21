package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

// FailureKind names why a job failed, so a caller can branch on it without
// parsing the error text.
type FailureKind string

const (
	FailureServiceNotFound   FailureKind = "service_not_found"
	FailureServiceAmbiguous  FailureKind = "service_ambiguous"
	FailureComposeInvalid    FailureKind = "compose_invalid"
	FailureImageMissing      FailureKind = "image_missing"
	FailurePullFailed        FailureKind = "pull_failed"
	FailureComposeUpFailed   FailureKind = "compose_up_failed"
	FailureUnhealthy         FailureKind = "unhealthy"
	FailureHealthTimeout     FailureKind = "health_timeout"
	FailureExited            FailureKind = "exited"
	FailureDockerUnreachable FailureKind = "docker_unreachable"
	FailureInterrupted       FailureKind = "interrupted"
	FailureTimeout           FailureKind = "timeout"
	FailureDrainFailed       FailureKind = "drain_failed"
	FailureInternal          FailureKind = "internal"
)

// InterruptedHint is the hint of a job a shutdown or restart cut off.
const InterruptedHint = "The job was cut off by a shutdown or restart: deploy again."

// ContainerFailure is the new container a rollout gave up on, as it stood when it did.
type ContainerFailure struct {
	ID string `json:"id" doc:"Container ID of the new container the rollout gave up on"`
	// ExitCode is set only when the container had exited.
	ExitCode *int `json:"exit_code,omitempty" doc:"Exit code of the container; absent while it was still running"`
	// HealthOutput is the output of its last healthcheck run.
	HealthOutput string `json:"health_output,omitempty" doc:"Output of the container's last healthcheck run"`
}

// Failure is why a job failed: a kind to branch on, the message, one sentence
// naming the fix, and, for a rollout, the container that failed.
type Failure struct {
	Kind      FailureKind       `json:"kind" enum:"service_not_found,service_ambiguous,compose_invalid,image_missing,pull_failed,compose_up_failed,unhealthy,health_timeout,exited,docker_unreachable,interrupted,timeout,drain_failed,internal"`
	Message   string            `json:"message"`
	Hint      string            `json:"hint" doc:"One sentence naming the fix"`
	Container *ContainerFailure `json:"container,omitempty"`
}

// failureJSON encodes f for the failure column; nil is NULL.
func failureJSON(f *Failure) (sql.NullString, error) {
	if f == nil {
		return sql.NullString{}, nil
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("encode failure: %w", err)
	}
	return sql.NullString{String: string(raw), Valid: true}, nil
}

// decodeFailure reads the failure column. A value this build cannot read is
// dropped: the error text still says why the job failed.
func decodeFailure(col sql.NullString) *Failure {
	if !col.Valid || col.String == "" {
		return nil
	}
	var f Failure
	if err := json.Unmarshal([]byte(col.String), &f); err != nil {
		return nil
	}
	return &f
}
