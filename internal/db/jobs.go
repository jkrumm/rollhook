package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// JobStatus represents the lifecycle state of a deployment job.
type JobStatus string

const (
	StatusQueued  JobStatus = "queued"
	StatusRunning JobStatus = "running"
	StatusSuccess JobStatus = "success"
	StatusFailed  JobStatus = "failed"
)

// Job triggers: what started a job.
const (
	TriggerDeploy   = "deploy"
	TriggerRollback = "rollback"
)

// Commit is the commit a job's image was built from, as the sender of the deploy told it: RollHook
// reads no forge. Every field is optional, plain text, and recorded in neither telemetry nor notifications.
type Commit struct {
	SHA     string `json:"sha,omitempty" doc:"Commit hash, hexadecimal"`
	Message string `json:"message,omitempty" doc:"First line of the commit message"`
	Author  string `json:"author,omitempty" doc:"Commit author"`
	URL     string `json:"url,omitempty" doc:"https link to the commit"`
}

// The steps of a deploy, in the order they run; the dashboard names them the same.
const (
	StepQueue  = "queue"  // waiting for the jobs before it
	StepCheck  = "check"  // discovery and compose check
	StepImage  = "image"  // image pull
	StepStart  = "start"  // new containers
	StepHealth = "health" // waiting for them to be healthy
	StepDrain  = "drain"  // old containers out
)

// JobStep is how long one step of a job took.
type JobStep struct {
	Name string `json:"name" enum:"queue,check,image,start,health,drain"`
	MS   int64  `json:"ms" doc:"Duration in milliseconds"`
}

// commitColumns are the jobs columns of a Commit, in commitRow's order.
const commitColumns = "commit_sha, commit_message, commit_author, commit_url"

// commitRow scans commitColumns.
type commitRow struct{ sha, message, author, url sql.NullString }

func (r *commitRow) dest() []any { return []any{&r.sha, &r.message, &r.author, &r.url} }

// commit is the row's Commit, nil when the job records none.
func (r commitRow) commit() *Commit {
	c := Commit{SHA: r.sha.String, Message: r.message.String, Author: r.author.String, URL: r.url.String}
	if c == (Commit{}) {
		return nil
	}
	return &c
}

// jobColumns is the column list every job read selects, in scanJob's order.
const jobColumns = "id, app, status, image_tag, trigger, compose_path, service, project, error, failure, trace_id, steps, " + commitColumns + ", created_at, updated_at"

// Job represents a deployment job record.
type Job struct {
	ID          string    `json:"id"`
	App         string    `json:"app"`
	Status      JobStatus `json:"status"`
	ImageTag    string    `json:"image_tag"`
	Trigger     string    `json:"trigger" doc:"What started the job: deploy or rollback"`
	ComposePath *string   `json:"compose_path,omitempty"`
	Service     *string   `json:"service,omitempty"`
	Project     *string   `json:"project,omitempty" doc:"Compose project discovery found the service in; absent before discovery and on a job from before RollHook recorded it"`
	Error       *string   `json:"error,omitempty"`
	Commit      *Commit   `json:"commit,omitempty" doc:"Commit the deploy was sent with, or for a rollback the one of the version it returns to; absent when none was sent"`
	// Failure is set on a failed job: the kind, message, hint and failing container.
	Failure *Failure  `json:"failure,omitempty"`
	Steps   []JobStep `json:"steps,omitempty" nullable:"false" doc:"Time each step took, in the order they ran, on a finished job; a failed job ends with the step it failed in. Absent on an unfinished job, one a restart cut off and one from before RollHook recorded it"`
	// TraceID is the OpenTelemetry trace of the request that created the job; empty when telemetry is off.
	TraceID   string    `json:"trace_id,omitempty" doc:"OpenTelemetry trace id of the request that created the job; absent when telemetry is off"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// TargetProject / TargetService pin discovery to one Compose service when
	// the image runs in several. Request-time only: not persisted, not exposed.
	TargetProject string `json:"-"`
	TargetService string `json:"-"`

	// SkipPull deploys the image as it is on the host, without pulling it first.
	// Request-time only: not persisted, not exposed.
	SkipPull bool `json:"-"`
}

// Store wraps a *sql.DB and provides job CRUD operations.
type Store struct {
	db *sql.DB
}

// NewStore creates a new Store backed by the given database.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// Insert persists a new job record.
func (s *Store) Insert(job Job) error {
	trigger := job.Trigger
	if trigger == "" {
		trigger = TriggerDeploy
	}
	var commit Commit
	if job.Commit != nil {
		commit = *job.Commit
	}
	_, err := s.db.ExecContext(context.Background(),
		`INSERT INTO jobs (id, app, status, image_tag, trigger, compose_path, service, project, trace_id, `+commitColumns+`, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.ID, job.App, job.Status, job.ImageTag, trigger, job.ComposePath, job.Service, job.Project, nullIfEmpty(job.TraceID),
		nullIfEmpty(commit.SHA), nullIfEmpty(commit.Message), nullIfEmpty(commit.Author), nullIfEmpty(commit.URL),
		job.CreatedAt.UTC().Format(time.RFC3339),
		job.UpdatedAt.UTC().Format(time.RFC3339),
	)
	return err
}

// Get returns a job by ID, or nil if not found (not an error).
func (s *Store) Get(id string) (*Job, error) {
	row := s.db.QueryRowContext(context.Background(),
		`SELECT `+jobColumns+`
		 FROM jobs WHERE id = ?`, id,
	)
	return scanRow(row)
}

// Job list sizes: ListFiltered returns DefaultListLimit rows when asked for none and never more than MaxListLimit.
const (
	DefaultListLimit = 50
	MaxListLimit     = 200
)

// JobFilter narrows ListFiltered; an empty field keeps everything.
type JobFilter struct {
	App     string // image name
	Status  string
	Service string // Compose service discovery recorded on the job
	// ComposePath is the compose file discovery recorded on the job: with Service it names one service, which
	// the service name alone does not when two projects use it.
	ComposePath string
	// Project is the Compose project discovery recorded on the job, which tells two stacks started from one
	// compose file apart. A job that records none matches any.
	Project string
}

// ListFiltered returns jobs newest first that match f. limit <= 0 defaults to DefaultListLimit, and it is capped at MaxListLimit.
func (s *Store) ListFiltered(f JobFilter, limit int) ([]Job, error) {
	app, status := f.App, f.Status
	if limit <= 0 {
		limit = DefaultListLimit
	}
	limit = min(limit, MaxListLimit)

	query := `SELECT ` + jobColumns + ` FROM jobs`
	var conditions []string
	var args []any

	if app != "" {
		conditions = append(conditions, "app = ?")
		args = append(args, app)
	}
	if status != "" {
		conditions = append(conditions, "status = ?")
		args = append(args, status)
	}
	if f.Service != "" {
		conditions = append(conditions, "service = ?")
		args = append(args, f.Service)
	}
	if f.ComposePath != "" {
		conditions = append(conditions, "compose_path = ?")
		args = append(args, f.ComposePath)
	}
	if f.Project != "" {
		conditions = append(conditions, "(project IS NULL OR project = ?)")
		args = append(args, f.Project)
	}
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, *job)
	}
	return jobs, rows.Err()
}

// MinIDPrefix is the shortest job ID prefix ByPrefix resolves.
const MinIDPrefix = 4

// ByPrefix returns the jobs whose ID starts with prefix, at most limit of them, in ID order.
// A prefix shorter than MinIDPrefix matches nothing.
func (s *Store) ByPrefix(prefix string, limit int) ([]Job, error) {
	prefix = strings.ToLower(prefix)
	if len(prefix) < MinIDPrefix {
		return nil, nil
	}
	rows, err := s.db.QueryContext(context.Background(),
		`SELECT `+jobColumns+`
		 FROM jobs WHERE substr(id, 1, ?) = ? ORDER BY id LIMIT ?`, len(prefix), prefix, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, *job)
	}
	return jobs, rows.Err()
}

// ListForService returns the jobs that deployed one Compose service, identified
// by the compose file, service name and project discovery recorded on the job, newest
// first. A job that records no project matches any. limit <= 0 defaults to DefaultListLimit.
func (s *Store) ListForService(composePath, service, project string, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = DefaultListLimit
	}
	rows, err := s.db.QueryContext(context.Background(),
		`SELECT `+jobColumns+`
		 FROM jobs WHERE compose_path = ? AND service = ? AND (project IS NULL OR project = ?)
		 ORDER BY created_at DESC, rowid DESC LIMIT ?`, composePath, service, project, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, *job)
	}
	return jobs, rows.Err()
}

// ServiceRun is one finished job of a service, as rollback reads it.
type ServiceRun struct {
	ImageTag string
	Trigger  string
	Status   JobStatus
	Commit   *Commit
}

// History returns every successful job and every failed deploy job of one Compose service, newest
// first: what ListForService matches, without a limit.
func (s *Store) History(composePath, service, project string) ([]ServiceRun, error) {
	rows, err := s.db.QueryContext(context.Background(),
		`SELECT image_tag, trigger, status, `+commitColumns+`
		 FROM jobs WHERE compose_path = ? AND service = ? AND (project IS NULL OR project = ?)
		   AND (status = ? OR (status = ? AND trigger = ?))
		 ORDER BY created_at DESC, rowid DESC`,
		composePath, service, project, StatusSuccess, StatusFailed, TriggerDeploy)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var runs []ServiceRun
	for rows.Next() {
		var r ServiceRun
		var commit commitRow
		if err := rows.Scan(append([]any{&r.ImageTag, &r.Trigger, &r.Status}, commit.dest()...)...); err != nil {
			return nil, err
		}
		r.Commit = commit.commit()
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

// SuccessfulImageTags returns the image reference of every successful job, newest first.
func (s *Store) SuccessfulImageTags() ([]string, error) {
	rows, err := s.db.QueryContext(context.Background(),
		`SELECT image_tag FROM jobs WHERE status = ? ORDER BY created_at DESC, rowid DESC`, StatusSuccess)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tags []string
	for rows.Next() {
		var tag string
		if err := rows.Scan(&tag); err != nil {
			return nil, err
		}
		tags = append(tags, tag)
	}
	return tags, rows.Err()
}

// UpdateStatus sets a job's status and optional error message.
func (s *Store) UpdateStatus(id string, status JobStatus, errMsg *string) error {
	return s.UpdateOutcome(id, status, errMsg, nil)
}

// UpdateOutcome sets a job's status, error message and failure in one write, so
// a reader that sees the job failed sees why. It drops the stored rollout: a job
// that reports its outcome leaves nothing to clean up, unless FailWithRollout says so.
func (s *Store) UpdateOutcome(id string, status JobStatus, errMsg *string, failure *Failure) error {
	return s.updateOutcome(id, status, errMsg, failure, nil)
}

// FailWithRollout is UpdateOutcome for a failed job whose cleanup did not finish: r stays
// stored, so the next start takes the cleanup up again.
func (s *Store) FailWithRollout(id string, errMsg *string, failure *Failure, r Rollout) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode rollout: %w", err)
	}
	return s.updateOutcome(id, StatusFailed, errMsg, failure, string(raw))
}

// updateOutcome stores rollout as it is: JSON, or nil for none.
func (s *Store) updateOutcome(id string, status JobStatus, errMsg *string, failure *Failure, rollout any) error {
	col, err := failureJSON(failure)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(context.Background(),
		`UPDATE jobs SET status = ?, error = ?, failure = ?, rollout = ?, updated_at = ? WHERE id = ?`,
		status, errMsg, col, rollout, time.Now().UTC().Format(time.RFC3339), id,
	)
	return err
}

// UpdateSteps stores how long the steps of a job took.
func (s *Store) UpdateSteps(id string, steps []JobStep) error {
	raw, err := json.Marshal(steps)
	if err != nil {
		return fmt.Errorf("encode steps: %w", err)
	}
	_, err = s.db.ExecContext(context.Background(), `UPDATE jobs SET steps = ? WHERE id = ?`, string(raw), id)
	return err
}

// UpdateDiscovery sets compose_path, service and project after the discover step completes.
func (s *Store) UpdateDiscovery(id string, composePath, service, project string) error {
	_, err := s.db.ExecContext(context.Background(),
		`UPDATE jobs SET compose_path = ?, service = ?, project = ?, updated_at = ? WHERE id = ?`,
		composePath, service, nullIfEmpty(project), time.Now().UTC().Format(time.RFC3339), id,
	)
	return err
}

// Rollout is what a job's rollout replaces, stored before it creates a container,
// so a start after a crash can tell the old containers from the new ones. It stays
// on the row until the job has an outcome and its new containers are cleaned up, by the
// job itself or by a later start.
type Rollout struct {
	Project string `json:"project"`
	Service string `json:"service"`
	// Containers are the IDs of the service's containers that ran before the rollout.
	Containers []string `json:"containers"`
	// Draining is set once the new containers are healthy and the old ones are being stopped.
	Draining bool `json:"draining,omitempty"`
	// Leftovers are the IDs of the new containers a cleanup could not remove. When set, only
	// these are still to remove: any other container of the service came later.
	Leftovers []string `json:"leftovers,omitempty"`
}

// InterruptedRollout is the rollout of a job that a crash cut off, or whose cleanup failed.
type InterruptedRollout struct {
	JobID string
	Rollout
}

// UpdateRollout stores how far a job's rollout is.
func (s *Store) UpdateRollout(id string, r Rollout) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode rollout: %w", err)
	}
	_, err = s.db.ExecContext(context.Background(), `UPDATE jobs SET rollout = ? WHERE id = ?`, string(raw), id)
	return err
}

// StartDrain stores r as draining and, in the same transaction, drops every other stored
// rollout of the same project and service. Those are older, and r's containers are in none
// of them: once the drain begins, a cleanup by an older one would remove what serves now.
func (s *Store) StartDrain(id string, r Rollout) error {
	r.Draining = true
	raw, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode rollout: %w", err)
	}
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }() // a no-op after the commit
	if _, err := tx.ExecContext(ctx, `UPDATE jobs SET rollout = ? WHERE id = ?`, string(raw), id); err != nil {
		return err
	}
	// CASE, not AND: json_extract fails on a row that holds no JSON, and SQLite may reorder an AND.
	if _, err := tx.ExecContext(ctx,
		`UPDATE jobs SET rollout = NULL
		 WHERE id <> ? AND rollout IS NOT NULL
		   AND CASE WHEN json_valid(rollout)
		       THEN json_extract(rollout, '$.project') = ? AND json_extract(rollout, '$.service') = ?
		       ELSE 0 END`,
		id, r.Project, r.Service,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// ClearRollout drops a job's stored rollout once its cleanup is done.
func (s *Store) ClearRollout(id string) error {
	_, err := s.db.ExecContext(context.Background(), `UPDATE jobs SET rollout = NULL WHERE id = ?`, id)
	return err
}

// rowScanner abstracts *sql.Row and *sql.Rows to share scan logic.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanJob scans a row into a Job using the shared column order.
func scanJob(s rowScanner) (*Job, error) {
	var j Job
	var composePath, service, project, errMsg, failure, traceID, steps sql.NullString
	var createdAt, updatedAt string

	var commit commitRow
	dest := []any{&j.ID, &j.App, &j.Status, &j.ImageTag, &j.Trigger,
		&composePath, &service, &project, &errMsg, &failure, &traceID, &steps}
	dest = append(append(dest, commit.dest()...), &createdAt, &updatedAt)
	if err := s.Scan(dest...); err != nil {
		return nil, err
	}
	j.Commit = commit.commit()
	j.TraceID = traceID.String

	if composePath.Valid {
		j.ComposePath = &composePath.String
	}
	if service.Valid {
		j.Service = &service.String
	}
	if project.Valid {
		j.Project = &project.String
	}
	if errMsg.Valid {
		j.Error = &errMsg.String
	}
	j.Failure = decodeFailure(failure)
	if steps.Valid {
		if err := json.Unmarshal([]byte(steps.String), &j.Steps); err != nil {
			slog.Warn("unreadable steps", "job", j.ID, "err", err)
		}
	}
	j.CreatedAt = parseTime(createdAt)
	j.UpdatedAt = parseTime(updatedAt)
	return &j, nil
}

// nullIfEmpty stores an empty string as NULL.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// scanRow scans a single *sql.Row into a Job, returning nil for ErrNoRows.
func scanRow(row *sql.Row) (*Job, error) {
	j, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// parseTime parses a stored datetime string, tolerating multiple formats.
func parseTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	slog.Warn("parseTime: unrecognised format", "value", s)
	return time.Time{}
}

// MarkInterruptedJobsFailed transitions jobs left 'running' or 'queued' to
// 'failed'. Called on startup: the queue is in-memory, so neither state can
// survive a restart. It returns the ids of the jobs it failed, for the caller to
// report, and the rollouts that are still stored, for it to clean up: those of
// these jobs, and one whose cleanup the job or an earlier start did not finish.
// Errors are logged, not returned, so startup proceeds.
func (s *Store) MarkInterruptedJobsFailed() (failed []string, rollouts []InterruptedRollout) {
	for _, from := range []struct {
		status  JobStatus
		message string
	}{
		{StatusQueued, "interrupted: server restarted before the job started"},
		{StatusRunning, "interrupted: server restarted while the job was running"},
	} {
		col, err := failureJSON(&Failure{Kind: FailureInterrupted, Message: from.message, Hint: InterruptedHint})
		if err != nil {
			slog.Error("mark interrupted jobs failed", "err", err)
			continue
		}
		ids, err := s.failAll(from.status, from.message, col)
		if err != nil {
			slog.Error("mark interrupted jobs failed", "err", err)
		}
		failed = append(failed, ids...)
	}
	if len(failed) > 0 {
		slog.Warn("marked interrupted jobs failed", "count", len(failed))
	}
	rollouts, err := s.storedRollouts()
	if err != nil {
		slog.Error("read interrupted rollouts: their containers are left alone", "err", err)
	}
	return failed, rollouts
}

// failAll fails every job in status from and returns their ids.
func (s *Store) failAll(from JobStatus, message string, failure any) ([]string, error) {
	rows, err := s.db.QueryContext(context.Background(),
		`UPDATE jobs SET status = 'failed', error = ?, failure = ?, updated_at = CURRENT_TIMESTAMP WHERE status = ? RETURNING id`,
		message, failure, from,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) storedRollouts() ([]InterruptedRollout, error) {
	rows, err := s.db.QueryContext(context.Background(), `SELECT id, rollout FROM jobs WHERE rollout IS NOT NULL ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rollouts []InterruptedRollout
	for rows.Next() {
		var r InterruptedRollout
		var raw []byte
		if err := rows.Scan(&r.JobID, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &r.Rollout); err != nil {
			slog.Error("unreadable rollout: its containers are left alone", "job", r.JobID, "err", err)
			continue
		}
		rollouts = append(rollouts, r)
	}
	return rollouts, rows.Err()
}

// --- Log file helpers ---

// LogPath returns the absolute path for a job's log file.
func LogPath(dataDir, jobID string) string {
	return filepath.Join(dataDir, "logs", jobID+".log")
}

// ContainerLogPath returns the path of the file that holds the output of the
// containers a failed rollout rolled back. It sits beside the job log, and the
// retention reaper removes both.
func ContainerLogPath(dataDir, jobID string) string {
	return filepath.Join(dataDir, "logs", jobID+".container.log")
}

// EnsureLogDir creates the logs directory if it doesn't exist.
func EnsureLogDir(dataDir string) error {
	return os.MkdirAll(filepath.Join(dataDir, "logs"), 0o755)
}

// OpenLog opens (or creates) a job log file for append-only writing.
// The caller is responsible for closing the returned file.
// Use AppendLogLine to write timestamped lines to it.
func OpenLog(logPath string) (*os.File, error) {
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open log file: %w", err)
	}
	return f, nil
}

// AppendLogLine writes a timestamped line to an open log file.
func AppendLogLine(f *os.File, line string) error {
	_, err := fmt.Fprintf(f, "[%s] %s\n", time.Now().UTC().Format(time.RFC3339), line)
	return err
}

// AppendLog opens the log file, writes a single line, and closes it.
// For one-off writes (e.g. the initial "queued" log before the file handle
// is held open). For the main job run, prefer OpenLog + AppendLogLine.
func AppendLog(logPath, line string) error {
	f, err := OpenLog(logPath)
	if err != nil {
		return err
	}
	defer f.Close()
	return AppendLogLine(f, line)
}

// PruneLogs removes *.log files under $DATA_DIR/logs whose ModTime is older
// than maxAgeDays. maxAgeDays <= 0 is a no-op. A missing logs dir is not an
// error — nothing to prune. Per-file errors are logged and skipped rather
// than aborting the sweep. It leaves the jobs table to PruneJobs and
// asks no row: besides files without one it removes the old logs of the jobs PruneJobs keeps
// as rollback targets.
func PruneLogs(dataDir string, maxAgeDays int) (removed int, err error) {
	if maxAgeDays <= 0 {
		return 0, nil
	}

	logsDir := filepath.Join(dataDir, "logs")
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("read logs dir: %w", err)
	}

	cutoff := time.Now().Add(-time.Duration(maxAgeDays) * 24 * time.Hour)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".log") {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			slog.Warn("prune logs: stat failed", "file", entry.Name(), "err", infoErr)
			continue
		}
		if info.ModTime().After(cutoff) {
			continue
		}
		if rmErr := os.Remove(filepath.Join(logsDir, entry.Name())); rmErr != nil {
			slog.Warn("prune logs: remove failed", "file", entry.Name(), "err", rmErr)
			continue
		}
		removed++
	}
	return removed, nil
}

// PruneJobs deletes the finished jobs created more than maxAgeDays ago together with their log
// files, and returns how many rows it removed. maxAgeDays <= 0 keeps everything. A job whose log
// file cannot be removed keeps its row, so the next sweep tries again; a missing file is fine.
//
// Rollback targets are derived from the successful jobs of a service (GET /services rollback_to),
// so for each service the newest successful job of each of its keepTags newest tags stays however
// old, and so does its newest successful deploy job, which the default rollback target is read from: the
// images the host keeps (ROLLHOOK_IMAGE_KEEP_COUNT) remain rollback targets. keepTags <= 0
// is the image setting that prunes no image, so then every tag's newest successful job stays.
// A service is a compose file, service and project; the jobs that record no project count as one more
// service, so what they keep is enough for each project they may belong to.
func (s *Store) PruneJobs(dataDir string, maxAgeDays, keepTags int) (removed int, err error) {
	if maxAgeDays <= 0 {
		return 0, nil
	}
	if keepTags <= 0 {
		keepTags = math.MaxInt32
	}
	cutoff := time.Now().UTC().Add(-time.Duration(maxAgeDays) * 24 * time.Hour).Format("2006-01-02 15:04:05")
	rows, err := s.db.QueryContext(context.Background(),
		`WITH per_tag AS (
			SELECT id, compose_path, service, project, image_tag, created_at,
				ROW_NUMBER() OVER (PARTITION BY compose_path, service, project, image_tag ORDER BY created_at DESC, rowid DESC) AS newest_of_tag,
				ROW_NUMBER() OVER (PARTITION BY compose_path, service, project, image_tag ORDER BY trigger = 'deploy' DESC, created_at DESC, rowid DESC) AS newest_deploy_of_tag
			FROM jobs WHERE status = ? AND compose_path IS NOT NULL AND service IS NOT NULL
		), rollback_tags AS (
			SELECT compose_path, service, project, image_tag,
				ROW_NUMBER() OVER (PARTITION BY compose_path, service, project ORDER BY created_at DESC, id DESC) AS tag_rank
			FROM per_tag WHERE newest_of_tag = 1
		)
		SELECT id FROM jobs
		WHERE status IN (?, ?) AND datetime(created_at) < ?
		  AND id NOT IN (
			SELECT p.id FROM per_tag p JOIN rollback_tags t
				ON t.compose_path = p.compose_path AND t.service = p.service AND t.project IS p.project AND t.image_tag = p.image_tag
			WHERE t.tag_rank <= ? AND (p.newest_of_tag = 1 OR p.newest_deploy_of_tag = 1))`,
		StatusSuccess, StatusSuccess, StatusFailed, cutoff, keepTags)
	if err != nil {
		return 0, fmt.Errorf("select expired jobs: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	// The cursor holds the only connection until it is closed.
	if err := rows.Close(); err != nil {
		return 0, err
	}

	for _, id := range ids {
		if rmErr := removeJobFiles(dataDir, id); rmErr != nil {
			slog.Warn("prune jobs: remove log failed", "job", id, "err", rmErr)
			continue
		}
		if _, delErr := s.db.ExecContext(context.Background(), "DELETE FROM jobs WHERE id = ?", id); delErr != nil {
			return removed, fmt.Errorf("delete job %s: %w", id, delErr)
		}
		removed++
	}
	return removed, nil
}

// removeJobFiles removes a job's log and container log; a file that is not there is not an error.
func removeJobFiles(dataDir, id string) error {
	for _, path := range []string{LogPath(dataDir, id), ContainerLogPath(dataDir, id)} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
