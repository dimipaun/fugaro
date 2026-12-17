package projectpolicy

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
)

// DefaultProfileName is the profile a workflow that names none runs on
// (design project-centric §4.1): config.DefaultJobProfile, named here as a
// reader of a policy reads it.
const DefaultProfileName = config.DefaultJobProfile

// DefaultProfileNameFor is the name the default profile of a provider has:
// DefaultProfileName for the project's first provider and
// DefaultProfileName-<provider> for another (D2310, R8).
//
// The reader's half of the rule is runner.ProjectJobDefaultProfile, which
// resolves a workflow's silence against the profile a policy actually defines
// for the repository's provider; this is the writer's, asked by the one that
// decides whether a config's profiles block may publish
// (cli.buildProjectPolicy) and by `fugaro update` when it writes the defaults
// a project has none of, so that what the writer writes is what the reader
// resolves and what the publish demands.
func DefaultProfileNameFor(provider string, first bool) string {
	if first {
		return DefaultProfileName
	}
	return DefaultProfileName + "-" + provider
}

// IsDefaultProfileName reports whether name is a default profile name of
// provider: DefaultProfileName, or DefaultProfileName-<provider> for the
// provider it serves. A profile of another name is the operator's.
func IsDefaultProfileName(name, provider string) bool {
	return name == DefaultProfileName || (provider != "" && name == DefaultProfileName+"-"+provider)
}

// ProfileToAdd is the default profile a project that serves nothing to a
// repository's provider has yet to define: DefaultProfileName when the
// project defines no default profile at all, and otherwise the provider's own
// default name. It is the profile the one line UO2 prints for such a
// repository names (D3458), computed here because the writer's naming rule is
// this file's (DefaultProfileNameFor).
func ProfileToAdd(profiles map[string]Profile, provider string) string {
	if _, ok := profiles[DefaultProfileName]; !ok {
		return DefaultProfileName
	}
	return DefaultProfileNameFor(provider, false)
}

// Profile is one project job's shape (design §4.1): the unit shared by every
// repository admitted to it. Cloud Run cannot vary the image, the service
// account, cpu, memory or the task timeout per execution, so a profile names
// them once and one job and one job service account is deployed per (profile,
// provider, account) — `fugaro update`, from the local config's own profiles.
//
// It embeds config.JobProfile rather than respelling its fields, the way
// Provider embeds config.ModelProvider: the operator's config file declares
// the same document (localcfg.Config.Profiles), and a second declaration
// would drift — a key the file sets and the node does not, or the other way.
// The embedded carrier's json tags are what the node decodes.
type Profile struct{ config.JobProfile }

// ValidProfileName checks a profile name: 1 to 40 of a-z, 0-9 and '-',
// starting and ending with a letter or digit (config.ProjectNameRE). It is
// the same rule the operator's config file holds its own profile names to, so
// a name this refuses can never be defined in a policy and a selection naming
// it would be refused at run start instead of where it was written.
func ValidProfileName(name string) error {
	if name == "" {
		return fmt.Errorf("a profile name must not be empty")
	}
	if !config.ProjectNameRE.MatchString(name) {
		return fmt.Errorf("profile name %q must be 1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit", name)
	}
	return nil
}

// ProfileFor is the policy's profile of that name, with "" meaning the
// default. It fails closed: a policy that does not define the profile a
// workflow selected halts the run rather than running it on anything else
// (§5(3), the Task 1.3 path). The error lists the profiles the policy does
// define, so an operator reads one line.
//
// Three callers apply it. The runner calls it at run start (internal/runner's
// checkJobProfile), which is the plan's fail-closed half: a workflow naming a
// profile the published policy does not define halts the run. The job layout
// calls it where the job a run is launched as is built, which is where the
// profile's cpu, memory, timeout and secrets are applied (internal/infra's
// ProjectJobs, the function `fugaro update` deploys one job per (profile,
// provider, account) from). And the launcher calls it to compute that job's
// own name (internal/cli's launchProjectJobFor) — the name the runner matches
// CLOUD_RUN_JOB against, so the two sides resolve the same profile.
func (p *Policy) ProfileFor(name string) (Profile, error) {
	if name == "" {
		name = DefaultProfileName
	}
	if pr, ok := p.Profiles[name]; ok {
		return pr, nil
	}
	defined := p.ProfileNames()
	if len(defined) == 0 {
		return Profile{}, fmt.Errorf("projectpolicy: the policy defines no job profile, so %q cannot run: the default is %s", name, DefaultProfileName)
	}
	return Profile{}, fmt.Errorf("projectpolicy: the policy does not define the job profile %q; it defines %s (the default is %s)",
		name, strings.Join(defined, ", "), DefaultProfileName)
}

// ProfileAllowRepos is the list that admits repositories on a profile: the
// project's allow_repos, whatever profiles.<p>.allow_repos holds (D4190). It is
// no verdict on its own; Admits adds the provider gate.
func (p *Policy) ProfileAllowRepos(profile string) ([]string, error) {
	if _, err := p.ProfileFor(profile); err != nil {
		return nil, err
	}
	return p.AllowRepos, nil
}

// Admits reports whether a canonical repository (Canonical) may run on that
// profile: the repository is of the profile's provider (one job serves one
// provider, so a "*/acme/*" pattern never lets a github job clone a bitbucket
// repository) and the project's allow_repos admits it. The profile's own
// allow_repos is not read (D4190); the writer still writes it for the release
// behind.
//
// An undefined profile is an error, not a refusal: the caller reports it as the
// fail-closed halt it is (ProfileFor). The callers are the run's admission check
// (via AdmissionRefusal), the launcher's twin and the credentials service's
// pairShared.
func (p *Policy) Admits(profile, canonical string) (bool, error) {
	pr, err := p.ProfileFor(profile)
	if err != nil {
		return false, err
	}
	if providerOf(canonical) != pr.Provider {
		return false, nil
	}
	return AdmitRepo(p.AllowRepos, canonical), nil
}

// AdmissionRefusal is the sentence refusing a repository on a profile, and ""
// when the profile admits it. It is the profile half of the admission the
// runner makes on a project job (design §4.1, plan task 3.3 step 4) and the
// sentence the launcher's advisory twin prints (§4.3), worded once for both:
// the two must refuse the same repository for the same reason, and a second
// wording would be a second rule the moment either changed.
//
// err is ProfileFor's fail-closed error for a profile the policy does not
// define, never a refusal: the caller reports it as the halt it is. The
// refusal itself answers both ways a profile says no, because they need
// different fixes and a reader must be able to tell which happened: the
// repository is of another provider than the profile serves (nothing but a
// different profile can admit it), or it is not on the lists the profile
// admits through (which the owner edits).
//
// The verdict is Admits', and only Admits': this function reads which gate
// closed, never re-decides it.
func (p *Policy) AdmissionRefusal(profile, canonical string) (string, error) {
	ok, err := p.Admits(profile, canonical)
	if err != nil {
		return "", err
	}
	if ok {
		return "", nil
	}
	pr, err := p.ProfileFor(profile)
	if err != nil {
		return "", err
	}
	if got := providerOf(canonical); got != pr.Provider {
		return fmt.Sprintf("the job profile %q serves %s, and %s is a %s repository: one job serves one provider (the provider is part of the job's name and of the git credential the job holds), so this repository is not admitted to that profile however its allow_repos is spelled",
			profile, pr.Provider, canonical, got), nil
	}
	return NotAdmitted(p.AllowRepos, canonical), nil
}

// providerOf is the provider a canonical repository names: Canonical spells one
// "github/owner/name", so the first segment is the provider ("", never a
// provider a policy could name, when the string is not canonical at all).
func providerOf(canonical string) string {
	head, _, _ := strings.Cut(canonical, "/")
	return head
}

// validProfiles checks the profiles block of a node, entry by entry: the
// default profile must be defined, every name a profile name, every profile
// that names a provider name one config.Providers has, and its cpu/memory be
// a shape Cloud Run accepts.
func validProfiles(profiles map[string]Profile) error {
	if len(profiles) == 0 {
		// A block that carries nothing defines nothing — not even the profile
		// every workflow defaults to. Leaving the key out is how a policy says
		// it sets no profile at all.
		return fmt.Errorf("projectpolicy: profiles: a profiles block must define %s; leave the block out to set no profile", DefaultProfileName)
	}
	for _, name := range profileMapNames(profiles) {
		pr := profiles[name]
		at := fmt.Sprintf("projectpolicy: profiles.%s", name)
		if err := ValidProfileName(name); err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
		// A profile naming no provider is valid and serves no forge: Admits
		// compares it with the repository's forge and an empty one never
		// equals it. Writers still write it, for the release behind.
		if pr.Provider != "" && !slices.Contains(config.Providers, pr.Provider) {
			return fmt.Errorf("%s.provider: %q must be one of %s", at, pr.Provider, strings.Join(config.Providers, ", "))
		}
		if issues := gcp.CheckResources(config.Resources{CPU: pr.CPU, Memory: pr.Memory}); len(issues) > 0 {
			msgs := make([]string, len(issues))
			for i, issue := range issues {
				msgs[i] = issue.Field + ": " + issue.Message
			}
			return fmt.Errorf("%s: %s", at, strings.Join(msgs, "; "))
		}
	}
	if _, ok := profiles[DefaultProfileName]; !ok {
		return fmt.Errorf("projectpolicy: profiles: %s must be defined: it is the profile every workflow that names none runs on", DefaultProfileName)
	}
	return nil
}

// profileMapNames is a stable order for error messages (a map's range is
// random, so a node with two bad entries would otherwise name a different one
// on each read).
func profileMapNames(m map[string]Profile) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ProfileNames is the policy's profile names, sorted: what a reader lists when
// it reports the profiles a policy defines (the CLI's `project show`) and what
// ProfileFor's refusal names.
func (p *Policy) ProfileNames() []string { return profileMapNames(p.Profiles) }

// sortedProfileNames is a stable order for the strict decode of the profiles
// block (its entries are raw, so a bad entry is reported by name).
func sortedProfileNames(entries map[string]json.RawMessage) []string {
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// CheckProfiles is validProfiles for a caller outside this package, which
// needs the same rules and must not carry a second copy of them: infra's
// project-job layout validates the local config's profiles with it before it
// deploys a job, so a profile `fugaro project policy publish` would refuse can
// never be deployed as one nobody can select.
func CheckProfiles(profiles map[string]Profile) error {
	return validProfiles(profiles)
}
