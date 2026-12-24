package config

import "slices"

// PreflightCommand is one command that must exit 0 before the first agent
// stage, and whose list it is: SourceProject or SourceRepo.
type PreflightCommand struct{ Source, Run string }

// Preflight is the project's list followed by w's, each exact command once, so
// a repository adds to the project's and never removes from it.
func (c *Config) Preflight(w Workflow) []PreflightCommand {
	var out []PreflightCommand
	add := func(source string, items []string) {
		for _, run := range items {
			if !slices.ContainsFunc(out, func(p PreflightCommand) bool { return p.Run == run }) {
				out = append(out, PreflightCommand{source, run})
			}
		}
	}
	if c.Layer != nil {
		add(SourceProject, c.Layer.Preflight)
	}
	add(SourceRepo, w.Commands.Preflight)
	return out
}
