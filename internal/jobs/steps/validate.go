package steps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/template"
	"github.com/compose-spec/compose-go/v2/types"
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
// the compose file at composePath references IMAGE_TAG, the mark of a service
// RollHook deploys. A file that cannot be read or parsed answers false.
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
	ProblemImageTag            = "image_tag"
	ProblemImageUnset          = "image_unset"
	ProblemNoDeployableService = "no_deployable_service"
)

// Problem is one reason a service cannot be rolled out, with the change that fixes it.
type Problem struct {
	Kind    string `json:"kind" doc:"What is wrong, one of a fixed set such as ports, healthcheck or image_tag"`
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
//   - image field references ${IMAGE_TAG} (ensures deploy uses the new image)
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
// service every service RollHook would deploy (its image references IMAGE_TAG or
// it carries a rollhook label). A file with none is a problem of its own.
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
			Message: fmt.Sprintf("no service in %s references IMAGE_TAG or carries a rollhook label, so RollHook has nothing to deploy", composePath),
			Hint:    "set the service's image to ${IMAGE_TAG:-<repository>:<tag>}, or pass --service to check one service",
		}}}}
	}
	return checks
}

func loadComposeProject(composePath string) (*types.Project, *Problem) {
	if !filepath.IsAbs(composePath) {
		return nil, &Problem{Kind: ProblemComposePath, Message: fmt.Sprintf("compose_path must be absolute, got: %s", composePath), Hint: "give the compose file by its absolute path"}
	}
	if _, err := os.Stat(composePath); err != nil {
		return nil, &Problem{Kind: ProblemComposeNotFound, Message: fmt.Sprintf("compose file not found: %s", composePath), Hint: "check the path, and that the compose file still exists where the stack was started from"}
	}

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
			// compose-go sets Interpolate when it loads the project; it is nil while the config files are read.
			if o.Interpolate != nil {
				o.Interpolate.Substitute = quietSubstitute
			}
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

// quietSubstitute is compose-go's substitution without its warning for each unset variable. The warning reached the
// server log on every read of a file; an unset variable that leaves an image incomplete is reported once instead, by
// unsetImageProblem.
func quietSubstitute(s string, m template.Mapping) (string, error) {
	return template.SubstituteWithOptions(s, m, template.WithoutLogging)
}

// bareVariable matches a variable an image field names with no default, or with an empty one: $NAME, ${NAME},
// ${NAME:-} or ${NAME-}.
var bareVariable = regexp.MustCompile(`\$(?:\{([A-Za-z_][A-Za-z0-9_]*)(?::?-)?\}|([A-Za-z_][A-Za-z0-9_]*))`)

// unsetImageProblem reports an image field that an unset variable leaves without a repository: compose substitutes a
// blank string, so "${REGISTRY}/app:v1" with REGISTRY unset resolves to "/app:v1". A variable inside an IMAGE_TAG
// default is not judged: RollHook sets IMAGE_TAG at every deploy, so the default names the image only before the first
// one. IMAGE_TAG itself is never reported.
func unsetImageProblem(composePath, service string, project *types.Project, image string) *Problem {
	if hasRepository(image) {
		return nil
	}
	raw := rawImage(composePath, service)
	var unset []string
	for _, loc := range bareVariable.FindAllStringSubmatchIndex(raw, -1) {
		if inImageTagFallback(raw, loc[0]) {
			continue
		}
		name := ""
		for group := 1; group <= 2; group++ {
			if loc[2*group] >= 0 {
				name = raw[loc[2*group]:loc[2*group+1]]
			}
		}
		if project.Environment[name] != "" || name == "IMAGE_TAG" || slices.Contains(unset, name) {
			continue
		}
		unset = append(unset, name)
	}
	if len(unset) == 0 {
		return nil
	}
	return &Problem{
		Kind:    ProblemImageUnset,
		Message: fmt.Sprintf("image %q has no repository: %s not set or empty", image, strings.Join(unset, ", ")),
		Hint:    "set the variable in the app's .env, or give it a default: ${" + unset[0] + ":-<repository>:<tag>}",
	}
}

// inImageTagFallback reports whether position pos of raw lies inside an IMAGE_TAG default, braces included.
func inImageTagFallback(raw string, pos int) bool {
	for _, start := range imageTagDefault.FindAllStringIndex(raw, -1) {
		depth := 0
		for i := start[0] + 1; i < len(raw); i++ {
			switch raw[i] {
			case '{':
				depth++
			case '}':
				depth--
			}
			if depth == 0 {
				if pos >= start[0] && pos <= i {
					return true
				}
				break
			}
		}
	}
	return false
}

// hasRepository reports whether a resolved image names a repository, as opposed to an empty string or one that
// starts with the separator of a missing repository.
func hasRepository(image string) bool {
	return image != "" && !strings.HasPrefix(image, "/") && !strings.HasPrefix(image, ":") && !strings.HasPrefix(image, "@")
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

	// Check raw YAML (before variable substitution) that the image field references IMAGE_TAG.
	// compose-go resolves ${IMAGE_TAG:-default} at load time, so svc.Image cannot be used here.
	if svc.Image != "" {
		if image := rawImage(composePath, service); image != "" && !strings.Contains(image, "IMAGE_TAG") {
			problems = append(problems, Problem{
				Kind:    ProblemImageTag,
				Message: fmt.Sprintf("service image must reference IMAGE_TAG (got: %s)", image),
				Hint:    fmt.Sprintf("set `image: ${IMAGE_TAG:-%s}` so a deploy can replace the image", image),
			})
		}
	}
	if problem := unsetImageProblem(composePath, service, project, svc.Image); problem != nil {
		problems = append(problems, *problem)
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
