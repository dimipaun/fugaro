package orchestrator

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

const (
	// maxPublications bounds publish, publications_from and an intent's
	// publication inputs.
	maxPublications = 32
	maxContextRef   = 200
)

var (
	publicationNameRE    = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	publicationVersionRE = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,127}$`)
)

// ContextEntry reads one context entry of a work item: `owner/name`,
// `owner/name@<ref>` or `owner/name@item:<id>`. repo comes back canonical; ref
// and item are empty where the entry names none.
func ContextEntry(entry string) (repo, ref, item string, err error) {
	bad := func() (string, string, string, error) {
		return "", "", "", fmt.Errorf("%w: the context entry %q is not owner/name, owner/name@<ref> or owner/name@item:<id>", ErrInvalid, safetext.OneLine(entry))
	}
	name, at, pinned := strings.Cut(entry, "@")
	if repo, err = task.CanonicalRepo(name); err != nil {
		return bad()
	}
	if !pinned {
		return repo, "", "", nil
	}
	if id, ok := strings.CutPrefix(at, "item:"); ok {
		if !idRE.MatchString(id) {
			return bad()
		}
		return repo, "", id, nil
	}
	// Whether the ref exists is the launch's question, as for --context.
	if at == "" || len(at) > maxContextRef || strings.HasPrefix(at, "-") || strings.ContainsAny(at, "*?[\\:@") ||
		strings.ContainsFunc(at, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return bad()
	}
	return repo, at, "", nil
}

// Upstreams are the items w names through `@item:` and publications_from.
func (w WorkItem) Upstreams() []string {
	var ids []string
	for _, e := range w.Context {
		if _, _, id, err := ContextEntry(e); err == nil && id != "" {
			ids = append(ids, id)
		}
	}
	for _, e := range w.PublicationsFrom {
		id, _, _ := strings.Cut(e, ":")
		ids = append(ids, id)
	}
	return ids
}

// Names reports whether w names the item id of its own state, in any field.
func (w WorkItem) Names(id string) bool {
	return slices.Contains(w.DependsOn, id) || slices.Contains(w.Upstreams(), id)
}

// canonicalContext spells each entry's repository as the item's own is
// spelled. An entry that does not read is left for the validator to refuse.
func canonicalContext(entries []string) []string {
	var out []string
	for _, e := range entries {
		if repo, _, _, err := ContextEntry(e); err == nil {
			_, at, pinned := strings.Cut(e, "@")
			if e = repo; pinned {
				e += "@" + at
			}
		}
		out = append(out, e)
	}
	return out
}

func validateContext(entries []string) error {
	if len(entries) > task.MaxContextRepos {
		return fmt.Errorf("%w: %d context repositories, at most %d", ErrTooLarge, len(entries), task.MaxContextRepos)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		repo, _, _, err := ContextEntry(e)
		if err != nil {
			return err
		}
		if seen[repo] {
			return fmt.Errorf("%w: context names %s twice", ErrInvalid, repo)
		}
		seen[repo] = true
	}
	return nil
}

func validatePublish(names []string) error {
	if len(names) > maxPublications {
		return fmt.Errorf("%w: %d publications, at most %d", ErrTooLarge, len(names), maxPublications)
	}
	for i, n := range names {
		if !publicationNameRE.MatchString(n) || slices.Contains(names[:i], n) {
			return fmt.Errorf("%w: %q is not a publication name, or is named twice", ErrInvalid, safetext.OneLine(n))
		}
	}
	return nil
}

func validatePublicationsFrom(entries []string) error {
	if len(entries) > maxPublications {
		return fmt.Errorf("%w: %d publications, at most %d", ErrTooLarge, len(entries), maxPublications)
	}
	for i, e := range entries {
		id, name, _ := strings.Cut(e, ":")
		if !idRE.MatchString(id) || !publicationNameRE.MatchString(name) || slices.Contains(entries[:i], e) {
			return fmt.Errorf("%w: publications_from %q is not <item>:<name>, or is named twice", ErrInvalid, safetext.OneLine(e))
		}
	}
	return nil
}

// validateItemRefs is the shape of an item's three hand-off fields, and that
// every item they name is another item of this state.
func validateItemRefs(s State, w WorkItem) error {
	if err := validateContext(w.Context); err != nil {
		return err
	}
	if err := validatePublish(w.Publish); err != nil {
		return err
	}
	if err := validatePublicationsFrom(w.PublicationsFrom); err != nil {
		return err
	}
	for _, id := range w.Upstreams() {
		if id == w.ID {
			return fmt.Errorf("%w: %q names itself", ErrInvalid, w.ID)
		}
		if _, ok := s.Item(id); !ok {
			return fmt.Errorf("%w: %q names %q, which is not a work item", ErrInvalid, w.ID, id)
		}
	}
	for _, e := range w.Context {
		repo, _, id, _ := ContextEntry(e)
		if id == "" {
			continue
		}
		up, _ := s.Item(id)
		if other, err := task.CanonicalRepo(up.Repo); err != nil || other != repo {
			return fmt.Errorf("%w: %q takes %s from %q, whose repository is %s", ErrInvalid, w.ID, repo, id, safetext.OneLine(up.Repo))
		}
	}
	return nil
}

// validatePins is what a launch stores on its intent: entries as a task takes
// them, and recorded versions.
func validatePins(context []string, inputs []PublicationInput) error {
	if len(context) > task.MaxContextRepos || len(inputs) > maxPublications {
		return fmt.Errorf("%w: too many pins", ErrTooLarge)
	}
	for _, e := range context {
		if p := task.ContextEntryProblem(e); p != "" {
			return fmt.Errorf("%w: the pinned context %q %s", ErrInvalid, safetext.OneLine(e), p)
		}
	}
	for _, in := range inputs {
		if !publicationNameRE.MatchString(in.Name) || !publicationVersionRE.MatchString(in.Version) || !task.ValidRunID(in.Run) {
			return fmt.Errorf("%w: the publication input %q is not a name, a version and a run", ErrInvalid, safetext.OneLine(in.Name))
		}
	}
	return nil
}
