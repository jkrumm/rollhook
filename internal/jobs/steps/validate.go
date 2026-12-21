package steps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/sirupsen/logrus"
	"go.yaml.in/yaml/v4"

	"github.com/jkrumm/rollhook/internal/db"
)

// rawComposeService holds only the image field, parsed without variable substitution.
type rawComposeService struct {
	Image string `yaml:"image"`
}

type rawComposeFile struct {
	Services map[string]rawComposeService `yaml:"services"`
}

// ComposeServiceUsesImageTag reports whether the raw image field of service in
// the compose file at composePath references IMAGE_TAG, the old way to mark a service
// RollHook deploys (the rollhook.allowed_repos label is the other). A file that cannot
// be read or parsed answers false.
func ComposeServiceUsesImageTag(composePath, service string) bool {
	return strings.Contains(rawImage(composePath, service), "IMAGE_TAG")
}

// LabelAllowedRepos is the service label that marks a service RollHook may deploy for the listed repositories.
const LabelAllowedRepos = "rollhook.allowed_repos"

// Problem kinds, as reported by CheckService and the dry run.
const (
	ProblemComposePath         = "compose_path"
	ProblemComposeNotFound     = "compose_not_found"
	ProblemComposeInvalid      = "compose_invalid"
	ProblemServiceNotFound     = "service_not_found"
	ProblemPorts               = "ports"
	ProblemContainerName       = "container_name"
	ProblemHealthcheck         = "healthcheck"
	ProblemNoDeployableService = "no_deployable_service"
)

// Problem is one reason a service cannot be rolled out, with the change that fixes it.
type Problem struct {
	Kind    string `json:"kind" doc:"What is wrong, one of a fixed set such as ports, healthcheck or container_name"`
	Message string `json:"message" doc:"What is wrong"`
	Hint    string `json:"hint" doc:"The change that fixes it"`
}

// ServiceCheck is the outcome of checking one service of a compose file.
type ServiceCheck struct {
	Service  string // empty for a problem of the whole file
	Problems []Problem
}

// Validate checks that composePath is absolute, the compose file is parseable,
// and the named service satisfies all rolling-deploy requirements (see
// CheckService). It returns every problem at once, joined, so one failed deploy
// shows all that is wrong.
func Validate(composePath, service, imageTag string, logFn func(string)) error {
	problems := CheckService(composePath, service)
	if len(problems) == 0 {
		return nil
	}
	if logFn != nil {
		for _, p := range problems {
			logFn(fmt.Sprintf("[validate] %s: %s (%s)", p.Kind, p.Message, p.Hint))
		}
	}
	return fail(db.FailureComposeInvalid, ProblemsError(problems))
}

// ProblemsError joins problems into one error; nil for none.
func ProblemsError(problems []Problem) error {
	switch len(problems) {
	case 0:
		return nil
	case 1:
		return errors.New(problems[0].Message)
	}
	msgs := make([]string, len(problems))
	for i, p := range problems {
		msgs[i] = p.Message
	}
	return fmt.Errorf("%d problems: %s", len(problems), strings.Join(msgs, "; "))
}

// CheckService reports every rolling-deploy problem of one service:
//   - no port bindings (prevents a second instance from starting)
//   - no fixed container_name (blocks scale-up)
//   - healthcheck defined (required for zero-downtime polling)
//
// A problem that stops the file from being read (relative path, missing or
// invalid file, unknown service) is the only one reported, as nothing else can
// be checked.
func CheckService(composePath, service string) []Problem {
	project, problem := loadComposeProject(composePath)
	if problem != nil {
		return []Problem{*problem}
	}
	return checkLoadedService(composePath, project, service)
}

// CheckFile checks the services of one compose file: the named one, or without
// service every service RollHook would deploy (it carries a rollhook label or its
// image references IMAGE_TAG). A file with none is a problem of its own.
func CheckFile(composePath, service string) []ServiceCheck {
	project, problem := loadComposeProject(composePath)
	if problem != nil {
		return []ServiceCheck{{Service: service, Problems: []Problem{*problem}}}
	}
	if service != "" {
		return []ServiceCheck{{Service: service, Problems: checkLoadedService(composePath, project, service)}}
	}

	var checks []ServiceCheck
	for _, name := range project.ServiceNames() {
		svc, _ := project.GetService(name)
		if !strings.Contains(rawImage(composePath, name), "IMAGE_TAG") && svc.Labels[LabelAllowedRepos] == "" {
			continue
		}
		checks = append(checks, ServiceCheck{Service: name, Problems: checkLoadedService(composePath, project, name)})
	}
	if len(checks) == 0 {
		return []ServiceCheck{{Problems: []Problem{{
			Kind:    ProblemNoDeployableService,
			Message: fmt.Sprintf("no service in %s carries a rollhook label or references IMAGE_TAG, so RollHook has nothing to deploy", composePath),
			Hint:    "add the label rollhook.allowed_repos=<org>/<repo> to the service, or pass --service to check one service",
		}}}}
	}
	return checks
}

// composeLog serialises the loads that hold compose-go quiet. compose-go writes its warnings, one per unset variable among
// them, to the process-wide logrus logger, and it substitutes the .env files it reads with no option that turns that
// off. RollHook uses no other logrus output, so one load at a time holds the logger at error level.
var composeLog sync.Mutex

func loadComposeProject(composePath string) (*types.Project, *Problem) {
	if !filepath.IsAbs(composePath) {
		return nil, &Problem{Kind: ProblemComposePath, Message: fmt.Sprintf("compose_path must be absolute, got: %s", composePath), Hint: "give the compose file by its absolute path"}
	}
	if _, err := os.Stat(composePath); err != nil {
		return nil, &Problem{Kind: ProblemComposeNotFound, Message: fmt.Sprintf("compose file not found: %s", composePath), Hint: "check the path, and that the compose file still exists where the stack was started from"}
	}

	composeLog.Lock()
	defer composeLog.Unlock()
	level := logrus.GetLevel()
	logrus.SetLevel(logrus.ErrorLevel)
	defer logrus.SetLevel(level)

	opts, err := cli.NewProjectOptions(
		[]string{composePath},
		cli.WithWorkingDirectory(filepath.Dir(composePath)),
		cli.WithEnv(composeEnv(os.Environ())),
		// Load the app's .env like the rollout does, so `${VAR:?msg}` required
		// variables resolve instead of failing validation.
		cli.WithEnvFiles(),
		cli.WithDotEnv,
		cli.WithLoadOptions(func(o *loader.Options) {
			o.SkipValidation = true // skip strict JSON schema checks
		}),
	)
	if err != nil {
		return nil, &Problem{Kind: ProblemComposeInvalid, Message: fmt.Sprintf("validate: compose options: %v", err), Hint: "fix the compose file's environment or .env settings"}
	}
	project, err := opts.LoadProject(context.Background())
	if err != nil {
		return nil, &Problem{Kind: ProblemComposeInvalid, Message: fmt.Sprintf("compose file invalid: %v", err), Hint: "run `docker compose config` next to the file to see the full error"}
	}
	return project, nil
}

func checkLoadedService(composePath string, project *types.Project, service string) []Problem {
	svc, err := project.GetService(service)
	if err != nil {
		return []Problem{{
			Kind:    ProblemServiceNotFound,
			Message: fmt.Sprintf("service %q not found in %s", service, composePath),
			Hint:    "the services in the file are: " + strings.Join(project.ServiceNames(), ", "),
		}}
	}

	var problems []Problem
	if len(svc.Ports) > 0 {
		problems = append(problems, Problem{
			Kind:    ProblemPorts,
			Message: "service must not expose ports — port bindings prevent a second instance from starting",
			Hint:    "remove `ports:` and publish the service through a reverse proxy on the shared network, or use `expose:`",
		})
	}
	if svc.ContainerName != "" {
		problems = append(problems, Problem{
			Kind:    ProblemContainerName,
			Message: "service must not set container_name — a fixed name blocks rollout scale-up",
			Hint:    "remove `container_name:`; Compose names the replicas itself",
		})
	}
	if svc.HealthCheck == nil || svc.HealthCheck.Disable {
		problems = append(problems, Problem{
			Kind:    ProblemHealthcheck,
			Message: "service must define healthcheck — required for zero-downtime rolling deploys",
			Hint:    "add a `healthcheck:` with a test, interval, timeout and retries that answers once the app serves",
		})
	}

	return problems
}

// rawImage is the image field of service as written in the file, before variable substitution; "" when unreadable.
func rawImage(composePath, service string) string {
	rawBytes, err := os.ReadFile(composePath)
	if err != nil {
		return ""
	}
	var raw rawComposeFile
	if err := yaml.Unmarshal(rawBytes, &raw); err != nil {
		return ""
	}
	return raw.Services[service].Image
}
