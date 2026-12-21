package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

const (
	healthDefaultPort = "7700"
	healthTimeout     = 4 * time.Second
)

// runHealth is the image's HEALTHCHECK: the image holds no shell and no curl. It asks the server on this host
// for GET /health and exits 0 for a 2xx, 1 for anything else. It does not use ROLLHOOK_URL: the probe is for the
// process in this container, whatever its public address is.
func runHealth(args []string, stderr io.Writer) int {
	if len(args) > 0 {
		fmt.Fprintf(stderr, "rollhook health takes no arguments, got %q\n", args[0])
		return 2
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = healthDefaultPort
	}
	return probeHealth("http://localhost:"+port+"/health", stderr)
}

// probeHealth GETs url and reports the outcome as an exit code; the reason goes to stderr so that
// docker inspect shows it in the health log.
func probeHealth(url string, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), healthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		fmt.Fprintf(stderr, "rollhook health: %v\n", err)
		return 1
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintf(stderr, "rollhook health: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		fmt.Fprintf(stderr, "rollhook health: %s answered %s\n", url, resp.Status)
		return 1
	}
	return 0
}
