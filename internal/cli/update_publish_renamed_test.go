package cli

//fugaro:labels sharedcfg,config,update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/versionstamp"
)

const twoJobShapes = "  standard: { cpu: 2, memory: 4Gi }\n  large: { cpu: 4, memory: 16Gi }\n"

// rename052Settings states no provider: a machine with no settings file reads
// none from it, and that stops an update whatever the key names are.
var rename052Settings = strings.Replace(testProjectLayer, "  git: { provider: github }\n", "", 1)

var layerGenerationLine = regexp.MustCompile(`(?m)^layer_generation:.*\n`)

// rename052Rig is an installation as 0.52.0 leaves it: templates in the repo
// settings, two job shapes, a version 15 node, and every document and copy on
// the old names, in a bucket that keeps generations.
type rename052Rig struct {
	*convergeRig
	b     *blobx.Bucket
	repos string // the published repo settings
}

func new052Rig(t *testing.T) *rename052Rig {
	t.Helper()
	node := currentNode()
	node["version"] = 15
	node["profiles"] = map[string]any{
		"standard": map[string]any{"cpu": 2, "memory": "4Gi"},
		"large":    map[string]any{"cpu": 4, "memory": "16Gi"},
	}
	r := newConvergeRig(t, node)
	name := "fugaro-runs-" + initProject
	b := r.gcs.Bucket(t, name)
	for key, data := range records {
		r.gcs.Put(name, key, []byte(data))
	}
	oldShared, oldRec := sharedBucketOpener, openRecordBucket
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return r.gcs.Bucket(t, name), nil }
	openRecordBucket = sharedBucketOpener
	t.Cleanup(func() { sharedBucketOpener, openRecordBucket = oldShared, oldRec })
	p := &rename052Rig{convergeRig: r, b: b, repos: toOldRepos.Replace(rename052Settings)}

	// A published config names a real database: its requests go to the fake.
	base, err := url.Parse(r.db.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })
	cfg := installationConfigPath()
	setConfigJoined(t, cfg, func(s string) string {
		return strings.Replace(s, "rtdb_url: "+r.db.URL, "rtdb_url: https://"+initProject+"-default-rtdb.firebaseio.com, token_signer: fugaro-token-signer@"+initProject+".iam.gserviceaccount.com", 1) + "job_shapes:\n" + twoJobShapes
	})
	lc := updatedConfig(t)
	// As an earlier update recorded the checkout.
	app := lc.Repos["acme/app"]
	app.BaseBranch, app.Workflows = "main", []string{"api", "app"}
	lc.Repos["acme/app"] = app
	host, err := infra.RegistryHost(lc)
	if err != nil {
		t.Fatal(err)
	}
	lc.RegistryHost, lc.Build.ServiceAccount = host, ""
	published := string(projectDocOf(t, lc))
	if err := checkProjectDocument([]byte(published), SharedAnchor{Name: initProjectName, GCPProject: initProject, Bucket: name}); err != nil {
		t.Fatalf("the fixture's project config: %v\n%s", err, published)
	}
	whole, err := lc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	setConfigJoined(t, cfg, func(string) string { return string(whole) })
	doc := toOldShapes(published)
	pg, lg := p.put(t, infra.ProjectConfigObject, doc), p.put(t, config.ReposKey, p.repos)
	for _, slug := range p.slugs(t) {
		p.put(t, config.ReposCopyKey(slug), p.repos)
	}
	if err := os.WriteFile(localLayerPath(t), []byte(p.repos), 0o600); err != nil {
		t.Fatal(err)
	}
	setConfigJoined(t, cfg, func(s string) string {
		return toOldShapes(s) + "project_config_generation: \"" + itoa64(pg) + "\"\nlayer_generation: \"" + itoa64(lg) + "\"\n"
	})
	return p
}

func toOldShapes(s string) string { return strings.Replace(s, "job_shapes:", "profiles:", 1) }

// put replaces or creates an object and is its new generation.
func (p *rename052Rig) put(t *testing.T, key, text string) int64 { return putObject(t, p.b, key, text) }

func putObject(t *testing.T, b *blobx.Bucket, key, text string) int64 {
	t.Helper()
	ctx := context.Background()
	_, gen, err := b.ReadMaxStrict(ctx, key, projectConfigMaxBytes)
	if errors.Is(err, blobx.ErrNotExist) {
		gen, err = b.Create(ctx, key, []byte(text), "application/yaml")
	} else if err == nil {
		gen, err = b.ReplaceIfType(ctx, key, []byte(text), "application/yaml", gen, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return gen
}

func (p *rename052Rig) slugs(t *testing.T) []string {
	t.Helper()
	return []string{mustSlug("github", "acme/app"), mustSlug("bitbucket", "acme/sandbox")}
}

// settingsGenerations maps every settings document and copy in b to its generation,
// and fails for one that has an old name.
func settingsGenerations(t *testing.T, b *blobx.Bucket, copies []string) map[string]int64 {
	t.Helper()
	keys := []string{infra.ProjectConfigObject, config.ReposKey}
	for _, slug := range copies {
		keys = append(keys, config.ReposCopyKey(slug))
	}
	out := map[string]int64{}
	for _, key := range keys {
		data, gen, err := b.ReadMaxStrict(context.Background(), key, projectConfigMaxBytes)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "profiles:") || strings.HasPrefix(line, "default_profile:") {
				t.Errorf("%s still has an old name:\n%s", key, data)
			}
		}
		out[key] = gen
	}
	for _, key := range append([]string{legacyReposKey}, legacyCopies(copies)...) {
		if _, _, err := b.ReadMaxStrict(context.Background(), key, projectConfigMaxBytes); !errors.Is(err, blobx.ErrNotExist) {
			t.Errorf("%s is still there (%v)", key, err)
		}
	}
	return out
}

func legacyCopies(slugs []string) (keys []string) {
	for _, s := range slugs {
		keys = append(keys, legacyReposCopyKey(s))
	}
	return keys
}

// TestUpdateConvergesFrom052Profiles: one update takes an installation of
// 0.52.0 to the new names, whichever side is still on the old ones, and a
// second one writes nothing.
func TestUpdateConvergesFrom052Profiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		with func(*testing.T, *rename052Rig)
		// command and memory are what the published documents then say.
		command, memory string
	}{
		{name: "both sides old", with: func(*testing.T, *rename052Rig) {}},
		{name: "bucket old, this machine new", with: func(t *testing.T, p *rename052Rig) {
			setConfigJoined(t, installationConfigPath(), func(s string) string { return strings.Replace(s, "\nprofiles:", "\njob_shapes:", 1) })
			writeFileText(t, localLayerPath(t), rename052Settings)
		}},
		{name: "bucket new, this machine old", with: func(t *testing.T, p *rename052Rig) {
			// Another machine's update published, so this one's base is old too.
			data, _, _ := p.b.ReadMaxStrict(t.Context(), infra.ProjectConfigObject, projectConfigMaxBytes)
			p.put(t, infra.ProjectConfigObject, strings.Replace(string(data), "profiles:", "job_shapes:", 1))
			p.put(t, config.ReposKey, rename052Settings)
		}},
		{name: "a teammate published on the old names since", command: "sh test2.sh", memory: "12Gi", with: func(t *testing.T, p *rename052Rig) {
			data, _, _ := p.b.ReadMaxStrict(t.Context(), infra.ProjectConfigObject, projectConfigMaxBytes)
			p.put(t, infra.ProjectConfigObject, strings.Replace(string(data), "16Gi", "12Gi", 1))
			p.put(t, config.ReposKey, strings.Replace(p.repos, "sh test.sh", "sh test2.sh", 1))
			// The shapes' own publish wrote the policy too.
			node := p.db.Value(projectpolicy.PathShared()).(map[string]any)
			node["profiles"].(map[string]any)["large"] = map[string]any{"cpu": 4, "memory": "12Gi"}
			p.db.Set(projectpolicy.PathShared(), node)
		}},
		{name: "no repo settings on this machine", with: func(t *testing.T, p *rename052Rig) {
			if err := os.Remove(localLayerPath(t)); err != nil {
				t.Fatal(err)
			}
			setConfigJoined(t, installationConfigPath(), func(s string) string {
				return layerGenerationLine.ReplaceAllString(s, "")
			})
		}},
		{name: "the names from before 0.45", with: func(t *testing.T, p *rename052Rig) {
			for _, slug := range p.slugs(t) {
				p.put(t, legacyReposCopyKey(slug), p.repos)
				if err := p.b.Delete(t.Context(), config.ReposCopyKey(slug)); err != nil {
					t.Fatal(err)
				}
			}
			lg := p.put(t, legacyReposKey, p.repos)
			if err := p.b.Delete(t.Context(), config.ReposKey); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(localLayerPath(t), legacyPath(t)); err != nil {
				t.Fatal(err)
			}
			setConfigJoined(t, installationConfigPath(), func(s string) string {
				return layerGenerationLine.ReplaceAllString(s, "layer_generation: \""+itoa64(lg)+"\"\n")
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := new052Rig(t)
			tc.with(t, p)
			out := convergeOn(t, p.convergeRig, nil)
			first := settingsGenerations(t, p.b, p.slugs(t))
			command, memory := tc.command, tc.memory
			if command == "" {
				command, memory = "sh test.sh", "16Gi"
			}
			read := func(key string) string {
				data, _, _ := p.b.ReadMaxStrict(t.Context(), key, projectConfigMaxBytes)
				return string(data)
			}
			repos := read(config.ReposKey)
			if !strings.Contains(repos, "\ntemplates:") || !strings.Contains(repos, "default_template: svc") || !strings.Contains(repos, command) {
				t.Errorf("the published repo settings lost something:\n%s", repos)
			}
			for _, slug := range p.slugs(t) {
				if got := read(config.ReposCopyKey(slug)); got != repos {
					t.Errorf("the copy of %s is not the published settings:\n%s", slug, got)
				}
			}
			shapes := updatedConfig(t).JobShapes
			node, jobs := convergeNode(t, p.convergeRig).JobShapes, installationProfileJobs(t, p.convergeRig)
			for name, want := range map[string]string{"standard": "4Gi", "large": memory} {
				if _, ok := jobs[gcp.ProfileJobName(name, config.DefaultCatalogEntry)]; !ok {
					t.Errorf("no job is deployed for %s: %v", name, jobs)
				}
				if shapes[name].Memory != want || node[name].Memory != want || !strings.Contains(read(infra.ProjectConfigObject), want) {
					t.Errorf("%s: this machine %q, the policy %q, want %q\n%s", name, shapes[name].Memory, node[name].Memory, want, out)
				}
			}
			if v := convergeNode(t, p.convergeRig).Version; v != projectpolicy.Version {
				t.Errorf("the policy is version %d", v)
			}

			cfg, local := string(readJoined(t, installationConfigPath())), readWhole(t, localLayerPath(t))
			if out, errOut, err := executeStdin(t, "", "update"); err != nil {
				t.Fatalf("the second update: %v\n%s%s", err, out, errOut)
			}
			for key, gen := range settingsGenerations(t, p.b, p.slugs(t)) {
				if gen != first[key] {
					t.Errorf("the second update wrote %s again", key)
				}
			}
			if string(readJoined(t, installationConfigPath())) != cfg || readWhole(t, localLayerPath(t)) != local {
				t.Error("the second update wrote a file of this machine")
			}
		})
	}
}

func writeFileText(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// unpublished edits this machine's repo settings with no publish.
func unpublished(t *testing.T, old, now string) string {
	t.Helper()
	text := strings.Replace(readWhole(t, localLayerPath(t)), old, now, 1)
	writeFileText(t, localLayerPath(t), text)
	return text
}

// TestPublishOverAnOldBucketCopy: what a publish compares is the bucket's own
// bytes, so documents that differ by the key names alone are written.
func TestPublishOverAnOldBucketCopy(t *testing.T) {
	p := newPinRig(t)
	p.oldBucket(t)
	setConfigJoined(t, p.cfg, func(s string) string { return s + strings.Replace(oldJobShapesBlock, "profiles:", "job_shapes:", 1) })
	p.update(t)
	settingsGenerations(t, p.bucket, nil)
	if got := p.object(t, config.ReposKey); got != testProjectLayer {
		t.Errorf("the bucket holds\n%s", got)
	}
}

// TestPublishWithAnOldMergeBase: the base, this machine's edit and a teammate's
// all meet on the new names.
func TestPublishWithAnOldMergeBase(t *testing.T) {
	p := newPinRig(t)
	p.oldBucket(t)
	p.oldFiles(t)
	unpublished(t, "defaults:\n", "defaults:\n  rigor: { default: pro }\n")
	p.moveRepos(t, strings.Replace(toOldRepos.Replace(testProjectLayer), "sh test.sh", "sh teammate.sh", 1))
	p.update(t)
	settingsGenerations(t, p.bucket, nil)
	got := p.object(t, config.ReposKey)
	for _, want := range []string{"default: pro", "sh teammate.sh", "\ntemplates:", "default_template: svc"} {
		if !strings.Contains(got, want) {
			t.Errorf("the published settings lost %q:\n%s", want, got)
		}
	}
}

func TestRepoSettingsRenameNeedsNoExecutableFlag(t *testing.T) {
	p := newPinRig(t)
	p.oldBucket(t)
	p.oldFiles(t)
	if all := p.update(t) + updateLogs(t); strings.Contains(all, executableChangesBanner) {
		t.Errorf("the rename counts as an executable change:\n%s", all)
	}
	if got := p.object(t, config.ReposKey); got != testProjectLayer {
		t.Errorf("the bucket holds\n%s", got)
	}
}

// TestRepoSettingsRenameWithACommandChangeIsRefused: the command is not
// published unasked, and what the refusal says to run then works. The bucket
// used to stay on the old names, which that command refuses with "run fugaro
// update".
func TestRepoSettingsRenameWithACommandChangeIsRefused(t *testing.T) {
	for _, teammate := range []bool{false, true} {
		t.Run("a teammate published "+map[bool]string{false: "nothing", true: "since"}[teammate], func(t *testing.T) {
			p := newPinRig(t)
			p.oldBucket(t)
			p.oldFiles(t)
			mine := unpublished(t, "build: sh build.sh", "build: sh mine.sh")
			published := testProjectLayer
			if teammate {
				published = strings.Replace(testProjectLayer, "sh test.sh", "sh teammate.sh", 1)
				p.moveRepos(t, toOldRepos.Replace(published))
			}
			out, errOut, err := executeStdin(t, "", "update")
			if err == nil || !strings.Contains(err.Error(), "config publish --executable-changes") || len([]rune(err.Error())) > 140 {
				t.Fatalf("update = %v\n%s%s", err, out, errOut)
			}
			if !strings.Contains(out+errOut, "published the new key names in the repo settings, and nothing else") {
				t.Errorf("the update does not say what it published:\n%s%s", out, errOut)
			}
			if got := p.object(t, config.ReposKey); got != published {
				t.Errorf("the bucket holds more than the rename:\n%s", lineDiff(published, got))
			}
			if got := readWhole(t, localLayerPath(t)); got != toNewRepos.Replace(mine) {
				t.Errorf("this machine's change is gone:\n%s", got)
			}

			if err := p.configPublish(t, false); !errors.Is(err, errExecutableRefused) {
				t.Errorf("config publish = %v, want the gate's refusal", err)
			}
			if err := p.configPublish(t, true); err != nil {
				t.Fatalf("config publish --executable-changes: %v", err)
			}
			want := "build: sh mine.sh, test: sh test.sh"
			if teammate {
				want = "build: sh mine.sh, test: sh teammate.sh"
			}
			if got := p.object(t, config.ReposKey); !strings.Contains(got, want) {
				t.Errorf("the bucket does not hold %q:\n%s", want, got)
			}
			p.update(t)
		})
	}
}

// configPublish is what the command does with this machine's settings file: it
// opens its bucket through the backend, which has no generations here.
func (p *pinRig) configPublish(t *testing.T, executable bool) error {
	t.Helper()
	lc, err := localcfg.Load(p.cfg)
	if err != nil {
		t.Fatal(err)
	}
	path, _, l, err := localLayer(lc)
	if err != nil {
		t.Fatal(err)
	}
	_, err = publishRepos(t.Context(), io.Discard, p.bucket, l, executable, nil, layerRecord{path: p.cfg, lc: lc, file: path}, nil)
	return err
}

// TestRenameLeavesATeammatesPublishSinceThePin: the rename is written over the
// generation the update pinned, or it would undo what was published since.
func TestRenameLeavesATeammatesPublishSinceThePin(t *testing.T) {
	p := newPinRig(t)
	p.oldBucket(t)
	p.oldFiles(t)
	unpublished(t, "build: sh build.sh", "build: sh mine.sh")
	theirs := strings.Replace(toOldRepos.Replace(testProjectLayer), "defaults:\n", "defaults:\n  rigor: { default: poc }\n", 1)
	open, moved := openRecordBucket, false
	t.Cleanup(func() { openRecordBucket = open })
	openRecordBucket = func(ctx context.Context, url string) (*blobx.Bucket, error) {
		if !moved {
			moved = true
			p.moveRepos(t, theirs)
		}
		return open(ctx, url)
	}
	out, errOut, err := executeStdin(t, "", "update")
	all := out + errOut + updateLogs(t)
	if !strings.Contains(all, "config pinned: layer generation "+strconv.FormatInt(p.layerGen, 10)+",") || !moved {
		t.Fatalf("the teammate did not publish after the pin:\n%s", all)
	}
	if err == nil || !strings.HasPrefix(err.Error(), "nothing was published: review the executable changes") {
		t.Errorf("update = %v", err)
	}
	if got := p.object(t, config.ReposKey); got != theirs {
		t.Errorf("the teammate's publish was lost:\n%s", lineDiff(theirs, got))
	}
	if strings.Contains(all, "published the new key names") || !strings.Contains(all, "keep their old key names") {
		t.Errorf("the update does not say the names stay:\n%s", all)
	}
}

// TestUpdateWritesCopiesLeftOnOldNames: an update stopped between the publish
// and its fan-out leaves the copies the daily image check reads behind.
func TestUpdateWritesCopiesLeftOnOldNames(t *testing.T) {
	p := newPinRig(t)
	key := config.ReposCopyKey(mustSlug("bitbucket", "acme/sandbox"))
	putObject(t, p.bucket, key, toOldRepos.Replace(testProjectLayer))
	t.Run("not from an agent's session", func(t *testing.T) {
		t.Setenv("CLAUDECODE", "1")
		p.update(t)
		if got := p.object(t, key); got != toOldRepos.Replace(testProjectLayer) {
			t.Errorf("the agent's update wrote the copy:\n%s", got)
		}
	})
	p.update(t)
	if got := p.object(t, key); got != testProjectLayer {
		t.Errorf("the copy holds\n%s", got)
	}
}

// TestEnginesMoveReadsAnOldPublishedConfig: the move reads the document on its
// old names, and names one it cannot read rather than going on as if the
// project had published none.
func TestEnginesMoveReadsAnOldPublishedConfig(t *testing.T) {
	published := func(t *testing.T, extra string) (*localcfg.Config, string, string) {
		p := newPinRig(t)
		p.moveProject(t, []byte(string(p.projectBytes)+extra))
		lc, err := localcfg.Load(p.cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer config.ReadOldNames()()
		return (&enginesMoveStage{e: &initEngine{lc: lc, r: &initRun{}}}).publishedProject(t.Context())
	}
	t.Run("old names", func(t *testing.T) {
		pub, note, invalid := published(t, oldJobShapesBlock)
		if pub == nil || pub.JobShapes["standard"].Memory != "4Gi" || note != "" || invalid != "" {
			t.Errorf("publishedProject = %v, %q, %q", pub, note, invalid)
		}
	})
	t.Run("invalid", func(t *testing.T) {
		pub, note, invalid := published(t, "job_shapes: 3\n")
		if pub != nil || note != "" || !strings.Contains(invalid, "is invalid; fugaro config rollback") {
			t.Errorf("publishedProject = %v, %q, %q, want why", pub, note, invalid)
		}
	})
	t.Run("the update says so where no engine moves", func(t *testing.T) {
		r := newEnginesMoveRig(t, "")
		r.reposFile(t, "  engines:\n    lost:\n      crafts:\n        coder: {model: vendor/model-x, max_output_tokens: 9000}\n")
		r.publishProject(t, "job_shapes: 3\n")
		out, errOut, _ := executeStdin(t, "aurora\n", "update")
		if !regexp.MustCompile(`(?m)^Warning: the published project config is invalid; fugaro config rollback restores a valid one$`).MatchString(out + errOut) {
			t.Errorf("the move does not name the document it cannot read:\n%s%s", out, errOut)
		}
	})
}

// TestUpdateListsRepositoriesOnOldNames: every line to change is named, not
// only the first. TestUpdateLeavesAnUnreadRepositoryAsItWas has the rest.
func TestUpdateListsRepositoriesOnOldNames(t *testing.T) {
	node := currentNode()
	node["allow_repos"] = []string{"github/" + anywhereApp, "github/" + anywhereSandbox}
	r := newAnywhereRig(t, node)
	r.forge.mu.Lock()
	r.forge.files[anywhereSandbox] = map[string]string{repofiles.YAML: strings.Replace(anywhereSandboxYAML, "web: {", "web: { job_profile: standard, profile: svc,", 1) +
		"  two: { profile: svc, commands: { build: sh build.sh, test: sh test.sh } }\n"}
	r.forge.mu.Unlock()
	currentRelease(t)
	fakeTerminal(t)
	isolateGateCredentials(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s%s", err, out, errOut)
	}
	_, todo, _ := strings.Cut(out+errOut, "To do")
	for _, want := range []string{
		"workflows.web.profile (line 5): is now template: rename it in fugaro.yaml",
		"workflows.web.job_profile (line 5): is now job_shape: rename it in fugaro.yaml",
		"workflows.two.profile (line 6): is now template: rename it in fugaro.yaml",
	} {
		if !strings.Contains(todo, anywhereSandbox+": "+want) {
			t.Errorf("the To do list does not say %q:\n%s", want, todo)
		}
	}
}

// clash is a machine and a bucket on the old names that changed the same key of
// both documents since this machine's base, and each one other key.
func (p *pinRig) clash(t *testing.T) (project, repos string) {
	t.Helper()
	p.oldBucket(t)
	p.oldFiles(t)
	setConfigJoined(t, p.cfg, func(s string) string {
		s = strings.Replace(s, oldJobShapesBlock, oldJobShapesBlock+"  mine: { cpu: 2, memory: 6Gi }\n", 1)
		return s + "max_parallel: 25\n"
	})
	unpublished(t, "defaults:\n", "defaults:\n  rigor: { default: pro }\n")
	unpublished(t, "agent: { model:", "agent: { review_rounds: 3, model:")
	project = strings.Replace(string(p.projectBytes), "max_parallel: 20", "max_parallel: 30", 1) + oldJobShapesBlock + "  theirs: { cpu: 2, memory: 7Gi }\n"
	repos = strings.NewReplacer("defaults:\n", "defaults:\n  rigor: { default: poc }\n", "sh test.sh", "sh teammate.sh").Replace(toOldRepos.Replace(testProjectLayer))
	p.moveProject(t, []byte(project))
	p.moveRepos(t, repos)
	return project, repos
}

// TestPullSettlesAClashOnTheOldNames: `update` sends a key changed here and in
// the bucket to `config pull`, which used to send old names back to `update`.
func TestPullSettlesAClashOnTheOldNames(t *testing.T) {
	for side, want := range map[string]struct{ parallel, rigor string }{
		"--ours":   {"max_parallel: 25", "default: pro"},
		"--theirs": {"max_parallel: 30", "default: poc"},
	} {
		for _, first := range []string{"update", "config pull"} {
			t.Run(first+" then "+side, func(t *testing.T) {
				p := newPinRig(t)
				project, repos := p.clash(t)
				if first == "update" {
					if _, _, err := executeStdin(t, "", "update"); err == nil || !strings.Contains(err.Error(), "run fugaro config pull") {
						t.Fatalf("update = %v, want it to name config pull", err)
					}
				}
				cfg, layer := readWhole(t, p.cfg), readWhole(t, localLayerPath(t))
				if _, _, err := executeStdin(t, "", "config", "pull"); err == nil || !strings.Contains(err.Error(), "settle with --ours or --theirs") {
					t.Fatalf("config pull = %v, want the conflict", err)
				}
				if readWhole(t, p.cfg) != cfg || readWhole(t, localLayerPath(t)) != layer {
					t.Error("a refused pull wrote a file")
				}
				if !strings.Contains(cfg, "service_account:") {
					t.Fatal("the config holds no build.service_account, which must not stop the pull")
				}

				out, errOut, err := executeStdin(t, "", "config", "pull", side)
				if err != nil {
					t.Fatalf("config pull %s: %v\n%s%s", side, err, out, errOut)
				}
				if p.object(t, infra.ProjectConfigObject) != project || p.object(t, config.ReposKey) != repos {
					t.Error("the pull published")
				}
				if now := readWhole(t, p.cfg); strings.Contains(now, "build:") {
					t.Errorf("the pull left an empty build block:\n%s", now)
				}
				if !strings.Contains(out, "dropped build.service_account") {
					t.Errorf("the pull does not name the key it dropped:\n%s", out)
				}
				p.newNames(t)
				if len(backups(t, p.cfg)) == 0 || len(backups(t, localLayerPath(t))) == 0 {
					t.Error("the pull kept no backup")
				}

				p.update(t)
				settled := settingsGenerations(t, p.bucket, nil)
				for key, values := range map[string][]string{
					infra.ProjectConfigObject: {want.parallel, "6Gi", "7Gi", "\njob_shapes:"},
					config.ReposKey:           {want.rigor, "review_rounds: 3", "sh teammate.sh", "\ntemplates:", "default_template: svc"},
				} {
					for _, v := range values {
						if got := p.object(t, key); !strings.Contains(got, v) {
							t.Errorf("%s lost %q:\n%s", key, v, got)
						}
					}
				}
				p.update(t)
				for key, gen := range settingsGenerations(t, p.bucket, nil) {
					if gen != settled[key] {
						t.Errorf("a further update wrote %s again", key)
					}
				}
			})
		}
	}
}

// TestUnrecordedSettingsOnOldNamesAreSettledByPull: with no recorded generation
// every way on that `update` names works.
func TestUnrecordedSettingsOnOldNamesAreSettledByPull(t *testing.T) {
	for _, tc := range []struct {
		name        string
		ours, clash bool // clash: the bucket sets the same key to another value
	}{
		{"the published", false, false},
		{"ours", true, false},
		{"the published over a clash", false, true},
		{"ours over a clash", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPinRig(t)
			p.oldBucket(t)
			p.oldFiles(t)
			setConfigJoined(t, p.cfg, func(s string) string {
				return strings.Replace(s, `layer_generation: "`+strconv.FormatInt(p.layerGen, 10)+"\"\n", "", 1)
			})
			unpublished(t, "defaults:\n", "defaults:\n  rigor: { default: pro }\n")
			if tc.clash {
				p.moveRepos(t, strings.Replace(toOldRepos.Replace(testProjectLayer), "defaults:\n", "defaults:\n  rigor: { default: poc }\n", 1))
			}
			if _, _, err := executeStdin(t, "", "update"); err == nil || !strings.HasSuffix(err.Error(), "fugaro config pull takes the published, with --ours it keeps yours") {
				t.Fatalf("update = %v", err)
			}
			args := []string{"config", "pull"}
			if tc.ours {
				args = append(args, "--ours")
			}
			if out, errOut, err := executeStdin(t, "", args...); err != nil {
				t.Fatalf("%v: %v\n%s%s", args, err, out, errOut)
			}
			p.update(t)
			settingsGenerations(t, p.bucket, nil)
			if got := p.object(t, config.ReposKey); strings.Contains(got, "default: pro") != tc.ours || strings.Contains(got, "default: poc") != (tc.clash && !tc.ours) {
				t.Errorf("the published settings hold:\n%s", got)
			}
		})
	}
}

// TestPullNamesAFileItCannotRename: the file with both names, and the edit.
func TestPullNamesAFileItCannotRename(t *testing.T) {
	p := newPinRig(t)
	p.clash(t)
	writeFileText(t, localLayerPath(t), readWhole(t, localLayerPath(t))+"templates: {}\n")
	cfg, layer := readWhole(t, p.cfg), readWhole(t, localLayerPath(t))
	_, _, err := executeStdin(t, "", "config", "pull", "--ours")
	if err == nil || !strings.Contains(err.Error(), localLayerPath(t)+": profiles and templates are both set: keep one") {
		t.Errorf("config pull = %v", err)
	}
	if readWhole(t, p.cfg) != cfg || readWhole(t, localLayerPath(t)) != layer {
		t.Error("the refused pull wrote a file")
	}
}

// TestAgentPullStillRefusesOldNames: the old names are the owner's to settle.
func TestAgentPullStillRefusesOldNames(t *testing.T) {
	for _, files := range []string{"old", "new"} {
		t.Run(files+" files", func(t *testing.T) {
			p := newPinRig(t)
			p.oldBucket(t)
			if files == "old" {
				p.oldFiles(t)
			}
			t.Setenv("CLAUDECODE", "1")
			cfg, layer := readWhole(t, p.cfg), readWhole(t, localLayerPath(t))
			for _, side := range []string{"--ours", "--theirs"} {
				if _, _, err := executeStdin(t, "", "config", "pull", side); err == nil || !strings.Contains(err.Error(), oldJobShapesRefusal) {
					t.Errorf("config pull %s = %v, want the refusal", side, err)
				}
			}
			if readWhole(t, p.cfg) != cfg || readWhole(t, localLayerPath(t)) != layer {
				t.Error("the refused pull wrote a file")
			}
		})
	}
}

// TestPullAsksTheFenceOnce: a stamp that cannot be read is said once, whichever
// names the config is on.
func TestPullAsksTheFenceOnce(t *testing.T) {
	for _, names := range []string{"old", "new"} {
		t.Run(names, func(t *testing.T) {
			r, db := stampGuardRig(t)
			fakeTerminal(t)
			db.DenyRead(versionstamp.Path)
			if names == "old" {
				oldConfigFile(t, r.cfg)
			}
			_, errOut, _ := executeStdin(t, "", "config", "pull", "--theirs")
			if n := strings.Count(errOut, "could not read this project's required CLI"); n != 1 {
				t.Errorf("the note was printed %d times, want once:\n%s", n, errOut)
			}
		})
	}
}

// TestPullIsFencedOnTheOldNames: the root's fence passes a config it cannot
// load, so the pull asks again once it reads the old names.
func TestPullIsFencedOnTheOldNames(t *testing.T) {
	for _, names := range []string{"old", "new"} {
		t.Run(names, func(t *testing.T) {
			r, db := stampGuardRig(t)
			fakeTerminal(t)
			stampNode(db, "9.0.0")
			if names == "old" {
				oldConfigFile(t, r.cfg)
			}
			cfg, before, seeded := readWhole(t, r.cfg), db.Value("/"), len(r.gcs.Requests())
			refuseBelowTheStamp(t, "9.0.0", "config", "pull", "--theirs")
			if readWhole(t, r.cfg) != cfg || len(backups(t, r.cfg)) != 0 {
				t.Error("a pull the fence refused wrote the config")
			}
			nothingWritten(t, r, db, before, seeded)
		})
	}
}
