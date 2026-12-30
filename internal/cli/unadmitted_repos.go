package cli

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// unadmittedShown is how many repositories update names one line each before
// the rest become one "and N more" line.
const unadmittedShown = 3

// retiredJobShapeAllowRepos is every entry of a retired job_shapes.<p>.allow_repos
// in the local config's bytes, read off the YAML because the struct no longer
// carries the key; job-model P5 deletes it, so it is the last local trace of a
// repository the owner meant to admit.
func retiredJobShapeAllowRepos(src []byte) []string {
	var doc struct {
		JobShapes map[string]struct {
			AllowRepos []string `yaml:"allow_repos"`
		} `yaml:"job_shapes"`
	}
	if yaml.Unmarshal(src, &doc) != nil {
		return nil
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(doc.JobShapes)) {
		out = append(out, doc.JobShapes[name].AllowRepos...)
	}
	return out
}

// policyRefusedRepos is each of the config's repositories (its repos: and a
// retired job shape's allow_repos) the published allow-list does not admit, once.
// A pattern entry counts as admitted when the list admits it as a subject. A
// repository whose project lookup failed is not refused: unlooked says why.
func policyRefusedRepos(ctx context.Context, projects *bbProjects, lc *localcfg.Config, retired []string, p *projectpolicy.Policy) (out []string, unlooked error) {
	repos := append(doctorCanonicalRepos(lc), retired...)
	projects.Want(p.AllowRepos, repos...)
	for _, c := range repos {
		if slices.Contains(p.AllowRepos, c) || slices.Contains(out, c) {
			continue
		}
		var ok bool
		var err error
		if isCanonical(c) {
			ok, err = projectpolicy.AdmitRepoIn(ctx, projects, p.AllowRepos, p.BitbucketProjectPins, c)
		} else {
			ok = projectpolicy.AdmitRepo(p.AllowRepos, c)
		}
		if err != nil {
			unlooked = err
		} else if !ok {
			out = append(out, c)
		}
	}
	return out, unlooked
}

// enrolCommand is the one command that admits a repository; a pattern is
// admitted only by --allow-list-only (`project repos add`'s own help).
func enrolCommand(canonical, project string) string {
	cmd := fmt.Sprintf("fugaro project repos add %s --project %s", pluginwire.Printable(canonical), pluginwire.Printable(project))
	if strings.Contains(canonical, "*") {
		cmd += " --allow-list-only"
	}
	return cmd
}

// unadmittedLines is what update prints for refused: one line per repository,
// the first few, then one line for the rest, which doctor names in full.
func unadmittedLines(refused []string, project string) []string {
	var out []string
	for i, c := range refused {
		if i == unadmittedShown {
			out = append(out, fmt.Sprintf("%d more the policy refuses: fugaro doctor names them", len(refused)-i))
			break
		}
		out = append(out, "the policy refuses its runs: "+enrolCommand(c, project))
	}
	return out
}

// nameUnadmittedRepos names, before job-model P5 deletes a retired job shape's
// allow_repos, each repository this machine's config means to run that the
// published node does not admit. It never writes the allow-list: admission is
// the owner's, so update says the command and admits nothing.
//
// The node is the converge's memo, which the run's readiness reads anyway. A
// read that fails or finds no node says nothing here: the policy stage names
// a failed read, and a first publish seeds allow_repos from repos:.
func (e *initEngine) nameUnadmittedRepos(ctx context.Context) {
	r := e.r
	if r.o.doorName() != updateDoor.name || e.lc == nil {
		return
	}
	p, found, err := r.policyMemo().read(ctx, e.lc)
	if err != nil || !found || p == nil {
		return
	}
	var retired []string
	if e.path != "" {
		if src, err := localcfg.ReadConfigFile(e.path); err == nil {
			retired = retiredJobShapeAllowRepos(src)
		}
	}
	refused, unlooked := policyRefusedRepos(ctx, r.bbProjects(e.lc), e.lc, retired, p)
	for _, line := range unadmittedLines(refused, e.lc.Name) {
		r.warn(line)
	}
	if unlooked != nil {
		r.warn(unlooked.Error())
	}
}
