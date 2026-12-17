package middleware

import "github.com/jkrumm/rollhook/internal/accesstoken"

// accessOperations is the one table of what an access token may call: operation
// ID to the weakest scope that may call it. An operation not listed is refused to
// every access token (default deny), so a new route is closed to agents until it
// is added here. The huma operations are identified by their OperationID; the
// chi route GET /jobs/{id}/logs by the ID of the same name in the OpenAPI spec.
//
// Neither scope appears on POST /auth/token or on /v2: those are not operations
// of this table, so they are refused, and a push credential never comes from here.
var accessOperations = map[string]accesstoken.Scope{
	"get-services":           accesstoken.Read,
	"get-jobs":               accesstoken.Read,
	"get-job":                accesstoken.Read,
	"stream-job-logs":        accesstoken.Read,
	"get-job-container-logs": accesstoken.Read,
	"post-deploy":            accesstoken.Operate,
	"post-rollback":          accesstoken.Operate,
}

// accessAllowed reports whether a token with claims may call operationID.
func accessAllowed(claims accesstoken.Claims, operationID string) bool {
	need, listed := accessOperations[operationID]
	return listed && claims.Scope.Includes(need)
}
