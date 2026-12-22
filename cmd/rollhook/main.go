// rollhook is the server ("rollhook serve") and the command line that talks to it.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/jkrumm/rollhook/internal/cli"
	"github.com/jkrumm/rollhook/internal/server"
)

// version is the release this binary was built from; release.yml sets it with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run picks the verb and returns the process exit code. Only "serve" does not return until the server stops.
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
		if err := server.Run(context.Background()); err != nil {
			fmt.Fprintf(stderr, "rollhook: %v\n", err)
			return 1
		}
		return 0
	case "token":
		return runToken(args[1:], stdout, stderr)
	case "health":
		return cli.Health(args[1:], stderr)
	case "ship", "status", "doctor", "deploy", "rollback", "validate", "jobs", "logs", "why", "verify", "version", "--version":
		return cli.Main(args[0], args[1:], version, stdout, stderr)
	case "help", "-h", "--help":
		fmt.Fprintf(stdout, "%s", usage)
		return 0
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
	return 2
}
