// rollhook-cli is the client of the release archives: every verb of rollhook except serve and token, and none of the
// server (no database, no Docker client, no telemetry) behind them.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/jkrumm/rollhook/internal/cli"
)

// version is the release this binary was built from; release.yml sets it with -ldflags "-X main.version=...".
var version = "dev"

const usage = `rollhook: rolling zero-downtime deployments for Docker Compose

` + cli.Usage + `

On the server itself: rollhook health. "serve" and "token create" run in the server container.

Environment:
  ROLLHOOK_URL      the server's address
  ROLLHOOK_TOKEN    a token from "rollhook token create" (ship needs --scope push)
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run picks the verb and returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintf(stderr, "%s", usage)
		return 2
	}
	switch args[0] {
	case "serve", "token":
		fmt.Fprintf(stderr, "rollhook %s runs in the server container: docker exec <container> rollhook %s\n", args[0], args[0])
		return 2
	case "health":
		return cli.Health(args[1:], stderr)
	case "help", "-h", "--help":
		fmt.Fprintf(stdout, "%s", usage)
		return 0
	}
	return cli.Main(args[0], args[1:], version, stdout, stderr)
}
