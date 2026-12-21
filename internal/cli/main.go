package cli

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"
)

// Main runs one verb of the command line against the server named by ROLLHOOK_URL, with the token of ROLLHOOK_TOKEN,
// and returns the exit code. It is what both binaries call: the server's rollhook and the client-only one.
func Main(verb string, args []string, version string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Run(ctx, verb, args, Env{
		URL:         os.Getenv("ROLLHOOK_URL"),
		Token:       os.Getenv("ROLLHOOK_TOKEN"),
		StrictToken: os.Getenv("ROLLHOOK_STRICT_TOKEN") == "1",
		Version:     version,
		Stdout:      stdout,
		Stderr:      stderr,
		Terminal:    isTerminal(stdout),
	})
}

// isTerminal reports whether w is a character device, such as a terminal.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
