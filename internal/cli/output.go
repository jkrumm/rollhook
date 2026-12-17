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
