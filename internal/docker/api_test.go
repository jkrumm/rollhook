package docker

import (
	"context"
	"strings"
	"testing"
)

// --- Unit tests for unexported helpers (no Docker required) ---

func TestIsLocalhost(t *testing.T) {
	cases := []struct {
		imageTag string
		want     bool
	}{
		{"localhost:7700/app:v1", true},
		{"localhost:5000/rollhook-e2e-hello:v1", true},
		{"127.0.0.1:5000/app:latest", true},
		{"registry.jkrumm.com/app:v1", false},
		{"ghcr.io/user/app:sha256-abc", false},
		{"docker.io/library/nginx:latest", false},
		{"nginx:latest", false},
		{"nginx", false},
	}
	for _, tc := range cases {
		got := isLocalhost(tc.imageTag)
		if got != tc.want {
			t.Errorf("isLocalhost(%q) = %v, want %v", tc.imageTag, got, tc.want)
		}
	}
}

func TestIsOwnRegistry(t *testing.T) {
	t.Run("localhost is own while ROLLHOOK_URL is unset", func(t *testing.T) {
		t.Setenv("ROLLHOOK_URL", "")
		if !IsOwnRegistry("localhost:7700/app:v1") {
			t.Error("localhost should be own without ROLLHOOK_URL")
		}
		if IsOwnRegistry("rollhook.example.com/app:v1") {
			t.Error("without ROLLHOOK_URL, external hosts must not match")
		}
	})

	t.Run("with ROLLHOOK_URL only its host is own", func(t *testing.T) {
		t.Setenv("ROLLHOOK_URL", "https://rollhook.example.com")
		if !IsOwnRegistry("rollhook.example.com/app:v1") {
			t.Error("expected rollhook.example.com to match its own ROLLHOOK_URL")
		}
		if IsOwnRegistry("ghcr.io/user/app:v1") {
			t.Error("ghcr.io must not match a different ROLLHOOK_URL")
		}
		if IsOwnRegistry("localhost:7700/app:v1") {
			t.Error("the receiver names pushes with the ROLLHOOK_URL host, so a localhost reference is never loaded")
		}
	})

	t.Run("ROLLHOOK_URL with port matches", func(t *testing.T) {
		t.Setenv("ROLLHOOK_URL", "https://rollhook.example.com:8443")
		if !IsOwnRegistry("rollhook.example.com:8443/app:v1") {
			t.Error("expected host:port match")
		}
		if IsOwnRegistry("rollhook.example.com/app:v1") {
			t.Error("plain host without port must not match host:port URL")
		}
	})

	t.Run("malformed ROLLHOOK_URL is ignored", func(t *testing.T) {
		t.Setenv("ROLLHOOK_URL", "::not a url::")
		if IsOwnRegistry("rollhook.example.com/app:v1") {
			t.Error("malformed URL should not match anything")
		}
		if !IsOwnRegistry("localhost:7700/app:v1") {
			t.Error("a malformed URL leaves localhost as the receiver's host")
		}
	})
}

func TestExtractHost(t *testing.T) {
	cases := []struct {
		imageTag string
		want     string
	}{
		{"localhost:7700/app:v1", "localhost:7700"},
		{"127.0.0.1:5000/app:latest", "127.0.0.1:5000"},
		{"registry.jkrumm.com/app:v1", "registry.jkrumm.com"},
		{"ghcr.io/user/repo:latest", "ghcr.io"},
		{"nginx:latest", ""},
		{"nginx", ""},
	}
	for _, tc := range cases {
		got := extractHost(tc.imageTag)
		if got != tc.want {
			t.Errorf("extractHost(%q) = %q, want %q", tc.imageTag, got, tc.want)
		}
	}
}

func TestParsePullStream(t *testing.T) {
	t.Run("forwards high-signal events only", func(t *testing.T) {
		ndjson := strings.Join([]string{
			`{"status":"Pulling from library/hello-world","id":"latest"}`,
			`{"status":"Pulling fs layer","progressDetail":{},"id":"abc123"}`,
			`{"status":"Downloading","progressDetail":{"current":1024,"total":8192},"id":"abc123"}`,
			`{"status":"Pull complete","progressDetail":{},"id":"abc123"}`,
			`{"status":"Digest: sha256:abc123def456"}`,
			`{"status":"Status: Downloaded newer image for hello-world:latest"}`,
		}, "\n")

		var logged []string
		err := parsePullStream(strings.NewReader(ndjson), func(line string) {
			logged = append(logged, line)
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		want := []string{
			"Status: Downloaded newer image for hello-world:latest",
		}
		if len(logged) != len(want) {
			t.Errorf("got %d log lines, want %d: %v", len(logged), len(want), logged)
			return
		}
		for i, w := range want {
			if logged[i] != w {
				t.Errorf("log[%d] = %q, want %q", i, logged[i], w)
			}
		}
	})

	t.Run("already exists events are suppressed", func(t *testing.T) {
		ndjson := `{"status":"Already exists","progressDetail":{},"id":"abc123"}`
		var logged []string
		_ = parsePullStream(strings.NewReader(ndjson), func(line string) {
			logged = append(logged, line)
		})
		if len(logged) != 0 {
			t.Errorf("expected no log lines, got %v", logged)
		}
	})

	t.Run("returns error on pull error event", func(t *testing.T) {
		ndjson := `{"error":"no basic auth credentials","errorDetail":{"message":"no basic auth credentials"}}`
		err := parsePullStream(strings.NewReader(ndjson), func(string) {})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !strings.Contains(err.Error(), "no basic auth credentials") {
			t.Errorf("error message mismatch: %v", err)
		}
	})

	t.Run("skips malformed NDJSON lines", func(t *testing.T) {
		ndjson := strings.Join([]string{
			`not valid json`,
			`{"status":"Pull complete"}`,
			`{"status":"Status: Image is up to date for hello-world:latest"}`,
			`{broken`,
		}, "\n")
		var logged []string
		err := parsePullStream(strings.NewReader(ndjson), func(line string) {
			logged = append(logged, line)
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(logged) != 1 || logged[0] != "Status: Image is up to date for hello-world:latest" {
			t.Errorf("expected ['Status: ...'], got %v", logged)
		}
	})

	t.Run("skips blank lines", func(t *testing.T) {
		var count int
		err := parsePullStream(strings.NewReader("\n\n\n"), func(string) { count++ })
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if count != 0 {
			t.Errorf("expected 0 log lines, got %d", count)
		}
	})
}

func TestRepoFromRef(t *testing.T) {
	cases := []struct {
		ref  string
		want string
	}{
		{"registry.example.com:5000/app:v1", "registry.example.com:5000/app"},
		{"registry.example.com:5000/app@sha256:deadbeef", "registry.example.com:5000/app"},
		{"app@sha256:deadbeef", "app"},
		{"nginx:latest", "nginx"},
		{"nginx", "nginx"},
		{"localhost:5000/app", "localhost:5000/app"},
	}
	for _, tc := range cases {
		got := RepoFromRef(tc.ref)
		if got != tc.want {
			t.Errorf("RepoFromRef(%q) = %q, want %q", tc.ref, got, tc.want)
		}
	}
}

func TestIsStale(t *testing.T) {
	for state, want := range map[string]bool{
		"running": false, "restarting": false, "paused": false,
		"exited": true, "created": true, "dead": true,
	} {
		if got := IsStale(Container{State: state}); got != want {
			t.Errorf("IsStale(%q) = %v, want %v", state, got, want)
		}
	}
}

// --- Integration tests (require a running Docker daemon) ---

func TestListRunningContainers_Integration(t *testing.T) {
	cli, err := NewClient()
	if err != nil {
		t.Skip("Docker not available:", err)
	}
	if err := cli.Ping(context.Background()); err != nil {
		cli.Close()
		t.Skip("Docker daemon not reachable:", err)
	}
	defer cli.Close()

	containers, err := ListRunningContainers(context.Background(), cli)
	if err != nil {
		t.Fatalf("ListRunningContainers error: %v", err)
	}
	t.Logf("found %d running containers", len(containers))
}

func TestPullImage_Integration(t *testing.T) {
	cli, err := NewClient()
	if err != nil {
		t.Skip("Docker not available:", err)
	}
	if err := cli.Ping(context.Background()); err != nil {
		cli.Close()
		t.Skip("Docker daemon not reachable:", err)
	}
	defer cli.Close()

	var logged []string
	err = PullImage(context.Background(), cli, "hello-world:latest", func(line string) {
		logged = append(logged, line)
		t.Logf("[pull] %s", line)
	})
	if err != nil {
		t.Fatalf("PullImage error: %v", err)
	}
	if len(logged) == 0 {
		t.Error("expected at least one log line from pull stream")
	}
}
