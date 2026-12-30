package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
)

// Exit codes. Every verb ends with one of them; the table is part of the CLI's contract.
const (
	ExitOK            = 0
	ExitFailed        = 1
	ExitUsage         = 2
	ExitUnauthorised  = 3
	ExitNotFound      = 4
	ExitConflict      = 5
	ExitConfirmation  = 6 // reserved for verbs that change a running service and ask first
	ExitNetwork       = 7
	ExitRateLimited   = 8
	ExitServerVersion = 9
	ExitPending       = 10
)

// Output formats of --format.
const (
	formatJSON  = "json"
	formatPlain = "plain"
)

// cliError ends a verb: the exit code, and one line for stderr that ends with the next command to run.
type cliError struct {
	code int
	msg  string
	next string
}

func (e *cliError) Error() string {
	if e.next == "" {
		return e.msg
	}
	return e.msg + ": " + e.next
}

func fail(code int, next, format string, args ...any) *cliError {
	return &cliError{code: code, msg: fmt.Sprintf(format, args...), next: next}
}

// printJSON writes v as indented JSON followed by a newline.
func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// printLine writes v as one compact line of JSON.
func printLine(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// errorLine is what a failed verb writes on stderr in json.
type errorLine struct {
	Error string `json:"error"`
	Code  int    `json:"code"` // the exit code
	Next  string `json:"next"` // the command to run next, "" when there is none
}

// jsonErrors reports whether a failure is written as JSON: --format json, or no --format away from a terminal.
// It reads the raw arguments, because the failure may be that they do not parse.
func jsonErrors(args []string, terminal bool) bool {
	format := ""
	for i, a := range args {
		if a == "--" {
			break
		}
		flagName, value, joined := strings.Cut(a, "=")
		if flagName != "--format" && flagName != "-format" {
			continue
		}
		if !joined && i+1 < len(args) {
			value = args[i+1]
		}
		format = value
	}
	return format == formatJSON || (format != formatPlain && !terminal)
}

// outputs is the "Output (json):" line of each verb's --help: its fields and its exit codes. apps/marketing/src/docs/cli.mdx holds the same shapes.
var outputs = map[string]string{
	"ship":     "the finished job {id, app, status, image_tag, failure, ...}; with --dry-run or a failed check {ok, service, compose_path, current, next, problems, image, platform, context, from}. Exit 0 ok, 1 failed, 2 usage, 3 not authorised, 4 no such local image, 5 conflict, 7 network, 8 rate limited, 9 server version, 10 still running.",
	"status":   "[{name, version, state, replicas, replicas_healthy, last_job {id, status, finished_at, commit}}]; with a service or --full [{project, service, image, version, digest, state, replicas [{id, health, started_at}], last_job, rollback_to}]. Exit 0 ok, 1 --check found a fault, 2 usage, 3 not authorised, 4 no such service, 7 network, 9 server version.",
	"doctor":   "{server_version, cli_version, scope, docker, services {total, unhealthy, stopped, last_failed}}. Exit 0 fine, 1 not fine, 2 usage, 3 not authorised, 7 network, 9 server version.",
	"deploy":   "{job_id, app, status}; with --wait the job {id, app, status, image_tag, failure, ...}; with --dry-run {ok, service, compose_path, current, next, problems}. Exit 0 ok, 1 failed, 2 usage, 3 not authorised, 4 not found, 5 conflict, 7 network, 8 rate limited, 9 server version, 10 still running.",
	"rollback": "{job_id, app, image_tag, status}; with --wait the job {id, app, status, image_tag, failure, ...}. Exit 0 ok, 1 failed, 2 usage, 3 not authorised, 4 no such service, 5 nothing to roll back to, 7 network, 9 server version, 10 still running.",
	"validate": "{file, ok, services [{service, ok, problems [{kind, message, hint}]}]}. Exit 0 ok, 1 problems, 2 usage.",
	"jobs":     "[{id, app, status, image_tag, trigger, service, error, failure, commit, created_at, updated_at}]; --full adds compose_path, project and trace_id. Exit 0 ok, 2 usage, 3 not authorised, 7 network, 9 server version.",
	"logs":     "one object a line: {ts, step, msg}; container output {msg}, with --service {replica, msg}. Exit 0 ok, 1 a replica was unreadable, 2 usage, 3 not authorised, 4 not found, 5 ambiguous job ID, 7 network, 9 server version, 10 job still running.",
	"why":      "{project, service, state, failed, summary, job, failure {kind, message, hint, container}, job_log, container_output {source, lines}}. Exit 0 ok, 2 usage, 3 not authorised, 4 no such service, 7 network, 9 server version.",
	"verify":   "{project, service, sha, version, state, replicas, replicas_healthy, verified, reason, failure {job_id, kind, hint}}. Exit 0 verified, 1 not, 2 usage, 3 not authorised, 4 no such service, 7 network, 9 server version, 10 deploy pending.",
	"version":  "{version}. Exit 0 ok, 2 usage.",
}

// table writes rows as aligned columns; the first row is the header.
func table(w io.Writer, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		fmt.Fprintf(tw, "%s\n", strings.TrimRight(strings.Join(row, "\t"), "\t"))
	}
	_ = tw.Flush()
}

// age renders the time since t as "12m ago", "3h ago" or "2d ago".
func age(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < 0:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// firstLine returns s up to its first newline, cut to max runes.
func firstLine(s string, max int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	r := []rune(line)
	if len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return line
}

// short returns the first n characters of s.
func short(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
