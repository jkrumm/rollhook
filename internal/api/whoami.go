package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jkrumm/rollhook/internal/token"
)

// What GET /whoami says about the static secret: it is no access token and no scope limits it.
const (
	kindSecret = "secret"
	kindAccess = "access"
	scopeFull  = "full"
)

type whoamiOutput struct {
	Body struct {
		Kind  string `json:"kind" enum:"access,secret" doc:"access: an access token; secret: ROLLHOOK_SECRET itself"`
		Scope string `json:"scope" doc:"What the caller may do: the access token's scope (read, operate or push), or full for the secret"`
		Name  string `json:"name,omitempty" doc:"The name the access token was created with"`
	}
}

// RegisterWhoami registers GET /whoami: what the bearer token is, so that a caller need not learn its scope by being refused.
func RegisterWhoami(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "get-whoami",
		Method:      http.MethodGet,
		Path:        "/whoami",
		Summary:     "Say what the caller's token is",
		Description: "Returns the kind, scope and name of the bearer token. Accepts the static ROLLHOOK_SECRET or an access token of any scope; a deploy token is refused.",
		Tags:        []string{"Auth"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, _ *struct{}) (*whoamiOutput, error) {
		out := &whoamiOutput{}
		if claims, ok := token.AccessFromContext(ctx); ok {
			out.Body.Kind, out.Body.Scope, out.Body.Name = kindAccess, string(claims.Scope), claims.Name
		} else {
			out.Body.Kind, out.Body.Scope = kindSecret, scopeFull
		}
		return out, nil
	})
}
