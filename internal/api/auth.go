package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/jobs/steps"
	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
	"github.com/jkrumm/rollhook/internal/receiver"
	"github.com/jkrumm/rollhook/internal/token"
)

type TokenInput struct {
	Body struct {
		ImageName string `json:"image_name" required:"true" doc:"Image repository without tag: a bare name (myapp), a path suffix (org/myapp) or the full repository (ghcr.io/org/myapp). Matched on whole path segments against the image of the running service, else of its newest stopped container; a registry-qualified name only matches that registry."`
		Project   string `json:"project,omitempty" doc:"Compose project (com.docker.compose.project) of the target service. Only needed when the image runs in more than one Compose service."`
		Service   string `json:"service,omitempty" doc:"Compose service (com.docker.compose.service) of the target service. Only needed when the image runs in more than one Compose service."`
	}
}

type TokenOutput struct {
	Status int
	Body   struct {
		Token  string `json:"token" doc:"Registry password for docker login"`
		Secret string `json:"secret" doc:"Short-lived deploy token (not ROLLHOOK_SECRET), bound to the full image repository and Compose service that was discovered: valid as Bearer for POST /deploy of that repository to that service and GET /jobs/{id} and /jobs/{id}/logs of its jobs. Sensitive credential, valid for 30 minutes and only invalidated early by rotating ROLLHOOK_SECRET: never log it; in GitHub Actions mask it with ::add-mask:: before use."`
	}
}

// RegisterAuthToken serves POST /auth/token. publicURL is ROLLHOOK_URL: the host
// of the registry token's scope, as the push receiver names it. appsDir is
// ROLLHOOK_APPS_DIR: where an app with no container at all is found.
func RegisterAuthToken(humaAPI huma.API, secret, publicURL string, cli dockerpkg.API, appsDir string) {
	huma.Register(humaAPI, huma.Operation{
		OperationID: "post-auth-token",
		Method:      http.MethodPost,
		Path:        "/auth/token",
		Summary:     "Exchange a GitHub Actions OIDC JWT for a registry credential and a scoped deploy token",
		Description: "Validates the OIDC token and checks allowed_repos/allowed_refs labels on the running service, else on the newest stopped container of its image, else on the service's entry in a compose file under ROLLHOOK_APPS_DIR. Returns a registry password scoped to the repository that service runs for docker login and a short-lived deploy token scoped to that service (POST /deploy, GET /jobs/{id}, GET /jobs/{id}/logs). Never returns ROLLHOOK_SECRET. PR refs are always denied.",
		Tags:        []string{"Auth"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, input *TokenInput) (*TokenOutput, error) {
		// Require OIDC — a caller without a verified JWT has no claims injected.
		claims, ok := oidcpkg.ClaimsFromContext(ctx)
		if !ok {
			return nil, huma.NewError(http.StatusForbidden, "OIDC token required for registry credential exchange")
		}

		// Hard-deny PRs — same as /deploy.
		if strings.HasPrefix(claims.Ref, "refs/pull/") {
			return nil, huma.NewError(http.StatusForbidden, "PR ref is not allowed")
		}

		// Validate image_name: must be non-empty, trimmed, and tag-free (no colon).
		imageName := strings.TrimSpace(input.Body.ImageName)
		if imageName == "" || strings.Contains(imageName, ":") {
			return nil, huma.NewError(http.StatusBadRequest, "image_name must be a non-empty name without a tag, e.g. myapp")
		}

		// Discover the container to get its labels, then check allowed_repos/refs.
		// A running container wins, then a stopped one; with none, the compose file under ROLLHOOK_APPS_DIR (the first
		// deploy). Fail-secure: found by neither, deny.
		disc, err := steps.Discover(ctx, cli, imageName+":latest", steps.Target{
			Project: strings.TrimSpace(input.Body.Project),
			Service: strings.TrimSpace(input.Body.Service),
		}, appsDir)
		if err != nil {
			return nil, tokenDiscoverError(cli, claims, imageName, err)
		}
		if err := checkOIDCLabels(claims, disc.Labels); err != nil {
			logTokenRefusal(claims, imageName, err)
			return nil, huma.NewError(http.StatusForbidden, tokenDenied)
		}

		out := &TokenOutput{}
		out.Status = http.StatusOK
		// Both credentials are short-lived HMAC tokens — never the static secret.
		// Both are bound to the repository the discovered Compose service runs,
		// never to the caller's image_name: the registry token to its /v2/ path on this host,
		// the deploy token to the full repository and that service (and read
		// access to that repository's jobs).
		out.Body.Token = token.Mint(secret, token.Registry,
			token.Claims{Repo: receiver.Repository(publicURL, dockerpkg.RegistryPath(disc.Image))}, token.RegistryTTL)
		out.Body.Secret = token.Mint(secret, token.Deploy, token.Claims{
			Repo:    disc.Image,
			Project: disc.Project,
			Service: disc.Service,
		}, token.DeployTTL)
		return out, nil
	})
}

// The answers of POST /auth/token end up in the log of a CI run, public for a public repository, and it is
// asked before the caller is allowed anything: they name no host, raw error or service, the server's log does.
// rollhook-action matches the phrases. A service that does not exist and one the caller may not deploy get the
// same words, so the answer tells nobody which services exist.
const tokenDenied = "service not found, or this repository or ref may not deploy it — the RollHook server log says which"

func logTokenRefusal(claims oidcpkg.Claims, imageName string, err error) {
	slog.Warn("auth token refused", "image_name", imageName, "repository", claims.Repository, "ref", claims.Ref, "error", err)
}

// tokenDiscoverError is discoverError for POST /auth/token.
func tokenDiscoverError(cli dockerpkg.API, claims oidcpkg.Claims, imageName string, err error) error {
	switch {
	case errors.Is(err, dockerpkg.ErrDaemonUnreachable):
		slog.Error("docker daemon unreachable during service discovery", "docker_host", cli.DaemonHost(), "error", err)
		return huma.NewError(http.StatusServiceUnavailable, "RollHook cannot reach the Docker daemon — host-side fault (check DOCKER_HOST and the Docker socket / socket proxy), not a problem with the calling workflow")
	case errors.Is(err, steps.ErrAmbiguousImage):
		logTokenRefusal(claims, imageName, err)
		return huma.NewError(http.StatusConflict, "ambiguous image name: more than one repository or Compose service matches it — use the full image name, or pass project and service")
	case errors.Is(err, steps.ErrServiceNotFound):
		logTokenRefusal(claims, imageName, err)
		return huma.NewError(http.StatusForbidden, tokenDenied)
	default:
		slog.Error("service discovery failed", "image_name", imageName, "error", err)
		return huma.NewError(http.StatusInternalServerError, "service discovery failed — the RollHook server log says why")
	}
}

// discoverError maps a steps.Discover failure on an authorization path to an
// HTTP error. A missing service is a fail-secure 403, not a lookup miss.
func discoverError(cli dockerpkg.API, err error) error {
	switch {
	case errors.Is(err, dockerpkg.ErrDaemonUnreachable):
		slog.Error("docker daemon unreachable during service discovery",
			"docker_host", cli.DaemonHost(), "error", err)
		return huma.NewError(http.StatusServiceUnavailable, fmt.Sprintf(
			"RollHook cannot reach the Docker daemon at %s — host-side fault (check DOCKER_HOST and the Docker socket / socket proxy), not a problem with the calling workflow",
			cli.DaemonHost()))
	case errors.Is(err, steps.ErrAmbiguousImage):
		return huma.NewError(http.StatusConflict, err.Error())
	case errors.Is(err, steps.ErrServiceNotFound):
		// Fail-secure authorization denial: no container means
		// allowed_repos cannot be verified, so this is deliberately a 403,
		// not a lookup-miss status.
		return huma.NewError(http.StatusForbidden, "service not found — ensure the app has a Compose container on the host, or is declared in a compose file under ROLLHOOK_APPS_DIR, before requesting a registry credential or deploying with a deploy token")
	default:
		return huma.NewError(http.StatusInternalServerError, "service discovery failed: "+err.Error())
	}
}
