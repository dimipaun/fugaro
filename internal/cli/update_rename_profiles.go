package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"google.golang.org/api/googleapi"
	storage "google.golang.org/api/storage/v1"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// renamedProjectConfig is a project config with profiles renamed to job_shapes;
// changed is false, and out is data, where there is nothing to rename or, with
// an error, it cannot be renamed.
func renamedProjectConfig(data []byte) (out []byte, changed bool, err error) {
	out, err = localcfg.RenameOldKeys(data)
	return out, !bytes.Equal(out, data), err
}

// renamedReposSettings is renamedProjectConfig for the repo settings: profiles
// and default_profile become templates and default_template, both or neither.
func renamedReposSettings(data []byte) (out []byte, changed bool, err error) {
	out, err = config.RenameReposKeys(data)
	return out, !bytes.Equal(out, data), err
}

// historyRepos is a published generation of the repo settings as a merge base:
// history and not a config in use, so its old names are always renamed. One
// that cannot be is left for the merge to judge.
func historyRepos(data []byte) []byte {
	out, _, _ := renamedReposSettings(data)
	return out
}

// currentRepos is published repo settings as this command reads them, for a
// merge or for this machine's file. What is published is always compared by its
// own bytes, or a document that only needs the rename would not be published.
func currentRepos(data []byte) []byte {
	if !config.ReadsOldNames() {
		return data
	}
	return historyRepos(data)
}

// renamedFile is one file of this machine's whose old names are to be renamed.
type renamedFile struct {
	path      string
	old, next []byte
	line      string
	backup    func(path string, old []byte, now time.Time) (string, error)
}

// renameThisMachinesFiles renames the old names in the project config at path
// and in the project's repo settings, each backed up first and named in one
// line. Both are judged before either is written. path is "" where the config
// is not a file of this machine's.
func renameThisMachinesFiles(w io.Writer, path, project string) error {
	files, err := filesToRename(path, project)
	if err != nil {
		return err
	}
	for _, f := range files {
		backup, err := f.backup(f.path, f.old, time.Now())
		if err != nil {
			return userErr("backing up %s: %v", f.path, err)
		}
		if err := writeFileAtomic(f.path, f.next); err != nil {
			return userErr("renaming keys in %s: %v", f.path, err)
		}
		fmt.Fprintf(w, "%s in %s (backup at %s)\n", f.line, f.path, backup)
	}
	// Saved again, the kept copy takes the new names.
	if e, ok := localcfg.LoadReposCache(os.Getenv, project); ok {
		_ = localcfg.SaveReposCache(os.Getenv, project, e)
	}
	return nil
}

func filesToRename(path, project string) ([]renamedFile, error) {
	var files []renamedFile
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, userErr("reading the project config: %v", err)
		}
		next, changed, err := renamedProjectConfig(data)
		if err != nil {
			return nil, userErr("%s: %v", path, err)
		}
		if changed {
			files = append(files, renamedFile{path: path, old: data, next: next, line: "renamed profiles to job_shapes",
				backup: func(path string, _ []byte, now time.Time) (string, error) { return backupConfigFile(path, now) }})
		}
	}
	repos, err := localcfg.ReposFile(os.Getenv, project)
	if err != nil {
		return files, nil
	}
	// The move to the new file name is a later stage's.
	for _, p := range []string{repos, legacyReposFile(repos)} {
		data, err := config.ReadRegular(p, config.ReposMaxBytes)
		if err != nil {
			continue // absent, or the layer stage's to refuse
		}
		next, changed, err := renamedReposSettings(data)
		if err != nil {
			return nil, userErr("%s: %v", p, err)
		}
		if changed {
			files = append(files, renamedFile{path: p, old: data, next: next, line: "renamed profiles to templates", backup: backupFile})
		}
	}
	return files, nil
}

// refuseOldPublishedNames stops a coding agent's session before its first
// change while a published document has an old name or cannot be read: only the
// owner publishes the renamed ones. It reads the project's default bucket and
// never the file's bucket_url, which the agent can edit.
func (r *initRun) refuseOldPublishedNames(ctx context.Context, lc *localcfg.Config) error {
	if r.publishedNamesRead || lc == nil || lc.GCPProject == "" || r.o.planOnly || r.o.printVars ||
		agentMarker(os.Getenv, r.stdinTerminal()) == "" {
		return nil
	}
	_, _, data, _, err := agentViewRead(ctx, lc)
	if err != nil {
		if both := new(config.OldNameError); errors.As(err, &both) {
			return r.oldPublishedNames(ctx, lc, "project config still says "+both.Old)
		}
		return viewReadErr(err, "run it in your own terminal")
	}
	if _, changed, err := renamedProjectConfig(data); changed || err != nil {
		return r.oldPublishedNames(ctx, lc, "project config still says profiles")
	}
	if data, err = agentReposRead(ctx, lc); err != nil {
		return userErr("the published repo settings could not be read (%s); run it in your own terminal", clipped(err.Error(), 50))
	}
	if _, changed, err := renamedReposSettings(data); changed || err != nil {
		return r.oldPublishedNames(ctx, lc, "repo settings use old key names")
	}
	r.publishedNamesRead = true
	return nil
}

func (r *initRun) oldPublishedNames(ctx context.Context, lc *localcfg.Config, what string) error {
	who := "run fugaro update in your own terminal"
	if !callerRole(ctx, lc).Converges {
		who = "someone who can converge must run fugaro update"
	}
	return userErr("not updated: the published %s; %s; commands refuse until then", what, who)
}

// agentReposRead is a test seam over readAgentRepos.
var agentReposRead = readAgentRepos

// readAgentRepos is the published repo settings of the default runs bucket, nil
// when it holds none.
func readAgentRepos(ctx context.Context, lc *localcfg.Config) ([]byte, error) {
	svc, err := agentViewStorage(ctx, lc)
	if err != nil {
		return nil, err
	}
	for _, key := range []string{config.ReposKey, legacyReposKey} {
		o, data, err := defaultBucketObject(ctx, svc, lc, key, config.ReposMaxBytes)
		if err != nil {
			return nil, err
		}
		if o == nil {
			continue
		}
		var top map[string]yaml.Node
		if yamledit.SafeDecode(func() error { return yaml.Unmarshal(data, &top) }) != nil {
			// The published text is unvalidated: no part of it is echoed.
			return nil, errors.New("it is invalid")
		}
		return data, nil
	}
	return nil, nil
}

// defaultBucketObject reads one object of the GCP project's default runs
// bucket; o is nil when it is not there.
func defaultBucketObject(ctx context.Context, svc *storage.Service, lc *localcfg.Config, key string, limit int64) (o *storage.Object, data []byte, err error) {
	bucket := "fugaro-runs-" + lc.GCPProject
	o, err = svc.Objects.Get(bucket, key).Context(ctx).Do()
	var ae *googleapi.Error
	if errors.As(err, &ae) && ae.Code == 404 {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if o.Size > uint64(limit) {
		return nil, nil, fmt.Errorf("it is over %d KiB", limit>>10)
	}
	resp, err := svc.Objects.Get(bucket, key).Generation(o.Generation).Context(ctx).Download()
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	return o, data, err
}

// renamedRefusal is why repo settings with an old name are refused, "" when
// that is not the problem: another release or a rollback is not the way out.
func renamedRefusal(data []byte, ps []config.Problem) string {
	both := new(config.OldNameError)
	if _, _, err := renamedReposSettings(data); errors.As(err, &both) && both.Both {
		return both.Error()
	}
	renamed := slices.DeleteFunc(slices.Clone(ps), func(p config.Problem) bool { return p.Code != config.CodeRenamedKey })
	if len(renamed) == 0 {
		return ""
	}
	return pluginwire.Printable(layerProblemsText(renamed))
}

func legacyReposFile(repos string) string {
	return strings.TrimSuffix(repos, ".repos.yaml") + legacyReposFileSuffix
}

// currentProject is currentRepos for the published project config.
func currentProject(data []byte) []byte {
	if config.ReadsOldNames() {
		data, _, _ = renamedProjectConfig(data)
	}
	return data
}
