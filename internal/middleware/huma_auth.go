package middleware

import (
	"github.com/danielgtaylor/huma/v2"

	oidcpkg "github.com/jkrumm/rollhook/internal/oidc"
)

// HumaAuth returns a huma middleware that enforces bearer token auth for operations
// with a Security requirement; authenticate holds the rules. Pass nil as verifier to
// disable OIDC support.
func HumaAuth(api huma.API, secret string, verifier oidcpkg.Verifiable) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		op := ctx.Operation()
		if len(op.Security) == 0 {
			next(ctx)
			return
		}
		d := authenticate(ctx.Context(), secret, verifier, ctx.Header("Authorization"), op.OperationID)
		if d.status != 0 {
			_ = huma.WriteErr(api, ctx, d.status, d.msg)
			return
		}
		next(huma.WithContext(ctx, withDecision(ctx.Context(), d)))
	}
}
