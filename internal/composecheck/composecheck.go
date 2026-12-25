package composecheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/types"
	"github.com/sirupsen/logrus"
	"go.yaml.in/yaml/v4"
)

// rawComposeService holds only the image field, parsed without variable substitution.
type rawComposeService struct {
	Image string `yaml:"image"`
}

type rawComposeFile struct {
	Services map[string]rawComposeService `yaml:"services"`
}

// Stack is what docker compose is told about one stack: the files it was started with, in the order they merge.
type Stack struct {
	Project     string   // the project name; empty lets Compose derive it from the files
	ConfigFiles []string // the first one's directory is the project directory
	EnvFiles    []string // empty: the .env in the project directory, if there is one
}

// FileStack is the stack of one compose file with nothing else set.
func FileStack(composePath string) Stack {
	return Stack{ConfigFiles: []string{composePath}}
}

// Dir is the project directory.
func (s Stack) Dir() string {
	if len(s.ConfigFiles) == 0 {
		return ""
	}
	return filepath.Dir(s.ConfigFiles[0])
}

// Files names the compose files for a message.
func (s Stack) Files() string { return strings.Join(s.ConfigFiles, ", ") }

// ComposeServiceUsesImageTag reports whether the raw image field of service in
// one of the compose files references IMAGE_TAG, the old way to mark a service
// RollHook deploys (the rollhook.allowed_repos label is the other). A file that cannot
// be read or parsed answers false.
func ComposeServiceUsesImageTag(configFiles []string, service string) bool {
	return slices.ContainsFunc(configFiles, func(path string) bool {
		return strings.Contains(RawImage(path, service), "IMAGE_TAG")
	})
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

// UnsetImageTag stands for IMAGE_TAG where no image is deployed: it lets a file that requires the variable load, and
// it names no repository, so a service that takes its whole image from IMAGE_TAG cannot be mistaken for a real one.
const UnsetImageTag = ":unset"

// CheckService reports every rolling-deploy problem of one service of a stack, its files merged and IMAGE_TAG set to
// imageTag as in the rollout:
//   - no port bindings (prevents a second instance from starting)
//   - no fixed container_name (blocks scale-up)
//   - healthcheck defined (required for zero-downtime polling)
//
// A problem that stops the file from being read (relative path, missing or
// invalid file, unknown service) is the only one reported, as nothing else can
// be checked.
func CheckService(stack Stack, service, imageTag string) []Problem {
	project, problem := LoadProject(stack, imageTag)
	if problem != nil {
		return []Problem{*problem}
	}
	return checkLoadedService(stack.Files(), project, service)
}

// CheckFile checks the services of one compose file: the named one, or without
// service every service RollHook would deploy (it carries a rollhook label or its
// image references IMAGE_TAG). A file with none is a problem of its own.
func CheckFile(composePath, service string) []ServiceCheck {
	project, problem := LoadProject(FileStack(composePath), UnsetImageTag)
	if problem != nil {
		return []ServiceCheck{{Service: service, Problems: []Problem{*problem}}}
	}
	if service != "" {
		return []ServiceCheck{{Service: service, Problems: checkLoadedService(composePath, project, service)}}
	}

	var checks []ServiceCheck
	for _, name := range project.ServiceNames() {
		svc, _ := project.GetService(name)
		if !strings.Contains(RawImage(composePath, name), "IMAGE_TAG") && svc.Labels[LabelAllowedRepos] == "" {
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

// LoadProject loads the compose files of stack as a rollout reads them, with the stack's env files or the app's .env.
// imageTag is the IMAGE_TAG of the load; "" leaves it to the .env. A problem that stops the load is returned instead.
func LoadProject(stack Stack, imageTag string) (*types.Project, *Problem) {
	if problem := missingFile(stack); problem != nil {
		return nil, problem
	}
	env := Env(os.Environ())
	if imageTag != "" {
		env = append(env, "IMAGE_TAG="+imageTag)
	}
	name := func(*cli.ProjectOptions) error { return nil }
	if stack.Project != "" {
		name = cli.WithName(stack.Project)
	}

	composeLog.Lock()
	defer composeLog.Unlock()
	level := logrus.GetLevel()
	logrus.SetLevel(logrus.ErrorLevel)
	defer logrus.SetLevel(level)

	opts, err := cli.NewProjectOptions(
		stack.ConfigFiles,
		name,
		cli.WithWorkingDirectory(stack.Dir()),
		cli.WithEnv(env),
		// Load the app's .env like the rollout does, so `${VAR:?msg}` required
		// variables resolve instead of failing validation.
		cli.WithEnvFiles(stack.EnvFiles...),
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

// missingFile is the problem of the first file of stack that cannot be read by its path.
func missingFile(stack Stack) *Problem {
	if len(stack.ConfigFiles) == 0 {
		return &Problem{Kind: ProblemComposePath, Message: "no compose file given", Hint: "give the compose file by its absolute path"}
	}
	const hint = "check that it still exists where the stack was started from, and mount its directory into RollHook at the same path"
	for _, path := range stack.ConfigFiles {
		if !filepath.IsAbs(path) {
			return &Problem{Kind: ProblemComposePath, Message: fmt.Sprintf("compose_path must be absolute, got: %s", path), Hint: "give the compose file by its absolute path"}
		}
		if _, err := os.Stat(path); err != nil {
			return &Problem{Kind: ProblemComposeNotFound, Message: fmt.Sprintf("compose file not found: %s", path), Hint: hint}
		}
	}
	for _, path := range stack.EnvFiles {
		if _, err := os.Stat(path); err != nil {
			return &Problem{Kind: ProblemComposeNotFound, Message: fmt.Sprintf("env file not found: %s", path), Hint: hint}
		}
	}
	return nil
}

func checkLoadedService(files string, project *types.Project, service string) []Problem {
	svc, err := project.GetService(service)
	if err != nil {
		return []Problem{{
			Kind:    ProblemServiceNotFound,
			Message: fmt.Sprintf("service %q not found in %s", service, files),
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

// imageTagDefault matches the raw image of a service written the old way: ${IMAGE_TAG:-<image>} (or
// ${IMAGE_TAG-<image>}), which names the image to start before any deploy.
var imageTagDefault = regexp.MustCompile(`\$\{IMAGE_TAG:?-`)

// HasImageTagDefault reports whether raw, the image field as written, is ${IMAGE_TAG:-<image>} or ${IMAGE_TAG-<image>}.
func HasImageTagDefault(raw string) bool { return imageTagDefault.MatchString(raw) }

// RawImage is the image field of service as written in the file, before variable substitution; "" when unreadable.
func RawImage(composePath, service string) string {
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
