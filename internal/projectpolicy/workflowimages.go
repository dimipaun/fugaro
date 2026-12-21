package projectpolicy

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/task"
)

// WorkflowImages is the workflow_images block of a policy: the catalog entry
// each of the project's workflows runs, keyed by
// "<provider>/<owner>/<name>/<workflow>" — the repository's canonical name
// (Canonical, the spelling repo_images is keyed by) and the workflow's name.
//
// It is IM7's own member, and it is keyed per workflow rather than per
// repository (F29): repo_images answers "which image does this repository
// run", which is one entry for every workflow of it, and the migration gives
// two workflows of one repository two entries when their Dockerfiles differ.
// The image of a run is the image its own workflow's jobs run, so the map that
// answers it carries the workflow.
//
// It is written by `fugaro update` and read by the profile-job launcher alone
// (J3): a release N launch keeps the image it resolves today, from repo_images,
// and never meets this member, so recording a mapping here changes no run
// while the per-repository jobs are still what a launch targets.
//
// Like RepoImages it is a map in Go and an object on the node whose keys are
// not canonical: RTDB refuses a key containing "/" and every key here carries
// it, so the block is stored under escKey(key) and unescKey reads it back. A
// key with no escape in it is read as it is, so a node written by hand stays
// readable.
type WorkflowImages map[string]string

// MarshalJSON writes the block as the node holds it: one member per workflow,
// under escKey(<canonical>/<workflow>). It is a value receiver, so a nil
// WorkflowImages marshals to an empty object and omitempty then drops the
// member, which keeps a project that maps no workflow byte for byte what its
// node was before the key existed.
func (m WorkflowImages) MarshalJSON() ([]byte, error) {
	out := make(map[string]string, len(m))
	for key, entry := range m {
		out[escKey(key)] = entry
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads the block off a node, one member per workflow, unescaped
// back to the spelling ValidateWorkflowImages checks. The rules are
// RepoImages': no member name twice, on the keys as the document spells them,
// and no two keys unescaping to one workflow, because the image a workflow's
// jobs run would otherwise depend on the order the block's keys are in.
func (m *WorkflowImages) UnmarshalJSON(raw []byte) error {
	names, err := objectMemberNames(raw)
	if err != nil {
		return err
	}
	if err := checkNoDuplicateNames("workflow_images", names); err != nil {
		return err
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	out := make(WorkflowImages, len(entries))
	spelled := make(map[string]string, len(entries)) // key -> the name it was written under
	for _, name := range sortedStringKeys(entries) {
		key, err := unescKey(name)
		if err != nil {
			return fmt.Errorf("%q: %w", name, err)
		}
		if first, dup := spelled[key]; dup {
			return fmt.Errorf("%q and %q are both the workflow %q, and a workflow may be mapped once: the image its jobs run would otherwise depend on the order the block's keys are in", first, name, key)
		}
		spelled[key] = name
		var entry string
		if err := json.Unmarshal(entries[name], &entry); err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		out[key] = entry
	}
	*m = out
	return nil
}

// ValidWorkflowImages checks the workflow-to-image map, entry by entry: each
// key "<provider>/<owner>/<name>/<workflow>" with a canonical repository in
// front of a workflow's own name, and each value the name of a catalog entry.
//
// The provider is held to its shape and not to config.Providers, which is
// ValidRepoImages' rule and R10's: a key at a provider this release does not
// serve is kept and skipped, never refused, because the node is re-read while
// runs are in flight.
func ValidWorkflowImages(m map[string]string) error {
	const shape = "a workflow_images key is <provider>/<owner>/<name>/<workflow>, as github/acme/app/web: it is the spelling a workflow's entry is looked up by, so a key in another form is one no lookup reaches"
	for _, key := range sortedStringKeys(m) {
		at := fmt.Sprintf("projectpolicy: workflow_images[%s]", key)
		repo, workflow, ok := CutWorkflowImageKey(key)
		if !ok {
			return fmt.Errorf("%s: %s", at, shape)
		}
		provider, path, ok := strings.Cut(repo, "/")
		if !ok || !task.ValidProvider(provider) || !canonicalRepoPath(path) {
			return fmt.Errorf("%s: %s", at, shape)
		}
		if !config.WorkflowNameRE.MatchString(workflow) {
			return fmt.Errorf("%s: %q is not a workflow name: it must match %s", at, workflow, config.WorkflowNameRE)
		}
		if !config.ValidCatalogName(m[key]) {
			return fmt.Errorf("%s: %s", at, config.CatalogNameMessage)
		}
	}
	return nil
}

// WorkflowImageKey is the key one workflow's mapping is written and read
// under: the repository's canonical name and the workflow's name, which is the
// spelling ValidWorkflowImages holds every key to. It is written once here so
// that the writer (`fugaro update`'s migration) and the reader (the launcher)
// cannot disagree about which workflow a mapping belongs to.
func WorkflowImageKey(provider, repo, workflow string) (string, error) {
	canonical, err := Canonical(provider, repo)
	if err != nil {
		return "", err
	}
	return canonical + "/" + workflow, nil
}

// CutWorkflowImageKey splits a workflow_images key into its repository and
// its workflow at the LAST slash: a canonical repository carries two slashes
// of its own and a workflow name carries none (config.WorkflowNameRE). It is
// exported so that the local config's reader splits a key the way this
// package's decoder does, and answers false for a key that names no workflow.
func CutWorkflowImageKey(key string) (repo, workflow string, ok bool) {
	i := strings.LastIndexByte(key, '/')
	if i <= 0 || i == len(key)-1 {
		return "", "", false
	}
	return key[:i], key[i+1:], true
}

// ProfileJobEntries is every catalog entry a profile job of this project exists
// for: the catalog's default entry — the one every workflow that names none
// runs, and the entry every job name carries (F13) — every entry the
// repository-to-image map names (repo_images), and every entry the workflow
// mapping names (IM7).
//
// The default is the entry the catalog MARKS as its default, and
// config.DefaultCatalogEntry only when the catalog marks none or the project
// has no catalog (D4195): a project whose catalog is the team image and marks
// it default runs that image on the fallback job, and the `base` name is not a
// second job beside it. A project with no catalog at all keeps exactly the
// `base` job it has today.
//
// It is the entry half of the project's profile jobs, one job per (profile the
// policy defines) × (entry here): the installer deploys that set (J2b) and the
// runner places a run by matching the name it computes from it (J1), so the two
// read the entries from one function and cannot come apart — a name one of them
// computes and the other does not is a run that halts in the job it is in, or a
// job nobody places.
//
// Sorted and deduplicated. The default entry is always in the set, whatever the
// maps say: an installation that has migrated no workflow still has the job the
// default entry's image is deployed on.
//
// p may be nil — a project that has published no policy defines no profile, so
// no job is built from this set at all — and the answer is then the default
// entry alone.
func (p *Policy) ProfileJobEntries() []string {
	if p == nil {
		return []string{config.DefaultCatalogEntry}
	}
	out := []string{p.DefaultEntry()}
	for _, entry := range p.RepoImages {
		if !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	for _, entry := range p.WorkflowImages {
		if !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	slices.Sort(out)
	return out
}

// DefaultEntry is the entry the catalog marks as its default, and
// config.DefaultCatalogEntry when it marks none or there is no catalog. It is
// the entry every workflow that names none runs, so it is the entry the
// fallback profile job carries: catalog.Default's rule, spelled here because
// this package cannot import internal/catalog (that package reads this one).
// The deployer (ProfileJobEntries) and the credentials service's admission
// both read it, so the job a launch is admitted onto is a job that is deployed.
func (p *Policy) DefaultEntry() string {
	if p != nil && p.ImageCatalog != nil {
		for _, e := range p.ImageCatalog.Entries {
			if e.Default {
				return e.Name
			}
		}
	}
	return config.DefaultCatalogEntry
}

// JobEntryFor is the one catalog entry a repository's workflow runs on: the
// workflow's own mapping when it has a non-empty one, else the repository's
// (repo_images, or the legacy image_map), else the default entry. The service's
// admission and the launcher both read it, so they cannot disagree about which
// job a launch is backed by. It answers "" for no policy or a repository or
// workflow no key can name, which admits nothing.
func (p *Policy) JobEntryFor(provider, repo, workflow string) string {
	canonical, err := Canonical(provider, repo)
	if p == nil || err != nil || strings.Contains(workflow, "/") {
		return ""
	}
	if workflow != "" {
		if entry := p.WorkflowImages[canonical+"/"+workflow]; entry != "" {
			return entry
		}
	}
	images, canonicalKeys := p.EffectiveRepoImages()
	key := canonical
	if !canonicalKeys {
		_, key, _ = strings.Cut(canonical, "/") // image_map keys carry no provider
	}
	if entry := images[key]; entry != "" {
		return entry
	}
	return p.DefaultEntry()
}
