package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/jkrumm/rollhook/internal/cli"
	"github.com/jkrumm/rollhook/internal/config"
	"github.com/jkrumm/rollhook/internal/token"
)

const maxNameLen = 64

const usage = `rollhook: webhook-driven rolling deployments for Docker Compose

Server:
  rollhook serve                                      run the server
  rollhook token create --scope read|operate|push [--name <name>] [--ttl <duration>]
                                                      print an access token; without --ttl it never expires
  rollhook health                                     exit 0 when this host's server answers /health (the image's HEALTHCHECK)

Client (talks to a running server):
` + cli.Usage + `

Environment:
  ROLLHOOK_SECRET   server: signs every token; rotating it revokes them all
  ROLLHOOK_URL      server: required for "serve", its public address; "token create" prints the dashboard link; client: the server's address
  ROLLHOOK_TOKEN    client: a token from "rollhook token create", or ROLLHOOK_SECRET itself
  ROLLHOOK_STRICT_TOKEN  client: 1 refuses a ROLLHOOK_TOKEN that is not a token
`

// runToken handles "rollhook token create".
func runToken(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "create" {
		fmt.Fprintf(stderr, "usage: rollhook token create --scope read|operate|push [--name <name>] [--ttl <duration>]\n")
		return 2
	}
	fs := flag.NewFlagSet("rollhook token create", flag.ContinueOnError)
	fs.SetOutput(stderr)
	scopeFlag := fs.String("scope", "", "what the token may do: read, operate or push")
	name := fs.String("name", "", "free text that says whose token this is")
	ttl := fs.Duration("ttl", 0, "how long the token is valid, for example 720h (default: it never expires)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	scope, ok := token.ParseScope(*scopeFlag)
	if !ok {
		fmt.Fprintf(stderr, "--scope must be read, operate or push, got %q\n", *scopeFlag)
		return 2
	}
	ttlSet := false
	fs.Visit(func(f *flag.Flag) { ttlSet = ttlSet || f.Name == "ttl" })
	if ttlSet && *ttl < time.Second {
		fmt.Fprintf(stderr, "--ttl must be at least 1s, got %s\n", *ttl)
		return 2
	}
	if err := validateName(*name); err != nil {
		fmt.Fprintf(stderr, "--name %v\n", err)
		return 2
	}
	secret, err := config.Secret()
	if err != nil {
		fmt.Fprintf(stderr, "%v\n", err)
		return 1
	}

	minted := token.Mint(secret, token.Access, token.Claims{Scope: scope, Name: *name}, *ttl)
	fmt.Fprintf(stdout, "%s\n", minted)
	if url := strings.TrimRight(os.Getenv("ROLLHOOK_URL"), "/"); url != "" {
		fmt.Fprintf(stderr, "%s/#token=%s\n", url, minted)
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
