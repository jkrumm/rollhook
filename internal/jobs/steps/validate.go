package steps

import (
	"fmt"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/db"
)

// Validate checks that the paths of the stack's compose files are absolute, that the files load merged
// as the rollout of imageTag merges them, and that the named service satisfies all rolling-deploy requirements (see
// composecheck.CheckService). It returns every problem at once, joined, so one failed deploy
// shows all that is wrong.
func Validate(stack composecheck.Stack, service, imageTag string, logFn func(string)) error {
	problems := composecheck.CheckService(stack, service, imageTag)
	if len(problems) == 0 {
		return nil
	}
	if logFn != nil {
		for _, p := range problems {
			logFn(fmt.Sprintf("[validate] %s: %s (%s)", p.Kind, p.Message, p.Hint))
		}
	}
	return fail(db.FailureComposeInvalid, composecheck.ProblemsError(problems))
}
