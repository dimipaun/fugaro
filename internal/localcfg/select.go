package localcfg

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/agentenv"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
)

// Checkout is the checkout a command acts on, when its git toplevel holds
// a fugaro.yaml.
type Checkout struct {
	Root    string // git toplevel
	Project string // its fugaro.yaml's project:, "" when absent
	// GCPProject is its fugaro.yaml's gcp_project:, "" when absent.
	GCPProject string
	// There is deliberately no Provider here. A checkout's own git.provider
	// is a claim the checkout makes, and the identity a checkout is
	// remembered by (CheckoutIdentity) has to be the one its origin remote
	// proves: internal/cli's recordCheckout derives the provider from the
	// origin's host (providerForHost) and never consults the file, because
	// consulting it is how a fork or a hostile pull request that copies
	// `project:` and `git.provider:` gets remembered as one of the project's
	// checkouts. A field here would be a value with no reader and one
	// tempting caller.
}

// SelectInput is everything that can select a project config.
type SelectInput struct {
	Config     string    // --config
	Project    string    // --project
	Checkout   *Checkout // nil outside a checkout (no git toplevel, or no fugaro.yaml there)
	EnvProject string    // $FUGARO_PROJECT
	EnvConfig  string    // $FUGARO_CONFIG
	// Name is fugaro setup's --name: where nothing else selects one of
	// several project configs it is the project's name, which has a config or
	// is to be created. Only with Creating.
	Name string
	// Origin, when set, gives the checkout's origin host and repository (owner/name):
	// where nothing else selects one of several project configs, the one
	// project that lists it is selected. Called only then.
	Origin func() (host, repo string)
	// Creating is fugaro setup, which writes the project config: a missing
	// one is not refused (the selection then has no config), but the
	// checkout's project still has to agree.
	Creating bool
	Getenv   func(string) string
	// Terminal is whether stdin is a terminal. Its zero value counts as none,
	// so a caller that does not set it fails closed: an IDE marker reads as an
	// agent.
	Terminal bool
	// GCPProject is the GCP project the checkout's fugaro.yaml names, or
	// --gcp-project: with a joined project's own, the only way a shared config
	// is found. Never guessed.
	GCPProject string
	// GCPFlag is --gcp-project alone, as the person typed it.
	GCPFlag string
	// Shared, when set (cloud commands), fetches project name's published
	// config from the runs bucket of gcpProject, with an optional note. It is
	// tried only where no local config exists. Nil is the offline commands.
	Shared func(name, gcpProject string) (*Config, string, error)
}

// Selection is the project config a command acts on, and why.
type Selection struct {
	// Path is the project config's file; Name its project. With Creating
	// and no config, Path is where it goes when a name is known, and both
	// may be "".
	Path, Name string
	// From is what selected it: "--config", "--project", "checkout",
	// "FUGARO_PROJECT", "FUGARO_CONFIG", "only project config", "default
	// project" (saved by the owner, never read in an agent session) or "shared
	// config" (the one published to the runs bucket: Path is "" then, and
	// nothing may write it).
	From string
	// Notes are selectors that lost to a higher one, for stderr.
	Notes []string
}

// SelectError is a refusal to pick a project config (exit 1).
type SelectError struct {
	Msg string
	// Projects are the projects this machine knows, joined ones too, when the
	// refusal leaves the choice to another selector.
	Projects []string
	// Joined says the project is known and only joined here, unlike a run that
	// names no project at all.
	Joined bool
}

func (e *SelectError) Error() string { return e.Msg }

// ProjectFlagHint is the part of a SelectError that a command with no --project
// takes out.
const ProjectFlagHint = " (or pass --project <name>)"

// MismatchError is a config found whose gcp_project is not the checkout's. It
// is not a SelectError: a project is selected, so "none selected" would be
// false. Config is it, for a reader that only gates on it.
type MismatchError struct {
	Msg    string
	Config *Config
}

func (e *MismatchError) Error() string { return e.Msg }

// Select picks the project config a command acts on. Explicit selectors
// never lose to the environment; first match wins:
//
//  1. --config <file>;
//  2. --project <name>;
//  3. the checkout's fugaro.yaml project:;
//  4. $FUGARO_PROJECT;
//  5. $FUGARO_CONFIG;
//  6. exactly one project config (unless fugaro setup's --name names another
//     project: that project's first run);
//  7. with several, the one whose config lists the checkout's origin
//     repository, then the saved default project.
//
// Two selectors naming different projects are refused (the checkout
// against --config, --project or $FUGARO_PROJECT; --config against
// --project), never resolved silently. $FUGARO_PROJECT is ignored with a
// note when --config or --project, outside a checkout, selects another
// project; $FUGARO_CONFIG likewise when anything above it does.
// $FUGARO_CONFIG naming the project a higher step selected is used only
// when that project has no config under projects/; when it has one, that
// one is used (with a note), and a $FUGARO_CONFIG disagreeing with it on
// the GCP project or the runs bucket is refused.
//
// A joined project counts as a project config in 2 to 7, read from its shared
// config, unless Creating; a local config of the same name wins.
//
// A config whose gcp_project is not the one the checkout names is refused,
// unless --config named it. One a sign-in link wrote is refused to a checkout that
// names no gcp_project (CheckLinkedCheckout).
func Select(in SelectInput) (Selection, *Config, error) {
	s := selector{in: in}
	sel, c, err := s.run()
	if co := in.Checkout; err == nil && sel.From != "--config" && c != nil && co != nil && co.GCPProject != "" && c.GCPProject != co.GCPProject {
		where := sel.Path
		if where == "" {
			where = "the shared config"
		}
		return Selection{}, nil, &MismatchError{Config: c, Msg: fmt.Sprintf("fugaro.yaml says gcp_project %s but %s says %s: fix the wrong one, or pass --config", co.GCPProject, where, c.GCPProject)}
	}
	if err == nil && sel.From == "checkout" {
		if err := CheckLinkedCheckout(in.Getenv, in.Checkout, c, in.GCPFlag); err != nil {
			return Selection{}, nil, err
		}
	}
	return sel, c, err
}

type selector struct {
	in    SelectInput
	names []string
	err   error
	read  bool
}

// projects are the projects this machine knows, without the joined ones for
// fugaro setup, which writes a config of its own; an error reading either
// directory is returned, never taken for "none".
func (s *selector) projects() ([]string, error) {
	if !s.read {
		list := KnownProjects
		if s.in.Creating {
			list = Projects
		}
		s.names, s.err = list(s.in.Getenv)
		if s.err != nil {
			s.err = fmt.Errorf("listing the project configs: %w", s.err)
		}
		s.read = true
	}
	return s.names, s.err
}

func (s *selector) refuse(format string, a ...any) error {
	return &SelectError{Msg: fmt.Sprintf(format, a...)}
}

// refuseListing is refuse, listing the project configs at the end of the
// message, and in the error.
func (s *selector) refuseListing(format string, a ...any) error {
	names, err := s.projects()
	if err != nil {
		return err
	}
	list := "none yet"
	if len(names) > 0 {
		list = strings.Join(names, ", ")
	}
	return &SelectError{Msg: fmt.Sprintf(format, a...) + "; the projects are: " + list + " (the GCP project is --gcp-project)", Projects: names}
}

// where names a selector in a note or a refusal.
func where(from string) string {
	if from == "checkout" {
		return "this checkout"
	}
	return from
}

// nameRule is how a project name is spelled, for refusals.
const nameRule = "1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit"

func (s *selector) run() (Selection, *Config, error) {
	in := s.in
	co := in.Checkout
	// The checkout's own rules, whatever selects the project: it must name
	// a project, and the environment can't say another.
	if co != nil {
		switch {
		case co.Project == "":
			return Selection{}, nil, s.refuse("this checkout's fugaro.yaml has no `project:`; add `project: <name>` (fugaro config example shows it)")
		case !config.ProjectNameRE.MatchString(co.Project):
			return Selection{}, nil, s.refuse("this checkout's fugaro.yaml names project %q, which is not a project name (%s)", co.Project, nameRule)
		case in.EnvProject != "" && in.EnvProject != co.Project:
			return Selection{}, nil, s.refuse("this checkout belongs to project %s; FUGARO_PROJECT says %s", co.Project, in.EnvProject)
		case in.Project != "" && in.Project != co.Project:
			return Selection{}, nil, s.refuse("this checkout belongs to project %s; --project says %s", co.Project, in.Project)
		}
	}
	// 1. --config.
	if in.Config != "" {
		c, err := Load(in.Config)
		if errors.Is(err, ErrMissing) && in.Creating {
			// fugaro setup creates it, for the project the other
			// selectors name, which the checkout already agreed with.
			name := in.Project
			if co != nil {
				name = co.Project
			}
			return s.withNotes(Selection{Path: in.Config, Name: name, From: "--config"}, nil)
		}
		if err != nil {
			return Selection{}, nil, fmt.Errorf("--config: %w", err)
		}
		switch {
		case in.Project != "" && in.Project != c.Name:
			return Selection{}, nil, s.refuse("--config names project %s, but --project says %s", c.Name, in.Project)
		case co != nil && co.Project != c.Name:
			return Selection{}, nil, s.refuse("this checkout belongs to project %s; --config names project %s", co.Project, c.Name)
		}
		return s.withNotes(Selection{Path: in.Config, Name: c.Name, From: "--config"}, c)
	}
	// 2. --project.
	if in.Project != "" {
		return s.named(in.Project, "--project")
	}
	// 3. The checkout.
	if co != nil {
		return s.named(co.Project, "checkout")
	}
	// 4. $FUGARO_PROJECT.
	if in.EnvProject != "" {
		return s.named(in.EnvProject, "FUGARO_PROJECT")
	}
	// 5. $FUGARO_CONFIG.
	if in.EnvConfig != "" {
		c, err := Load(in.EnvConfig)
		if errors.Is(err, ErrMissing) && in.Creating {
			return Selection{Path: in.EnvConfig, From: "FUGARO_CONFIG"}, nil, nil
		}
		if err != nil {
			return Selection{}, nil, fmt.Errorf("FUGARO_CONFIG: %w", err)
		}
		return Selection{Path: in.EnvConfig, Name: c.Name, From: "FUGARO_CONFIG"}, c, nil
	}
	// 6. The only project config.
	names, err := s.projects()
	if err != nil {
		return Selection{}, nil, err
	}
	switch len(names) {
	case 1:
		// --name (fugaro setup) for another project than the only one is a
		// first run of that project, as with several configs. Renaming the
		// installation is refused later, by the installation's own name.
		if in.Creating && in.Name != "" && in.Name != names[0] {
			return s.named(in.Name, "--name")
		}
		c, path, err := LoadProject(in.Getenv, names[0])
		if errors.Is(err, ErrMissing) {
			return s.named(names[0], "only project config") // joined
		}
		if err != nil {
			return Selection{}, nil, err
		}
		return Selection{Path: path, Name: c.Name, From: "only project config"}, c, nil
	case 0:
		if in.Creating {
			return Selection{}, nil, nil
		}
		msg := "no project config; see `fugaro setup --config-only`"
		if in.Shared != nil {
			msg = "no project config: run `fugaro project join <gcp-project>`, or `fugaro setup` for a new project"
		}
		if p := legacyPath(in.Getenv); p != "" {
			if _, err := os.Stat(p); err == nil {
				msg += fmt.Sprintf(" (the old %s isn't read any more: see docs/m9-budget-and-dashboard/spec.md §13.1)", p)
			}
		}
		return Selection{}, nil, s.refuse("%s", msg)
	default:
		// --name (fugaro setup) names the project, for a first run too.
		if in.Creating && in.Name != "" {
			return s.named(in.Name, "--name")
		}
		note := ""
		if in.Origin != nil {
			if host, repo := in.Origin(); repo != "" && host != "" {
				sel, c, listed, err := s.byOrigin(names, host, repo)
				if err != nil {
					return Selection{}, nil, err
				}
				if c != nil {
					return sel, c, nil
				}
				if len(listed) > 1 {
					note = fmt.Sprintf(" (the checkout's origin repository %s is listed by %s)", strings.ToLower(repo), strings.Join(listed, ", "))
				}
			}
		}
		if !s.agentSession() {
			def, derr := ReadDefaultProject(in.Getenv)
			switch {
			case derr != nil:
				note += fmt.Sprintf(" (the saved default project is unreadable: %v)", derr)
			case def != "" && slices.Contains(names, def):
				return s.named(def, "default project")
			case def != "":
				note += fmt.Sprintf(" (the saved default project %s has no config)", def)
			}
		}
		fix := "run `export FUGARO_PROJECT=<name>`" + ProjectFlagHint
		if !s.agentSession() {
			fix = "run `fugaro project use <name>`, `export FUGARO_PROJECT=<name>`" + ProjectFlagHint
		}
		return Selection{}, nil, &SelectError{Projects: names, Msg: fmt.Sprintf(
			"several project configs (%s) and nothing selects one%s: %s, or run from a checkout whose fugaro.yaml names its project",
			strings.Join(names, ", "), note, fix)}
	}
}

// agentSession is whether the saved default is off limits (D4660): a marked
// agent session, or a nil Getenv, which fails closed (agentenv.Session reads
// it as no marker).
func (s *selector) agentSession() bool {
	return s.in.Getenv == nil || agentenv.Session(s.in.Getenv, s.in.Terminal) != ""
}

// named selects project name's config, which from named: its
// projects/<name>.yaml, else a $FUGARO_CONFIG holding that project.
func (s *selector) named(name, from string) (Selection, *Config, error) {
	in := s.in
	if !config.ProjectNameRE.MatchString(name) {
		return Selection{}, nil, s.refuseListing("%s %q is not a project name (%s)", from, name, nameRule)
	}
	c, path, err := LoadProject(in.Getenv, name)
	if errors.Is(err, ErrMissing) && in.EnvConfig != "" {
		// No canonical config: a $FUGARO_CONFIG holding this very project
		// is its config.
		if ec, eerr := Load(in.EnvConfig); eerr == nil && ec.Name == name {
			if err := s.agreesWithJoin(name, ec.GCPProject); err != nil {
				return Selection{}, nil, err
			}
			return s.withNotes(Selection{Path: in.EnvConfig, Name: name, From: from}, ec)
		}
	}
	switch {
	case errors.Is(err, ErrMissing) && in.Creating:
		return s.withNotes(Selection{Path: path, Name: name, From: from}, nil)
	case errors.Is(err, ErrMissing) && from == "checkout":
		if sel, c, ok, serr := s.shared(name, from); ok {
			return sel, c, serr
		}
		if in.Shared != nil {
			return Selection{}, nil, s.refuse("this checkout belongs to project %s; there is no project config for %s: add `gcp_project: <id>` next to `project:` in fugaro.yaml (whoever onboarded the repository can run fugaro project repos add <owner/name> in the checkout to add it), or run `fugaro setup --config-only --gcp-project <id>`", name, name)
		}
		return Selection{}, nil, s.refuse("this checkout belongs to project %s; there is no project config for %s (run `fugaro setup --config-only --gcp-project <id>`)", name, name)
	case errors.Is(err, ErrMissing):
		if sel, c, ok, serr := s.shared(name, from); ok {
			return sel, c, serr
		}
		return Selection{}, nil, s.refuseListing("%s names project %s, which has no project config", from, name)
	case err != nil:
		return Selection{}, nil, err
	}
	return s.withNotes(Selection{Path: path, Name: name, From: from}, c)
}

// agreesWithJoin refuses a $FUGARO_CONFIG that says project name is gcp where
// this machine joined it as another. fugaro setup reads no joins.
func (s *selector) agreesWithJoin(name, gcp string) error {
	if s.in.Creating {
		return nil
	}
	was, err := joinedAs(s.in.Getenv, name)
	if err != nil {
		return err
	}
	if was == "" || was == gcp {
		return nil
	}
	dir, err := joinedPath(s.in.Getenv)
	if err != nil {
		return err
	}
	return &SelectError{Joined: true, Msg: fmt.Sprintf("%s is joined as %s, but FUGARO_CONFIG says %s: unset it, or remove %s", name, was, gcp, filepath.Join(dir, name))}
}

// shared fetches the project's published config when the caller allows it
// (cloud commands) and the GCP project is known from the checkout,
// --gcp-project or the join; ok says it did (or tried to: err). The GCP
// project is never guessed, and a joined project is refused by name, never
// passed over for another.
func (s *selector) shared(name, from string) (sel Selection, c *Config, ok bool, err error) {
	in := s.in
	if in.Creating {
		return Selection{}, nil, false, nil
	}
	was, err := joinedAs(in.Getenv, name)
	if err != nil {
		return Selection{}, nil, true, err
	}
	gcp := cmp.Or(in.GCPProject, was)
	if was != "" && was != gcp {
		dir, err := joinedPath(in.Getenv)
		if err != nil {
			return Selection{}, nil, true, err
		}
		return Selection{}, nil, true, s.refuse("project %s was joined as %s, not %s: use %s, or remove %s", name, was, gcp, was, filepath.Join(dir, name))
	}
	if in.Shared == nil && was != "" {
		names, err := s.projects()
		if err != nil {
			return Selection{}, nil, true, err
		}
		return Selection{}, nil, true, &SelectError{Projects: names, Joined: true, Msg: fmt.Sprintf("project %s is joined here, not set up: this command needs its local config", name)}
	}
	if in.Shared == nil || gcp == "" {
		return Selection{}, nil, false, nil
	}
	c, note, err := in.Shared(name, gcp)
	if err != nil {
		return Selection{}, nil, true, err
	}
	sel = Selection{Name: name, From: "shared config"}
	if note != "" {
		sel.Notes = append(sel.Notes, note)
	}
	return sel, c, true, nil
}

// withNotes adds a note for each ambient selector that lost to sel's, or
// refuses a $FUGARO_CONFIG that is another copy of sel's project config
// disagreeing with it.
func (s *selector) withNotes(sel Selection, c *Config) (Selection, *Config, error) {
	in := s.in
	if in.EnvProject != "" && in.EnvProject != sel.Name && sel.From != "FUGARO_PROJECT" {
		sel.Notes = append(sel.Notes, fmt.Sprintf("ignoring FUGARO_PROJECT (%s): %s selects %s", in.EnvProject, where(sel.From), sel.Name))
	}
	if in.EnvConfig == "" || in.EnvConfig == sel.Path {
		return sel, c, nil
	}
	ec, err := Load(in.EnvConfig)
	switch {
	case err != nil:
		sel.Notes = append(sel.Notes, fmt.Sprintf("ignoring FUGARO_CONFIG (unreadable: %v): %s selects %s", err, where(sel.From), sel.Name))
	case ec.Name != sel.Name:
		sel.Notes = append(sel.Notes, fmt.Sprintf("ignoring FUGARO_CONFIG (project %s): %s selects %s", ec.Name, where(sel.From), sel.Name))
	case c != nil && (ec.GCPProject != c.GCPProject || ec.RunsBucketName() != c.RunsBucketName() || ec.BucketURL() != c.BucketURL()):
		return Selection{}, nil, s.refuse("FUGARO_CONFIG %s and %s are both project %s's config, but disagree on its GCP project or runs bucket (%s, %s against %s, %s); remove or fix one",
			in.EnvConfig, sel.Path, sel.Name, ec.GCPProject, ec.BucketURL(), c.GCPProject, c.BucketURL())
	default:
		sel.Notes = append(sel.Notes, fmt.Sprintf("ignoring FUGARO_CONFIG (project %s): project %s's config is %s", ec.Name, sel.Name, sel.Path))
	}
	return sel, c, nil
}

// byOrigin selects the project config that lists repo among its repos, when
// exactly one does; otherwise it returns no config (nothing is guessed), and
// listed names the projects that do list it. A config that still says an old
// name is counted too, or the repository's other project would be selected in
// silence, and is refused when it is the one selected.
func (s *selector) byOrigin(names []string, host, repo string) (sel Selection, c *Config, listed []string, err error) {
	// The provider is the host's, read by the one table of that pair
	// (internal/gitprov): a repository's own provider field is its config's,
	// and the host the checkout's origin names is the only thing that decides
	// which provider's repository it is. Both of Bitbucket's hosts
	// (bitbucket.org and ssh.bitbucket.org) name a bitbucket repository.
	kind := gitprov.KindForHost(host)
	var hitCfg *Config
	var hitPath string
	var hitErr error
	for _, n := range names {
		pc, path, err := LoadProject(s.in.Getenv, n)
		var old error
		if errors.Is(err, ErrOldJobShapes) {
			old = err
			if pc, err = loadOldNames(s.in.Getenv, path); err != nil {
				return Selection{}, nil, nil, err
			}
		}
		if err != nil {
			continue // a joined project lists no repositories here; an unreadable config would fail on its own if selected
		}
		for r, rc := range pc.Repos {
			// The same repository name on another host is another repository.
			if rc.Provider == "" || rc.Provider != kind {
				continue
			}
			if strings.EqualFold(strings.TrimSuffix(r, ".git"), strings.TrimSuffix(repo, ".git")) {
				listed = append(listed, n)
				hitCfg, hitPath, hitErr = pc, path, old
				break
			}
		}
	}
	if len(listed) != 1 {
		return Selection{}, nil, listed, nil
	}
	if hitErr != nil {
		return Selection{}, nil, listed, hitErr
	}
	return Selection{Path: hitPath, Name: listed[0], From: "the checkout's origin repository " + strings.ToLower(repo)}, hitCfg, listed, nil
}

// loadOldNames loads the config at path with its old key renamed in memory.
func loadOldNames(getenv func(string) string, path string) (*Config, error) {
	data, err := readConfigFile(path, true)
	if err != nil {
		return nil, err
	}
	return ParseAt(getenv, path, data)
}
