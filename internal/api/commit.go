package api

import (
	"net/url"
	"strings"
	"unicode"

	"github.com/jkrumm/rollhook/internal/db"
)

// Limits of a sent commit. A value over its limit is cut (message, author) or left out (sha, url):
// the commit describes a deploy and never fails one.
const (
	maxCommitMessage = 200
	maxCommitAuthor  = 100
	maxCommitSHA     = 64 // a SHA-256 object name
	maxCommitURL     = 2000
)

// CommitInput is the commit object of POST /deploy. It declares no limit, which huma would answer with a 422.
type CommitInput struct {
	SHA     string `json:"sha,omitempty" doc:"Commit hash, hexadecimal, at most 64 characters; anything else is left out"`
	Message string `json:"message,omitempty" doc:"Commit message; its first line is kept, cut to 200 characters"`
	Author  string `json:"author,omitempty" doc:"Commit author, cut to 100 characters"`
	URL     string `json:"url,omitempty" doc:"https link to the commit; any other link, one with credentials or one over 2000 characters is left out"`
}

// commit is what a job stores of the input: nil when nothing of it is kept.
func (in *CommitInput) commit() *db.Commit {
	if in == nil {
		return nil
	}
	c := db.Commit{
		SHA:     commitSHA(in.SHA),
		Message: commitLine(in.Message, maxCommitMessage),
		Author:  commitLine(in.Author, maxCommitAuthor),
		URL:     commitURL(in.URL),
	}
	if c == (db.Commit{}) {
		return nil
	}
	return &c
}

// commitLine is the first line of s without control and format characters, which would
// drive a terminal or reorder the text on screen, cut to limit characters.
func commitLine(s string, limit int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n\u2028\u2029"); i >= 0 {
		s = s[:i]
	}
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return ' '
		case r == '\u200d': // joins the parts of an emoji
			return r
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
	if runes := []rune(s); len(runes) > limit {
		s = string(runes[:limit])
	}
	return strings.TrimSpace(s)
}

func commitSHA(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxCommitSHA || strings.Trim(s, "0123456789abcdefABCDEF") != "" {
		return ""
	}
	return s
}

func commitURL(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxCommitURL || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return s
}
