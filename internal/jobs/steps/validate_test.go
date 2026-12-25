package steps_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
)

func writeCompose(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write compose: %v", err)
	}
	return path
}

func TestValidate_RelativePath(t *testing.T) {
	err := steps.Validate(composecheck.FileStack("compose.yml"), "web", "myapp:v1", nil)
	if err == nil {
		t.Error("expected error for relative path")
	}
}

func TestValidate_MissingFile(t *testing.T) {
	err := steps.Validate(composecheck.FileStack("/tmp/rollhook-nonexistent-xyz/compose.yml"), "web", "myapp:v1", nil)
	if err == nil {
		t.Fatal("expected error for missing file")
	}
	if !strings.Contains(err.Error(), "compose file not found") {
		t.Errorf("expected error to mention compose file not found, got: %q", err)
	}
}

func TestValidate_InvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, "{bad: yaml: [broken\n")
	err := steps.Validate(composecheck.FileStack(path), "web", "myapp:v1", nil)
	if err == nil {
		t.Fatal("expected error for invalid YAML")
	}
	if !strings.Contains(err.Error(), "compose file invalid") {
		t.Errorf("expected error to mention compose file invalid, got: %q", err)
	}
}

func TestValidate_ServiceNotFound(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, `
services:
  api:
    image: myapp:v1
`)
	err := steps.Validate(composecheck.FileStack(path), "web", "myapp:v1", nil)
	if err == nil {
		t.Fatal("expected error for missing service")
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected error to mention not found, got: %q", err)
	}
}

func TestValidate_Success(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, `
services:
  web:
    image: ${IMAGE_TAG:-localhost:7700/myapp:v1}
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8080/health"]
      interval: 5s
      timeout: 3s
      retries: 3
`)
	err := steps.Validate(composecheck.FileStack(path), "web", "localhost:7700/myapp:v1", nil)
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestValidate_RequiredVarResolvedFromDotEnv(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, `
services:
  web:
    image: ${IMAGE_TAG:-localhost:7700/myapp:v1}
    environment:
      TOKEN: ${APP_TOKEN:?APP_TOKEN must be set}
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8080/health"]
`)
	if err := steps.Validate(composecheck.FileStack(path), "web", "localhost:7700/myapp:v1", nil); err == nil {
		t.Fatal("expected error when required variable is missing")
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("APP_TOKEN=secret\n"), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	if err := steps.Validate(composecheck.FileStack(path), "web", "localhost:7700/myapp:v1", nil); err != nil {
		t.Errorf("unexpected error with .env present: %v", err)
	}
}

func TestValidate_BuildOnlyService(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, `
services:
  web:
    build: .
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8080/health"]
      interval: 5s
      timeout: 3s
      retries: 3
`)
	// Build-only service has no image: field — IMAGE_TAG check is skipped
	err := steps.Validate(composecheck.FileStack(path), "web", "myapp:v1", nil)
	if err != nil {
		t.Errorf("unexpected error for build-only service: %v", err)
	}
}

func TestValidate_HealthcheckRequiredFails(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, `
services:
  web:
    image: ${IMAGE_TAG:-myapp:v1}
`)
	err := steps.Validate(composecheck.FileStack(path), "web", "myapp:v1", nil)
	if err == nil {
		t.Error("expected error when healthcheck is missing")
	}
	if !strings.Contains(err.Error(), "healthcheck") {
		t.Errorf("expected error to mention healthcheck, got: %q", err)
	}
}

func TestValidate_HealthcheckDisabledFails(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, `
services:
  web:
    image: ${IMAGE_TAG:-myapp:v1}
    healthcheck:
      disable: true
`)
	err := steps.Validate(composecheck.FileStack(path), "web", "myapp:v1", nil)
	if err == nil {
		t.Error("expected error when healthcheck is disabled")
	}
	if !strings.Contains(err.Error(), "healthcheck") {
		t.Errorf("expected error to mention healthcheck, got: %q", err)
	}
}

func TestValidate_PortsBindingFails(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, `
services:
  web:
    image: ${IMAGE_TAG:-myapp:v1}
    ports:
      - "3000:3000"
    healthcheck:
      test: ["CMD", "true"]
      interval: 5s
      timeout: 3s
      retries: 3
`)
	err := steps.Validate(composecheck.FileStack(path), "web", "myapp:v1", nil)
	if err == nil {
		t.Error("expected error for port bindings")
	}
	if !strings.Contains(err.Error(), "ports") {
		t.Errorf("expected error to mention ports, got: %q", err)
	}
}

func TestValidate_ContainerNameFails(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, `
services:
  web:
    image: ${IMAGE_TAG:-myapp:v1}
    container_name: myapp
    healthcheck:
      test: ["CMD", "true"]
      interval: 5s
      timeout: 3s
      retries: 3
`)
	err := steps.Validate(composecheck.FileStack(path), "web", "myapp:v1", nil)
	if err == nil {
		t.Error("expected error for container_name")
	}
	if !strings.Contains(err.Error(), "container_name") {
		t.Errorf("expected error to mention container_name, got: %q", err)
	}
}

// A plain image line is deployable: the rollout swaps the image through an override file.
func TestValidate_HardcodedImageIsAccepted(t *testing.T) {
	dir := t.TempDir()
	path := writeCompose(t, dir, `
services:
  web:
    image: myapp:latest
    healthcheck:
      test: ["CMD", "true"]
      interval: 5s
      timeout: 3s
      retries: 3
`)
	if err := steps.Validate(composecheck.FileStack(path), "web", "myapp:v2", nil); err != nil {
		t.Errorf("hardcoded image rejected: %v", err)
	}
}
