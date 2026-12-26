package cli

import (
	"context"
	"flag"
	"fmt"
	"path/filepath"

	"github.com/jkrumm/rollhook/internal/composecheck"
)

// ValidatedService is what validate reports for one service of the file.
type ValidatedService struct {
	Service  string    `json:"service,omitempty"`
	OK       bool      `json:"ok"`
	Problems []Problem `json:"problems"`
}

// ValidateResult is what validate prints as json.
type ValidateResult struct {
	File     string             `json:"file"`
	OK       bool               `json:"ok"`
	Services []ValidatedService `json:"services"`
}

// runValidate runs the checks of a deploy on a local compose file. It needs no server.
func runValidate(_ context.Context, env *Env, args []string) error {
	var service string
	p, err := env.parse("validate", "validate <compose.yml> [--service <service>] [--format json|plain]",
		"rollhook validate compose.yml", args, func(fs *flag.FlagSet) {
			fs.StringVar(&service, "service", "", "check this service only (default: every service whose image references IMAGE_TAG or that has a rollhook label)")
		})
	if err != nil {
		return err
	}
	if len(p.args) != 1 {
		return fail(ExitUsage, "rollhook validate --help", "validate takes one compose file, got %d arguments", len(p.args))
	}
	path, err := filepath.Abs(p.args[0])
	if err != nil {
		return fail(ExitUsage, "rollhook validate --help", "%v", err)
	}

	res := ValidateResult{File: path, OK: true, Services: []ValidatedService{}}
	total := 0
	for _, check := range composecheck.CheckFile(path, service) {
		vs := ValidatedService{Service: check.Service, OK: len(check.Problems) == 0, Problems: []Problem{}}
		for _, pr := range check.Problems {
			vs.Problems = append(vs.Problems, Problem{Kind: pr.Kind, Message: pr.Message, Hint: pr.Hint})
		}
		total += len(vs.Problems)
		res.OK = res.OK && vs.OK
		res.Services = append(res.Services, vs)
	}

	if p.format == formatJSON {
		if err := printJSON(env.Stdout, res); err != nil {
			return err
		}
	} else {
		for _, vs := range res.Services {
			name := orDash(vs.Service)
			if vs.OK {
				fmt.Fprintf(env.Stdout, "%s  ok\n", name)
				continue
			}
			fmt.Fprintf(env.Stdout, "%s  %s\n", name, problemCount(len(vs.Problems)))
			printProblems(env.Stdout, vs.Problems)
		}
	}
	if !res.OK {
		return fail(ExitFailed, "fix what the problems say, then rerun: rollhook validate "+p.args[0]+serviceFlags("", service), "%s has %s", p.args[0], problemCount(total))
	}
	return nil
}
