// gendocs generates the OpenAPI spec from the registered huma operations and
// writes it to stdout. Run once to produce apps/dashboard/openapi.json:
//
//	go run ./cmd/gendocs > apps/dashboard/openapi.json
//
// Re-run whenever API operations change to keep the spec in sync.
package main

import (
	"encoding/json"
	"log"
	"os"

	"github.com/go-chi/chi/v5"

	"github.com/jkrumm/rollhook/internal/jobs"
	"github.com/jkrumm/rollhook/internal/server"
)

func main() {
	raw, err := json.Marshal(server.RegisterAPI(chi.NewRouter(), server.Params{}, &jobs.Executor{}).OpenAPI())
	if err != nil {
		log.Fatalf("marshal spec: %v", err)
	}
	// Through a map, which writes the keys in alphabetical order.
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		log.Fatalf("unmarshal spec: %v", err)
	}

	out, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		log.Fatalf("marshal spec: %v", err)
	}
	out = append(out, '\n')

	if _, err := os.Stdout.Write(out); err != nil {
		log.Fatal(err)
	}
}
