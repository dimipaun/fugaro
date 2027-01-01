package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

const (
	docLayer   = "layer"
	docProject = "project"

	configStatusVersion = 1
)

// cfgDoc is one published config document beside this machine's working copy
// of it: what status, diff and pull compare.
type cfgDoc struct {
	name    string
	key     string
	limit   int
	baseGen string
	// ours is the working copy; hasOurs is false when this machine has none.
	ours    []byte
	hasOurs bool
	// theirs is the bucket's current object, read only by the commands that
	// need its bytes.
	theirs []byte
	exists bool
	gen    int64
	// executable is set by status: the unpublished layer changes a key that runs as shell.
	executable bool
}

// cfgSession is the bucket and the documents a status, diff or pull judges.
type cfgSession struct {
	lc      *localcfg.Config
	b       *blobx.Bucket
	anchor  SharedAnchor
	layer   *cfgDoc
	project *cfgDoc // nil when the installation publishes no project document
	// warn takes what a read sets aside (R3); nil is stderr.
	warn io.Writer
	// pulled is the project config a pull is about to write: the repo settings
	// may need an entry only it has.
	pulled *localcfg.Config
}

func (s *cfgSession) warnLine(m string) {
	w := s.warn
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintln(w, m)
}

func (s *cfgSession) docs(only string) []*cfgDoc {
	var out []*cfgDoc
	if s.layer != nil && (only == "" || only == docLayer) {
		out = append(out, s.layer)
	}
	if s.project != nil && (only == "" || only == docProject) {
		out = append(out, s.project)
	}
	return out
}

// openCfgSession selects the project without remembering the checkout (the
// commands only read the bucket) and reads this machine's side of each document.
func openCfgSession(ctx context.Context, only string) (*cfgSession, error) {
	if only != "" && only != docLayer && only != docProject {
		return nil, userErr("--document is layer or project")
	}
	lc, err := selectedProjectErr(ctx, cloudOptions{}, resolveCheckout)
	if err != nil {
		return nil, userErr("%v", err)
	}
	if lc == nil {
		return nil, userErr("no project selected: run this in a checkout of a project")
	}
	return cfgSessionFor(ctx, lc)
}

// cfgSessionFor opens the bucket of lc and reads this machine's side of each
// document.
func cfgSessionFor(ctx context.Context, lc *localcfg.Config) (*cfgSession, error) {
	bucket := "fugaro-runs-" + lc.GCPProject
	if fakeEndpointsOnGS(lc, lc.BucketURL()) {
		return nil, userErr("the project's storage endpoint is a fake: nothing is published there")
	}
	b, err := sharedBucketOpener(ctx, lc.BucketURL())
	if err != nil {
		return nil, remote(err)
	}
	s := &cfgSession{lc: lc, b: b, anchor: SharedAnchor{Name: lc.Name, GCPProject: lc.GCPProject, Bucket: bucket, ImageSource: lc.ImageSource}}
	s.layer = &cfgDoc{name: docLayer, key: config.ReposKey, limit: config.ReposMaxBytes, baseGen: lc.LayerGeneration}
	if file, ferr := localcfg.ReposFile(os.Getenv, lc.Name); ferr == nil {
		if data, rerr := readReposFile(file); rerr == nil {
			s.layer.ours, s.layer.hasOurs = data, true
		} else if !errors.Is(rerr, os.ErrNotExist) {
			_ = b.Close()
			return nil, userErr("%v", rerr)
		}
	}
	if lc.RunsBucketName() == bucket {
		s.project = &cfgDoc{name: docProject, key: infra.ProjectConfigObject, limit: projectConfigMaxBytes, baseGen: lc.ProjectConfigGeneration}
	}
	return s, nil
}

// read loads the object's current bytes and generation.
func (s *cfgSession) read(ctx context.Context, d *cfgDoc) error {
	data, gen, err := s.b.ReadMaxStrict(ctx, d.key, d.limit)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		d.theirs, d.exists, d.gen = nil, false, 0
		return nil
	case errors.Is(err, blobx.ErrTooLarge):
		return userErr("the published %s is over %d KiB: fugaro config rollback restores one that is not", d.name, d.limit>>10)
	case err != nil:
		return bucketErr("gs://"+s.anchor.Bucket, "reading "+d.key, err)
	}
	if d.name == docProject {
		if data, err = withoutDocumentLocalKeys(data, s.warnLine); err != nil {
			return userErr("the published project config: %v", err)
		}
	}
	d.theirs, d.exists, d.gen = data, true, gen
	return nil
}

// cfgReadGeneration is a test seam over the bucket's read by generation.
var cfgReadGeneration = func(ctx context.Context, b *blobx.Bucket, key string, gen int64) ([]byte, error) {
	return b.ReadGeneration(ctx, key, gen)
}

// base is the object at the generation this machine recorded. known is false
// when none is recorded or the bucket no longer holds it; any other failed read
// is an error, never an absent base, so a pull cannot adopt the published keys
// over a local change because of a network or permission error.
func (s *cfgSession) base(ctx context.Context, d *cfgDoc) (data []byte, known bool, err error) {
	gen, perr := strconv.ParseInt(d.baseGen, 10, 64)
	if perr != nil {
		return nil, false, nil
	}
	data, err = cfgReadGeneration(ctx, s.b, d.key, gen)
	switch {
	case err == nil:
		// History, not a config in use: with its old names, both keys would read
		// as changed on both sides.
		if d.name == docLayer {
			return historyRepos(data), true, nil
		}
		data, _, _ = renamedProjectConfig(data)
		return data, true, nil
	case errors.Is(err, blobx.ErrNotExist), errors.Is(err, blobx.ErrNoGenerations):
		return nil, false, nil
	}
	return nil, false, bucketErr("gs://"+s.anchor.Bucket, "reading "+d.key+" at generation "+d.baseGen, err)
}

// workingCopy is this machine's side of the merge: the layer file, or the
// project keys of the config (never a personal one).
func (s *cfgSession) workingCopy(d *cfgDoc, base []byte) ([]byte, error) {
	if d.name == docLayer {
		return currentRepos(d.ours), nil
	}
	return projectOurs(s.lc, "", base)
}

// check refuses a published document this release would not accept. The
// project config is not quoted: what the bucket holds is unvalidated text.
func (s *cfgSession) check(d *cfgDoc, data []byte) error {
	if d.name == docProject {
		if err := checkProjectDocument(data, s.anchor); err != nil {
			return userErr("the published project config%s", publishedProjectWhy(err))
		}
		return nil
	}
	lc := s.lc
	if s.pulled != nil {
		// What the next command reads; an entry only the old config has is gone.
		lc = s.pulled
	}
	return publishedLayerRefusal(data, lc)
}

func newConfigStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Say whether each published config document has unpublished changes here, or moved in the bucket",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			s, err := openCfgSession(ctx, "")
			if err != nil {
				return err
			}
			s.warn = cmd.ErrOrStderr()
			defer s.b.Close()
			doc := configStatusDoc{Version: configStatusVersion, Project: s.lc.Name}
			for _, d := range s.docs("") {
				st, err := s.status(ctx, d)
				if err != nil {
					return err
				}
				doc.Documents = append(doc.Documents, st)
			}
			if pending, _, perr := applyRecordRead(s.lc); perr == nil {
				doc.Owed = pending.Names()
			}
			if doc.Owed == nil {
				doc.Owed = []string{}
			}
			w := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				return enc.Encode(doc)
			}
			for _, st := range doc.Documents {
				fmt.Fprintf(w, "%s: %s\n", st.Document, st.words())
			}
			if len(doc.Owed) > 0 {
				fmt.Fprintf(w, "owed: %s (fugaro apply runs them)\n", strings.Join(doc.Owed, ", "))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the answer as a JSON document")
	return cmd
}

// configStatusDoc is `config status --json`.
type configStatusDoc struct {
	Version   int               `json:"version"`
	Project   string            `json:"project"`
	Documents []configDocStatus `json:"documents"`
	Owed      []string          `json:"owed"`
}

type configDocStatus struct {
	Document string `json:"document"`
	// Published is whether the bucket holds the document.
	Published bool `json:"published"`
	// Unpublished is whether the working copy differs from its base.
	Unpublished bool `json:"unpublished"`
	// Moved is whether the bucket is past the generation this machine recorded.
	Moved bool `json:"moved"`
	// Generation is the bucket's current generation, Base the recorded one.
	Generation string `json:"generation"`
	Base       string `json:"base"`
}

func (st configDocStatus) words() string {
	var parts []string
	switch {
	case !st.Published:
		parts = append(parts, "not published yet")
	case st.Moved:
		parts = append(parts, "the bucket moved (fugaro config pull)")
	}
	switch {
	case st.Unpublished && st.Published && st.Base == "" && st.Document == docLayer:
		parts = append(parts, "differs from the published copy (fugaro config pull or fugaro config publish)")
	case st.Unpublished:
		parts = append(parts, "unpublished changes (fugaro apply)")
	}
	if len(parts) == 0 {
		return "up to date"
	}
	return strings.Join(parts, "; ")
}

// status reads one metadata listing for the bucket's generation, and the base
// at the recorded generation for the working copy's changes. It writes nothing.
func (s *cfgSession) status(ctx context.Context, d *cfgDoc) (configDocStatus, error) {
	st := configDocStatus{Document: d.name, Base: d.baseGen}
	var cur int64
	vs, err := s.b.ListVersions(ctx, d.key)
	switch {
	case errors.Is(err, blobx.ErrNoGenerations):
		// A backend with no generations: the object itself says whether it is there.
		if err := s.read(ctx, d); err != nil {
			return st, err
		}
		st.Published = d.exists
	case err != nil:
		return st, bucketErr("gs://"+s.anchor.Bucket, "listing "+d.key, err)
	default:
		if len(vs) > 0 {
			st.Published, cur = true, vs[0].Generation
			st.Generation = strconv.FormatInt(cur, 10)
		}
	}
	st.Moved = st.Published && st.Generation != "" && d.baseGen != "" && st.Generation != d.baseGen
	base, known, err := s.base(ctx, d)
	if err != nil {
		return st, err
	}
	if !known {
		if err := s.read(ctx, d); err != nil {
			return st, err
		}
		if d.exists {
			if err := s.check(d, d.theirs); err != nil {
				return st, err
			}
		}
		base = d.theirs
	}
	if !d.hasOurs && d.name == docLayer {
		return st, nil
	}
	if base == nil {
		st.Unpublished = true
		if d.name == docLayer {
			d.executable, err = layerChangesExecutable(s.lc.Name, nil, d.ours)
		}
		return st, err
	}
	ours, err := s.workingCopy(d, base)
	if err != nil {
		return st, err
	}
	changes, err := configmerge.Diff(base, ours)
	if err != nil {
		return st, userErr("the working copy is not a document this release reads: %s", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	st.Unpublished = len(changes) > 0
	if st.Unpublished && d.name == docLayer {
		d.executable, err = layerChangesExecutable(s.lc.Name, base, ours)
	}
	return st, err
}

// layerChangesExecutable is publish's gate over two layer documents; a base
// that does not parse counts every executable key as changed, as publish does.
// A working copy that does not parse cannot be judged, so it is an error.
func layerChangesExecutable(project string, base, ours []byte) (bool, error) {
	var prev *config.ProjectRepos
	if base != nil {
		if p, bad := config.ParseProjectRepos(base, config.ReposAnchor{}); len(bad) == 0 {
			prev = p
		}
	}
	next, ps := config.ParseProjectRepos(ours, config.ReposAnchor{})
	if len(ps) > 0 {
		return false, invalidReposFile(project, ps)
	}
	changes, err := executableChanges(prev, next)
	return err != nil || len(changes) > 0, nil
}

// invalidReposFile is why project's working copy of the repo settings cannot
// be judged, and what to do.
func invalidReposFile(project string, ps []config.Problem) error {
	file, err := localcfg.ReposFile(os.Getenv, project)
	if err != nil {
		return userErr("%v", err)
	}
	// The remedy comes first, so the cut never takes it.
	fix := "fix " + filepath.Base(file) + ": "
	why := fix + ps[0].String()
	if paths, ok := onlyRetiredPaths(ps); ok {
		why = fix + "delete retired " + paths
	} else if ps[0].Code == codeNoSecretEntry {
		why = ps[0].Message
	} else if ps[0].Code == config.CodeUnknownKey {
		why = "upgrade fugaro or " + why
	}
	// 99 keeps the line under 140 characters behind apply's own prefix.
	return userErr("%s", clipped(why, 99))
}

// unpublishedDocs names the config documents whose working copy differs from
// what this machine last published or pulled, and whether the layer's
// difference touches config.ExecutableKeys. It writes nothing.
func unpublishedDocs(ctx context.Context, lc *localcfg.Config) (names []string, executable bool, err error) {
	s, err := cfgSessionFor(ctx, lc)
	if err != nil {
		return nil, false, err
	}
	s.warn = io.Discard
	defer s.b.Close()
	for _, d := range s.docs("") {
		st, err := s.status(ctx, d)
		if err != nil {
			return nil, false, err
		}
		if st.Unpublished {
			names = append(names, d.name)
			executable = executable || d.executable
		}
	}
	return names, executable, nil
}

func newConfigDiffCmd() *cobra.Command {
	var only string
	cmd := &cobra.Command{
		Use:   "diff",
		Short: "Print the key-level changes of the working copy against the generation it was published from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			s, err := openCfgSession(ctx, only)
			if err != nil {
				return err
			}
			s.warn = cmd.ErrOrStderr()
			defer s.b.Close()
			w := cmd.OutOrStdout()
			for _, d := range s.docs(only) {
				if err := s.read(ctx, d); err != nil {
					return err
				}
				if d.exists {
					if err := s.check(d, d.theirs); err != nil {
						return err
					}
				}
				base, known, err := s.base(ctx, d)
				if err != nil {
					return err
				}
				if !known {
					base = d.theirs
				}
				if base == nil {
					base = []byte("{}\n")
				}
				if !d.hasOurs && d.name == docLayer {
					continue
				}
				ours, err := s.workingCopy(d, base)
				if err != nil {
					return err
				}
				changes, err := configmerge.Diff(base, ours)
				if err != nil {
					return userErr("the %s is not a document this release reads: %s", d.name, pluginwire.Printable(oneLineCLI(err.Error())))
				}
				for _, c := range changes {
					fmt.Fprintf(w, "%s: %s %s\n", d.name, c.Kind, cappedLine(pluginwire.Printable(c.ShownKey()+": "+diffValues(c))))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&only, "document", "", "only this document: layer or project")
	return cmd
}

// diffValues is a change's values as one line. A base without a recorded
// generation is the published object, so the caller checks it first; a recorded
// one is a document this machine published or pulled after the same checks.
func diffValues(c configmerge.Change) string {
	switch c.Kind {
	case configmerge.ChangeAdded:
		return c.Ours
	case configmerge.ChangeRemoved:
		return "was " + c.Base
	}
	return c.Base + " -> " + c.Ours
}

func newConfigPullCmd() *cobra.Command {
	var merge mergeFlags
	cmd := &cobra.Command{
		Use:   "pull",
		Short: "Merge the published repo settings and project config into this machine's files",
		Long: "Merge the published documents into this machine's working copies and record the generations " +
			"they were read at. A key changed here and there is a conflict: nothing is written, and --ours or --theirs settles it. " +
			"A bare --ours still takes the published list of who has access, such as terraform.budget_admins; --ours=KEY keeps yours. " +
			"With no recorded generation the published repo settings replace the file, which is backed up. " +
			"A key of this machine's own <project>.local.yaml is never touched.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolve, err := merge.resolution()
			if err != nil {
				return userErr("nothing was pulled: %v", err)
			}
			// `update` sends a clash here, before it has published the new names.
			if agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())) == "" {
				done, err := fenceOldNames(cmd)
				defer done()
				if err != nil {
					return err
				}
			}
			ctx := cmd.Context()
			s, err := openCfgSession(ctx, "")
			if err != nil {
				return err
			}
			s.warn = cmd.ErrOrStderr()
			defer s.b.Close()
			if config.ReadsOldNames() {
				// Names the file and the edit, where a rename needs a person.
				if _, err := filesToRename(policyConfigPath(s.lc), s.lc.Name); err != nil {
					return err
				}
			}
			plan := make([]*pullPlan, 0, 2)
			// The project config first: the repo settings are judged against it.
			for _, d := range slices.Backward(s.docs("")) {
				p, err := s.planPull(ctx, d, resolve, cmd.OutOrStdout())
				if err != nil {
					if ce := new(pullConflictError); errors.As(err, &ce) {
						return userErr("%s", ce)
					}
					return err
				}
				if p == nil {
					continue
				}
				plan = append(plan, p)
				if d.name == docProject {
					if s.pulled, err = parseSharedDoc(withoutUnknownKeys(p.merged), s.anchor, true); err != nil {
						return userErr("nothing was pulled: the merged %s is invalid", d.name)
					}
					if err := checkRecordedAddress(ctx, s.lc, p.merged, s.anchor, s.warnLine, rollbackFix(ctx, s.b, d.baseGen, d.gen)); err != nil {
						return fmt.Errorf("nothing was pulled: %w", err)
					}
				}
			}
			// Every document is judged before the first is written, so a conflict
			// in one leaves both working copies as they were. The repo settings are
			// written first: a failed write never leaves old ones beside a new config.
			if len(plan) > 0 && config.ReadsOldNames() {
				if err := renameThisMachinesFiles(cmd.OutOrStdout(), policyConfigPath(s.lc), s.lc.Name); err != nil {
					return err
				}
			}
			for _, p := range slices.Backward(plan) {
				if err := s.applyPull(p, cmd.OutOrStdout()); err != nil {
					return err
				}
				if p.published != nil {
					if err := printKept(cmd.OutOrStdout(), p.published, p.merged); err != nil {
						return err
					}
				}
			}
			if len(plan) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "nothing is published yet")
			}
			return nil
		},
	}
	addMergeFlags(cmd, &merge)
	return cmd
}

type pullPlan struct {
	d      *cfgDoc
	ours   []byte
	merged []byte
	// published is what the bucket holds, where merged may keep some of ours.
	published []byte
	// replaces: merged is the published document whole, with none of ours.
	replaces bool
}

// planPull merges one document and writes nothing. A document nobody
// published is no plan.
func (s *cfgSession) planPull(ctx context.Context, d *cfgDoc, resolve configmerge.Resolution, out io.Writer) (*pullPlan, error) {
	if err := s.read(ctx, d); err != nil {
		return nil, err
	}
	if d.name == docLayer {
		// The next update takes these out of the bucket; they do not keep a
		// machine from the settings beside them.
		d.theirs, _, _ = retiredKeysRemoved(d.theirs, config.InProject)
	}
	return s.planRead(ctx, d, resolve, out)
}

// planRead is planPull on a document s.read has already read, so a caller that
// judged those bytes merges the same ones.
func (s *cfgSession) planRead(ctx context.Context, d *cfgDoc, resolve configmerge.Resolution, out io.Writer) (*pullPlan, error) {
	if !d.exists {
		return nil, nil
	}
	if d.gen == 0 {
		return nil, userErr("the runs bucket keeps no object generations: there is no %s to pull", d.name)
	}
	if err := s.check(d, d.theirs); err != nil {
		return nil, err
	}
	theirs := currentRepos(d.theirs)
	if d.name == docProject {
		theirs = currentProject(d.theirs)
	}
	base, known, err := s.base(ctx, d)
	if err != nil {
		return nil, err
	}
	toOurs := resolve.All == configmerge.SideOurs || len(resolve.Keys) > 0
	if !known {
		// No recorded base (R7): the published keys win where the owner names no
		// side, but for the repo settings once one key is named.
		base = []byte("{}\n")
		if resolve.All == "" && (d.name == docProject || !toOurs) {
			resolve.All = configmerge.SideTheirs
		}
	}
	ours, err := s.workingCopy(d, base)
	if err != nil {
		return nil, err
	}
	if d.name == docLayer && !d.hasOurs {
		return &pullPlan{d: d, merged: theirs}, nil
	}
	if _, perr := strconv.ParseInt(d.baseGen, 10, 64); d.name == docLayer && perr != nil && !toOurs {
		// Nothing says which side a key was removed on, so the pull is the
		// published layer whole; the file it replaces is backed up.
		return &pullPlan{d: d, ours: ours, merged: theirs, replaces: true}, nil
	}
	mine := ours
	if d.name == docLayer {
		mine, _, _ = retiredKeysRemoved(ours, config.InProject)
	} else if mine, _, err = withoutBuildAccount(ours); err != nil {
		return nil, userErr("nothing was pulled: %v", err)
	}
	published := theirs
	if baseGen, perr := strconv.ParseInt(d.baseGen, 10, 64); d.name == docProject && known && perr == nil {
		theirs = guardMovedKeys(ctx, s.b, baseGen, base, ours, theirs, s.warnLine)
	}
	if d.name == docProject && resolve.All == configmerge.SideOurs {
		if mine, err = withPublishedAccess(base, mine, theirs, resolve, false, out); err != nil {
			return nil, userErr("nothing was pulled: %s", pluginwire.Printable(oneLineCLI(err.Error())))
		}
	}
	merged, err := mergeProject(base, mine, theirs, resolve, out, known && s.check(d, base) != nil, nil, true)
	var ce *projectConflictError
	if errors.As(err, &ce) {
		return nil, &pullConflictError{doc: d.name, keys: ce.keys}
	}
	if err != nil {
		return nil, userErr("nothing was pulled: %s", err)
	}
	if err := s.check(d, merged); err != nil {
		return nil, userErr("nothing was pulled: the merged %s is invalid", d.name)
	}
	return &pullPlan{d: d, ours: ours, merged: merged, published: published}, nil
}

// accessKeys are the lists of the project config that say who has access.
// shortcut: pools.*.allowed_users is not here, because a merge takes pools as one
// value with its other settings; add it if pools ever merge entry by entry.
var accessKeys = [][]string{
	{"terraform", "operators"}, {"terraform", "admins"}, {"terraform", "budget_admins"},
	{"mobile_allow"}, {"verifier_accounts"}, {"followup", "trusted"},
}

// accessList is one of accessKeys in doc, nil where it has none.
func accessList(doc []byte, path []string) *yaml.Node {
	n := projectKeyNodes(doc)[path[0]]
	for _, k := range path[1:] {
		n = mappingChildNode(n, k)
	}
	return n
}

// rosterKeys are the accessKeys a converge derives from the roster.
var rosterKeys = []string{"terraform.operators", "terraform.admins"}

// allRosterKeys is rosterKeys as withRosterLists reads them.
var allRosterKeys = map[string]bool{rosterKeys[0]: true, rosterKeys[1]: true}

// withRosterLists is the published theirs with the lists ours holds from the
// roster, where read says this run derived them: a merge against it then meets no
// conflict there and keeps them.
func withRosterLists(ours, theirs []byte, read map[string]bool) ([]byte, error) {
	var doc yaml.Node
	changed := false
	for _, key := range rosterKeys {
		path := strings.Split(key, ".")
		mine := accessList(ours, path)
		if !read[key] || configmerge.NodeEqual(mine, accessList(theirs, path)) {
			continue
		}
		if !changed {
			if err := yaml.Unmarshal(theirs, &doc); err != nil {
				return nil, err
			}
			changed = true
		}
		root := doc.Content[0]
		block := mappingChildNode(root, path[0])
		if block == nil || block.Kind != yaml.MappingNode {
			block = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			setPair(root, path[0], block)
		}
		setPair(block, path[1], mine)
		if len(block.Content) == 0 {
			setPair(root, path[0], nil)
		}
	}
	if !changed {
		return theirs, nil
	}
	return configmerge.Marshal(&doc)
}

// withPublishedAccess is ours with the published value of each access list the
// merge would otherwise settle for this machine, unless --ours names it: a bare
// --ours would give a removed person access again at the next publish. A list the
// base held and the published config lacks was deleted, as every release publishes
// these keys; with no base that is not known, so this machine's list stays.
// noMerge does what a merge does by itself: it takes a list only the bucket changed
// too, and returns a projectConflictError for one no flag settles.
func withPublishedAccess(base, ours, theirs []byte, resolve configmerge.Resolution, noMerge bool, out io.Writer) ([]byte, error) {
	var docs [3]yaml.Node
	for i, data := range [][]byte{base, ours, theirs} {
		if err := yaml.Unmarshal(data, &docs[i]); err != nil {
			return nil, err
		}
		if len(docs[i].Content) != 1 || docs[i].Content[0].Kind != yaml.MappingNode {
			return ours, nil // the merge names the fault
		}
	}
	at := func(doc int, path []string) *yaml.Node {
		n := docs[doc].Content[0]
		for _, k := range path {
			n = mappingChildNode(n, k)
		}
		return n
	}
	changed := false
	var unsettled []string
	for _, path := range accessKeys {
		key := strings.Join(path, ".")
		b, o, t := at(0, path), at(1, path), at(2, path)
		// A block the bucket dropped and this machine edited merges as one value, which
		// would keep a list this machine never touched.
		untouched := configmerge.NodeEqual(o, b) &&
			(len(path) == 1 || at(2, path[:1]) != nil || configmerge.NodeEqual(at(1, path[:1]), at(0, path[:1])))
		if resolve.Keys[key] == configmerge.SideOurs || configmerge.NodeEqual(o, t) || untouched && !noMerge || configmerge.NodeEqual(t, b) {
			continue
		}
		if noMerge && resolve.All == "" && resolve.Keys[key] == "" && !configmerge.NodeEqual(o, b) {
			unsettled = append(unsettled, key)
			continue
		}
		parent, last := docs[1].Content[0], path[len(path)-1]
		if len(path) > 1 {
			if parent = at(1, path[:1]); parent == nil || parent.Kind != yaml.MappingNode {
				parent = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				setPair(docs[1].Content[0], path[0], parent)
			}
		}
		setPair(parent, last, t)
		if len(parent.Content) == 0 && len(path) > 1 && at(2, path[:1]) == nil {
			setPair(docs[1].Content[0], path[0], nil)
		}
		changed = true
		none := ""
		if t == nil || len(t.Content) == 0 {
			none = " (none)"
		}
		keep := "copy only that list back from the backup"
		if noMerge { // until apply publishes, a list copied back clashes again
			keep = "copy it from the backup and run fugaro apply --ours=" + key
		}
		fmt.Fprintf(out, "took the published %s%s; to keep yours, %s\n", key, none, keep)
	}
	if len(unsettled) > 0 {
		return nil, &projectConflictError{keys: unsettled}
	}
	if !changed {
		return ours, nil
	}
	return configmerge.Marshal(&docs[1])
}

// setPair sets key of mapping m to v, or cuts it where v is nil.
func setPair(m *yaml.Node, key string, v *yaml.Node) {
	i := pairAt(m, key)
	switch {
	case v == nil && i >= 0:
		m.Content = slices.Delete(m.Content, i, i+2)
	case v != nil && i >= 0:
		m.Content[i+1] = v
	case v != nil:
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
	}
}

// withoutBuildAccount cuts the deprecated build.service_account, which `update`
// clears and no document may hold: kept, it would make every merge invalid, and the
// clash that sent the person to the pull stops the update before it clears the key.
func withoutBuildAccount(ours []byte) (next []byte, cut bool, err error) {
	build := projectKeyNodes(ours)["build"]
	if build == nil || build.Kind != yaml.MappingNode || pairAt(build, "service_account") < 0 {
		return ours, false, nil
	}
	key := []string{"build", "service_account"}
	if len(build.Content) == 2 {
		key = key[:1] // its only key: no empty block stays
	}
	next, err = cutKey(ours, key)
	return next, err == nil, err
}

// pullConflictError is a document changed here and in the bucket.
type pullConflictError struct {
	doc  string
	keys []string
}

func (e *pullConflictError) Error() string {
	return fmt.Sprintf("nothing was pulled: %s changed here and in the bucket (%s); settle with --ours or --theirs", e.doc, conflictKeys(e.keys))
}

func (s *cfgSession) applyPull(p *pullPlan, w io.Writer) error {
	if p.d.name == docProject {
		if err := recordProjectConfig(s.lc, p.ours, p.merged, p.d.gen, w); err != nil {
			return err
		}
		if _, cut, _ := withoutBuildAccount(p.ours); cut {
			fmt.Fprintln(w, "dropped build.service_account: it is deprecated and does nothing")
		}
		return nil
	}
	file, err := localcfg.ReposFile(os.Getenv, s.lc.Name)
	if err != nil {
		return userErr("nothing was pulled: %v", err)
	}
	if p.d.hasOurs {
		line := layerMergedLine
		if p.replaces {
			line = "replaced %s with the published settings (backup at %s)\n"
		}
		if err := writeMergedLayer(w, line, file, p.ours, p.merged); err != nil {
			return err
		}
	} else if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return userErr("writing the published layer to %s: %v", file, err)
	} else if err := writeFileAtomic(file, p.merged); err != nil {
		return userErr("writing the published layer to %s: %v", file, err)
	}
	return layerGenerationRecord(w, policyConfigPath(s.lc), s.lc, p.d.gen)
}

// conflictKeys names at most five keys, so the refusal stays one short line.
func conflictKeys(keys []string) string {
	if len(keys) <= 5 {
		return strings.Join(keys, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(keys[:5], ", "), len(keys)-5)
}
