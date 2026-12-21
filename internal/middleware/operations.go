package middleware

import "github.com/jkrumm/rollhook/internal/token"

// accessOperations is the one table of what an access token may call: operation
// ID to the weakest scope that may call it. An operation not listed is refused to
// every access token (default deny), so a new route is closed to agents until it
// is added here. The huma operations are identified by their OperationID; the
// chi route GET /jobs/{id}/logs by the ID of the same name in the OpenAPI spec.
//
// Neither scope appears on POST /auth/token or on /v2: those are not operations
// of this table, so they are refused, and a push credential never comes from here.
var accessOperations = map[string]token.Scope{
	"get-services":           token.Read,
	"get-jobs":               token.Read,
	"get-job":                token.Read,
	"stream-job-logs":        token.Read,
	"get-job-container-logs": token.Read,
	"post-deploy-check":      token.Read,
	"get-service-logs":       token.Read,
	"post-deploy":            token.Operate,
	"post-rollback":          token.Operate,
}

// deployOperations are the only operations a service-scoped deploy token may call:
// POST /deploy and read access to the jobs of its repository. Handlers enforce the
// scope itself (full image repository + Compose service).
var deployOperations = map[string]bool{
	"post-deploy":     true,
	"get-job":         true,
	"stream-job-logs": true,
}

// accessAllowed reports whether a token with claims may call operationID.
func accessAllowed(claims token.Claims, operationID string) bool {
	need, listed := accessOperations[operationID]
	return listed && claims.Scope.Includes(need)
}
