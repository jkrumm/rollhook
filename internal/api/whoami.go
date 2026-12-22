package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	dockerpkg "github.com/jkrumm/rollhook/internal/docker"
	"github.com/jkrumm/rollhook/internal/token"
)

// kindAccess is the one kind GET /whoami answers: only access tokens may call it.
const kindAccess = "access"

type whoamiOutput struct {
	Body struct {
		Kind  string `json:"kind" enum:"access" doc:"access: an access token"`
		Scope string `json:"scope" doc:"What the caller may do: the access token's scope (read, operate or push)"`
		Name  string `json:"name,omitempty" doc:"The name the access token was created with"`
		// Platform is what a client builds images for; absent when Docker does not answer.
		Platform string `json:"platform,omitempty" doc:"os/arch of the server's Docker daemon, e.g. linux/arm64: what an image must be built for. Absent when Docker does not answer"`
	}
}

// platformTimeout bounds the Docker call of GET /whoami, which answers without the platform rather than hang.
const platformTimeout = 3 * time.Second

// RegisterWhoami registers GET /whoami: what the bearer token is, so that a caller need not learn its scope by being
// refused, and the platform its images must be built for.
func RegisterWhoami(api huma.API, cli dockerpkg.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-whoami",
		Method:      http.MethodGet,
		Path:        "/whoami",
		Summary:     "Say what the caller's token is",
		Description: "Returns the kind, scope and name of the bearer token, and the platform of the server's Docker daemon. Requires an access token of any scope; a deploy token is refused.",
		Tags:        []string{"Auth"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, _ *struct{}) (*whoamiOutput, error) {
		out := &whoamiOutput{}
		claims, _ := token.AccessFromContext(ctx) // only an access token reaches this handler
		out.Body.Kind, out.Body.Scope, out.Body.Name = kindAccess, string(claims.Scope), claims.Name
		if cli != nil { // nil only where the spec is generated
			ctx, cancel := context.WithTimeout(ctx, platformTimeout)
			defer cancel()
			if platform, err := cli.Platform(ctx); err == nil {
				out.Body.Platform = platform
			}
		}
		return out, nil
	})
}
