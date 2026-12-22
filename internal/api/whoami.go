package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jkrumm/rollhook/internal/token"
)

// kindAccess is the one kind GET /whoami answers: only access tokens may call it.
const kindAccess = "access"

type whoamiOutput struct {
	Body struct {
		Kind  string `json:"kind" enum:"access" doc:"access: an access token"`
		Scope string `json:"scope" doc:"What the caller may do: the access token's scope (read, operate or push)"`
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
		Description: "Returns the kind, scope and name of the bearer token. Requires an access token of any scope; a deploy token is refused.",
		Tags:        []string{"Auth"},
		Security:    []map[string][]string{{"bearer": {}}},
	}, func(ctx context.Context, _ *struct{}) (*whoamiOutput, error) {
		out := &whoamiOutput{}
		claims, _ := token.AccessFromContext(ctx) // only an access token reaches this handler
		out.Body.Kind, out.Body.Scope, out.Body.Name = kindAccess, string(claims.Scope), claims.Name
		return out, nil
	})
}
