package steps

import (
	"fmt"

	"github.com/jkrumm/rollhook/internal/composecheck"
	"github.com/jkrumm/rollhook/internal/db"
)

// Validate checks that composePath is absolute, the compose file is parseable,
// and the named service satisfies all rolling-deploy requirements (see
// composecheck.CheckService). It returns every problem at once, joined, so one failed deploy
// shows all that is wrong.
func Validate(composePath, service, imageTag string, logFn func(string)) error {
	problems := composecheck.CheckService(composePath, service)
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
