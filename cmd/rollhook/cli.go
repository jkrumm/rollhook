package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"github.com/jkrumm/rollhook/internal/accesstoken"
)

const (
	minSecretLen = 7
	maxNameLen   = 64
)

var errSecret = errors.New("ROLLHOOK_SECRET must be set and at least 7 characters")

const usage = `rollhook: webhook-driven rolling deployments for Docker Compose

Usage:
  rollhook serve                                      run the server
  rollhook token create --scope read|operate [--name <name>]
                                                      print an access token for an agent

Environment:
  ROLLHOOK_SECRET   signs every token; rotating it revokes them all
  ROLLHOOK_URL      with it, "token create" also prints the dashboard link
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches the command line and returns the process exit code. Only
// "serve" does not return until the server stops.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "%s", usage)
		return 2
	}
	switch args[0] {
	case "serve":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "rollhook serve takes no arguments, got %q\n\n%s", args[1], usage)
			return 2
		}
		serve()
		return 0
	case "token":
		return runToken(args[1:], stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprintf(stdout, "%s", usage)
		return 0
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
	return 2
}

// runToken handles "rollhook token create".
func runToken(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "create" {
		fmt.Fprintf(stderr, "usage: rollhook token create --scope read|operate [--name <name>]\n")
		return 2
	}
	fs := flag.NewFlagSet("rollhook token create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	scopeFlag := fs.String("scope", "", "what the token may do: read or operate")
	name := fs.String("name", "", "free text that says whose token this is")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	scope, ok := accesstoken.ParseScope(*scopeFlag)
	if !ok {
		fmt.Fprintf(stderr, "--scope must be read or operate, got %q\n", *scopeFlag)
		return 2
	}
	if err := validateName(*name); err != nil {
		fmt.Fprintf(stderr, "--name %v\n", err)
		return 2
	}
	secret := os.Getenv("ROLLHOOK_SECRET")
	if len(secret) < minSecretLen {
		fmt.Fprintf(stderr, "%v\n", errSecret)
		return 1
	}

	token := accesstoken.Mint(secret, accesstoken.Claims{Scope: scope, Name: *name})
	fmt.Fprintf(stdout, "%s\n", token)
	if url := strings.TrimRight(os.Getenv("ROLLHOOK_URL"), "/"); url != "" {
		fmt.Fprintf(stderr, "%s/#token=%s\n", url, token)
	}
	return 0
}

// validateName keeps a token name to short printable text.
func validateName(name string) error {
	if len(name) > maxNameLen {
		return fmt.Errorf("must be at most %d bytes", maxNameLen)
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return errors.New("must be printable text")
		}
	}
	return nil
}
