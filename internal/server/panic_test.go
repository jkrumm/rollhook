package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/docker/dockertest"
)

// panickingDaemon panics on a container listing, inside the handler that asked.
type panickingDaemon struct{ *dockertest.Fake }

func (panickingDaemon) ListContainers(context.Context, docker.ListContainersOptions) ([]docker.Container, error) {
	panic("kaboom")
}

func TestServe_APanicIsAnError(t *testing.T) {
	log := capture(t)
	s := start(t, func(p *Params) { p.Docker = panickingDaemon{dockertest.New()} })
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.url+"/deploy/check", strings.NewReader(`{"image_tag":"reg/app:v1"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+pushToken)
	req.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
	}
	s.stop()
	<-s.done
	if !strings.Contains(log.String(), "level=ERROR") || !strings.Contains(log.String(), "kaboom") {
		t.Errorf("log = %q", log.String())
	}
}
