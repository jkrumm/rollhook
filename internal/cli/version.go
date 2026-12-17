package cli

import (
	"context"
	"fmt"
)

func runVersion(_ context.Context, env *Env, args []string) error {
	p, err := env.parse("version", "version [--format json|plain]", "rollhook version", args, nil)
	if err != nil {
		return err
	}
	if len(p.args) > 0 {
		return fail(ExitUsage, "rollhook version --help", "version takes no arguments, got %q", p.args[0])
	}
	if p.format == formatJSON {
		return printJSON(env.Stdout, map[string]string{"version": env.Version})
	}
	fmt.Fprintf(env.Stdout, "rollhook %s\n", env.Version)
	return nil
}
