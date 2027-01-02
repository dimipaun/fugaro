package cli

//fugaro:labels unplaced

// Nothing Fugaro shows calls a workflow's template or a job's shape a profile
// (docs/rename-profile, plan task N1). The word named both, so a person could
// not tell which one a message or a document meant.
//
// What is scanned is what a reader meets: Go strings outside tests, schemas,
// skills, current documents and the console's own source. Comments, Go names
// and test files are not, and neither is history: a spec folder, the release
// notes, docs/gcp-live-checklist.md.

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var profileWordRE = regexp.MustCompile(`(?i)profile`)

// profileSource is one kind of text the scan reads. A root is a file, a glob or
// a folder read to its leaves; exts empty is every text file.
type profileSource struct {
	kind  string
	roots []string
	exts  []string
}

var profileSources = []profileSource{
	{"Go string", []string{"cmd", "deploy", "ee", "images", "internal"}, []string{".go"}},
	{"schema", []string{"schemas"}, []string{".json"}},
	{"skill", []string{"plugin/skills"}, nil},
	{"document", []string{
		"README.md", "SECURITY.md", "CLAUDE.md", ".claude/rules",
		"docs/*.md", "docs/how-to", "docs/design",
		"website/content", "website/src/pages", "website/data/compatibility.yaml",
	}, nil},
	{"console label", []string{"console/src"}, []string{".ts", ".html"}},
}

// Why a phrase may say profile.
const (
	profileCloudName = "a kept cloud name (R6): renaming it would recreate a cloud resource"
	profileWireName  = "a kept wire name (R6): another binary or a stored hash reads it"
	profileGoName    = "a kept Go name (R6), or a test or file named for one"
	profileRefusal   = "the old key, command or flag, named to refuse it or to rename it"
	profileHistory   = "history that names a retired key"
	profileUnrelated = "another thing's own word: a shell, a user or a seccomp profile"
)

// keptProfile lets phrases say profile in one file. A phrase is matched as
// written, white space aside; in a Go file it is matched against the literal's
// source, and a phrase in double quotes only against a literal that is all of it.
type keptProfile struct {
	file    string
	why     string
	phrases []string
}

var keptProfiles = []keptProfile{
	{"internal/backend/gcp/names.go", profileCloudName, []string{`"fugaro_profile"`, `"profile\x00"`}},
	{"internal/cli/init_stages.go", profileCloudName, []string{`"profile_job_invoker"`}},
	{"internal/identitywire/runscope.go", profileCloudName, []string{`"fugaro-profile-job"`}},
	{"internal/infra/installation.go", profileCloudName, []string{`"module.profile_job["`, `(module.profile_job)`}},
	{"internal/infra/jobsurvivors.go", profileCloudName, []string{`|profile_job)\["`, `json:"profile"`}},
	{"internal/infra/retirejobs.go", profileCloudName, []string{`"profile_job"`}},
	{"internal/infra/tf/cover.go", profileCloudName, []string{`"fugaro-profile-job"`}},
	{"internal/infra/tfvars.go", profileCloudName, []string{`json:"profile_jobs,omitempty"`, `json:"profile"`, `"profile"`, `"profile_jobs"`}},
	{"internal/infra/profilejobs.go", profileCloudName, []string{`json:"profile"`}},
	{"SECURITY.md", profileCloudName, []string{"`fugaro-profile-job`"}},
	{"website/content/security.md", profileCloudName, []string{"`fugaro-profile-job`"}},
	{".claude/rules/credentials-service.md", profileCloudName, []string{"`modules/profilejob`"}},
	{".claude/rules/terraform.md", profileCloudName, []string{"`profilejob`"}},

	{"internal/cli/doctor_render.go", profileWireName, []string{`"profile-account-covered"`, `"profile-account"`}},
	{"internal/config/config.go", profileWireName, []string{`json:"Profile"`, `json:"job_profile,omitempty"`}},
	{"internal/credsvc/review.go", profileWireName, []string{`"profile"`}},
	{"internal/identitywire/launch.go", profileWireName, []string{`json:"profile"`}},
	{"internal/identitywire/wire.go", profileWireName, []string{`json:"profile_job,omitempty"`}},
	{"console/src/shared/schema.ts", profileWireName, []string{`profile: 'label',`}},

	{"internal/backend/gcp/names.go", profileGoName, []string{`"gcp.ProfileJobName:`}},
	{"docs/design/cloud-batch-launch.md", profileCloudName, []string{"`fugaro-profile-job`"}},
	{"docs/design/update-in-flight.md", profileGoName, []string{
		"`internal/cli/update_profile_keys.go`", "`internal/cli/update_profile_keys_test.go`",
		"`TestUpdateConvergesFrom052Profiles`", "`modules/profilejob`", "`carryKeptProfileJobs`",
		"`infra.ProfileJobAxis`", "`infra.LiveProfileJobs`", "`infra.ProfileJobAddress`", "`infra.ProfileJobsKey`",
		"`TestUpdateRetiresAProfileJobTheConfigStoppedDeclaring`", "`TestUpdateKeepsAProfileJobARunIsInFlightOn`",
		"`TestUpdateRetiresAnOrphanedProfileJob`", "`TestUpdateKeepsAProfileJobWhoseEntryThePolicyStoppedNaming`",
		"`TestProfileJobRetirementsNameThePairTheDocumentDropped`", "`internal/infra/profilejobs_test.go`",
	}},

	{"internal/cli/config_init.go", profileRefusal, []string{`"unknown flag: --profile"`, `"--profile is now --template: pass --template <name>"`}},
	{"internal/cli/project_repos_set.go", profileRefusal, []string{`"unknown flag: --job-profile"`, `"--job-profile is now --job-shape: pass --job-shape <name>"`}},
	{"internal/cli/report_exempt.go", profileRefusal, []string{`"project profile"`}},
	{"internal/cli/retired.go", profileRefusal, []string{`"profile"`, `"fugaro project profile is now fugaro project job-shape"`}},
	{"internal/cli/root.go", profileRefusal, []string{`"project profile"`}},
	{"internal/cli/update_rename_profiles.go", profileRefusal, []string{`"renamed profiles to job_shapes"`, `"renamed profiles to templates"`, `"project config still says profiles"`}},
	{"internal/config/retired.go", profileRefusal, []string{`"profile"`, `"profiles"`, `"default_profile"`, `"job_profile"`}},
	{"internal/localcfg/configfile.go", profileRefusal, []string{`"profiles"`, `"profiles is now job_shapes: run fugaro update"`}},
	{"internal/projectpolicy/migrate.go", profileRefusal, []string{`"profiles"`, `holds both profiles and job_shapes`, `the version-15 node's profiles field`, `", and profiles is now job_shapes"`}},
	{"internal/projectpolicy/policy.go", profileRefusal, []string{`"profiles"`, `profiles is now job_shapes: rename the key`}},
	{"docs/repo-settings.md", profileRefusal, []string{
		"The names before 0.53.0 (`profile`, `profiles`, `default_profile`) are refused",
		"a version 16 node that still says `profiles` is refused by name",
	}},

	{"docs/release.md", profileHistory, []string{"where the node said `profiles`"}},
	{"docs/repo-settings.md", profileHistory, []string{
		"Version 16 renames the node's `profiles` to `job_shapes`",
		"`profiles.<p>.claude_accounts` and the `accounts` block",
		"from before that release decodes a `profiles` block",
	}},

	{"internal/backend/docker/docker.go", profileUnrelated, []string{`"writing the seccomp profile: %w"`}},
	{"internal/cli/adcpath.go", profileUnrelated, []string{`"USERPROFILE"`}},
	{"internal/localcfg/platformdirs.go", profileUnrelated, []string{`"USERPROFILE"`}},
	{"docs/project-claude-accounts.md", profileUnrelated, []string{"wants a separate profile)"}},
	{"website/content/cli-reference.md", profileUnrelated, []string{"your powershell profile"}},
}

// profileUnit is one text the word is looked for in: its fields joined by one
// space, and the line each of its bytes is on.
type profileUnit struct {
	text  string
	lines []int
}

func newProfileUnit(text string, line int) profileUnit {
	var b strings.Builder
	var lines []int
	for l := range strings.SplitSeq(text, "\n") {
		for _, field := range strings.Fields(l) {
			if b.Len() > 0 {
				field = " " + field
			}
			b.WriteString(field)
			for range len(field) {
				lines = append(lines, line)
			}
		}
		line++
	}
	return profileUnit{b.String(), lines}
}

// profileUnits is the texts of one file the word is looked for in.
func profileUnits(kind, path string, data []byte) ([]profileUnit, error) {
	var units []profileUnit
	switch kind {
	case "Go string":
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, data, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				units = append(units, newProfileUnit(lit.Value, fset.Position(lit.Pos()).Line))
			}
			return true
		})
		return units, nil
	case "console label":
		// A comment that starts its line is dropped, to its end. One after code
		// is read: a false alarm there is cheaper than a parser.
		n, inComment := 0, false
		for line := range strings.Lines(string(data)) {
			n++
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "/*") || strings.HasPrefix(line, "{/*") {
				inComment = true
			}
			if inComment {
				_, after, closed := strings.Cut(line, "*/")
				if !closed {
					continue
				}
				inComment, line = false, after
			}
			if !strings.HasPrefix(line, "//") {
				units = append(units, newProfileUnit(line, n))
			}
		}
		return units, nil
	}
	return []profileUnit{newProfileUnit(string(data), 1)}, nil
}

// profileFiles is the files of one root, relative to the checkout.
func profileFiles(checkout, root string, exts []string) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(checkout, filepath.FromSlash(root)))
	if err != nil {
		return nil, err
	}
	var files []string
	for _, p := range paths {
		err := filepath.WalkDir(p, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(checkout, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if censusOutput(rel) || d.Name() == "testdata" {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || censusOutput(rel) || strings.HasSuffix(rel, "_test.go") ||
				rel == "docs/gcp-live-checklist.md" || (len(exts) > 0 && !slices.Contains(exts, filepath.Ext(rel))) {
				return nil
			}
			files = append(files, rel)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	// A root that is gone or empty would shorten the scan in silence.
	if len(files) == 0 {
		return nil, fmt.Errorf("%s holds no file to scan", root)
	}
	return files, nil
}

// profileSpecFolders are the spec folders with the word in their names, which a
// link to one has to write.
func profileSpecFolders(checkout string) ([]string, error) {
	dirs, err := os.ReadDir(filepath.Join(checkout, "docs"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, d := range dirs {
		if d.IsDir() && profileWordRE.MatchString(d.Name()) {
			names = append(names, d.Name())
		}
	}
	return names, nil
}

// profileScan is every place a source says profile outside kept, and every
// entry of kept that excuses nothing.
func profileScan(checkout string, sources []profileSource, kept []keptProfile) (problems []string, err error) {
	folders, err := profileSpecFolders(checkout)
	if err != nil {
		return nil, err
	}
	allowed := map[string][]string{}
	used := map[string]bool{}
	for _, k := range kept {
		allowed[k.file] = append(allowed[k.file], k.phrases...)
	}
	for _, src := range sources {
		for _, root := range src.roots {
			files, err := profileFiles(checkout, root, src.exts)
			if err != nil {
				return nil, err
			}
			for _, rel := range files {
				data, err := os.ReadFile(filepath.Join(checkout, filepath.FromSlash(rel)))
				if err != nil {
					return nil, err
				}
				if bytes.IndexByte(data, 0) >= 0 || !profileWordRE.Match(data) {
					continue
				}
				units, err := profileUnits(src.kind, rel, data)
				if err != nil {
					return nil, err
				}
				for _, unit := range units {
					rest := []byte(unit.text)
					for _, phrase := range append(slices.Clone(folders), allowed[rel]...) {
						if src.kind == "Go string" && strings.HasPrefix(phrase, `"`) && strings.HasSuffix(phrase, `"`) && phrase != unit.text {
							continue
						}
						for at := 0; ; {
							i := strings.Index(unit.text[at:], phrase)
							if i < 0 {
								break
							}
							used[rel+"\x00"+phrase] = true
							at += i + len(phrase)
							copy(rest[at-len(phrase):at], strings.Repeat(" ", len(phrase)))
						}
					}
					for _, m := range profileWordRE.FindAllIndex(rest, -1) {
						around := unit.text[max(0, m[0]-50):min(len(unit.text), m[1]+50)]
						problems = append(problems, fmt.Sprintf("%s:%d: a %s says profile: %q", rel, unit.lines[m[0]], src.kind, around))
					}
				}
			}
		}
	}
	for _, k := range kept {
		for _, phrase := range k.phrases {
			if !used[k.file+"\x00"+phrase] || !profileWordRE.MatchString(phrase) || k.why == "" {
				problems = append(problems, fmt.Sprintf("%s: keptProfiles excuses %q, which is not there: delete the phrase", k.file, phrase))
			}
		}
	}
	return problems, nil
}

func TestDocsNothingIsCalledAProfile(t *testing.T) {
	problems, err := profileScan(censusRoot, profileSources, keptProfiles)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Errorf("%s", p)
	}
	if len(problems) > 0 {
		t.Log("say template for a workflow's defaults and job shape for a job's CPU and memory; a kept name goes in keptProfiles with its reason")
	}
}

// profileTree is a checkout in miniature: one clean file for each root the scan
// reads. It answers each root's file.
func profileTree(t *testing.T) (checkout string, files map[string]string) {
	t.Helper()
	checkout, files = t.TempDir(), map[string]string{}
	for _, src := range profileSources {
		for _, root := range src.roots {
			rel := strings.ReplaceAll(root, "*", "page")
			if filepath.Ext(rel) == "" {
				rel += "/sub/page" + append(slices.Clone(src.exts), ".md")[0]
			}
			files[root] = rel
			writeProfileFile(t, checkout, rel, "clean", "clean")
		}
	}
	return checkout, files
}

// writeProfileFile writes a file that says shown where a reader meets it and
// hidden in a comment, where its kind has comments the scan leaves out.
func writeProfileFile(t *testing.T, checkout, rel, shown, hidden string) {
	t.Helper()
	body := "A line about\n" + shown + "\n"
	switch filepath.Ext(rel) {
	case ".go":
		body = fmt.Sprintf("package p\n\n// %s\nvar s = %q\n", hidden, shown)
	case ".ts":
		body = fmt.Sprintf("/**\n * %s\n */\n// %s\nconst label = '%s'\n", hidden, hidden, shown)
	}
	path := filepath.Join(checkout, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// profileLine is the line writeProfileFile puts shown on.
func profileLine(rel string) int {
	switch filepath.Ext(rel) {
	case ".go":
		return 4
	case ".ts":
		return 5
	}
	return 2
}

func TestDocsNoProfileScanCanFail(t *testing.T) {
	scan := func(t *testing.T, checkout string, kept ...keptProfile) []string {
		t.Helper()
		problems, err := profileScan(checkout, profileSources, kept)
		if err != nil {
			t.Fatal(err)
		}
		return problems
	}
	for _, src := range profileSources {
		for _, root := range src.roots {
			t.Run("planted in "+root, func(t *testing.T) {
				checkout, files := profileTree(t)
				if got := scan(t, checkout); len(got) != 0 {
					t.Fatalf("a clean checkout is reported: %q", got)
				}
				writeProfileFile(t, checkout, files[root], "runs on the Profile job", "clean")
				if got := scan(t, checkout); len(got) != 1 || !strings.HasPrefix(got[0], fmt.Sprintf("%s:%d: a %s", files[root], profileLine(files[root]), src.kind)) {
					t.Errorf("a planted line is reported as %q, want %s once", got, files[root])
				}
			})
			t.Run("nothing at "+root, func(t *testing.T) {
				checkout, files := profileTree(t)
				if err := os.Remove(filepath.Join(checkout, files[root])); err != nil {
					t.Fatal(err)
				}
				if _, err := profileScan(checkout, profileSources, nil); err == nil {
					t.Error("a root with no file passes: the scan would shorten in silence")
				}
			})
		}
	}

	t.Run("comments, tests and history are not read", func(t *testing.T) {
		checkout, files := profileTree(t)
		writeProfileFile(t, checkout, files["internal"], "clean", "the profile")
		writeProfileFile(t, checkout, files["console/src"], "clean", "the profile")
		for _, rel := range []string{"internal/a_test.go", "docs/gcp-live-checklist.md", "docs/releases/v1.md", "docs/old-profile/spec.md"} {
			writeProfileFile(t, checkout, rel, "the profile", "clean")
		}
		writeProfileFile(t, checkout, "docs/page.md", "see docs/old-profile", "")
		if got := scan(t, checkout); len(got) != 0 {
			t.Errorf("reported: %q", got)
		}
	})

	t.Run("a phrase excuses itself alone, in its own file", func(t *testing.T) {
		checkout, files := profileTree(t)
		kept := keptProfile{files["internal"], profileRefusal, []string{`"profile"`}}
		writeProfileFile(t, checkout, files["internal"], "profile", "")
		if got := scan(t, checkout, kept); len(got) != 0 {
			t.Errorf("the kept phrase is reported: %q", got)
		}
		writeProfileFile(t, checkout, files["cmd"], "profile", "")
		if got := scan(t, checkout, kept); len(got) != 1 || !strings.HasPrefix(got[0], files["cmd"]) {
			t.Errorf("the phrase in another file is reported as %q, want %s once", got, files["cmd"])
		}
		writeProfileFile(t, checkout, files["cmd"], "clean", "")
		writeProfileFile(t, checkout, files["internal"], "the profile", "")
		if got := scan(t, checkout, kept); len(got) != 2 {
			t.Errorf("a longer literal is reported as %q, want the line and the stale phrase", got)
		}
		body := "package p\n\nvar s = `say \"profile\" here`\n"
		if err := os.WriteFile(filepath.Join(checkout, files["internal"]), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := scan(t, checkout, kept); len(got) != 2 {
			t.Errorf("a backtick literal that holds the phrase is reported as %q, want the line and the stale phrase", got)
		}
	})

	t.Run("a starred line of a template literal is read", func(t *testing.T) {
		checkout, files := profileTree(t)
		rel := files["console/src"]
		body := "/* the profile\n   the profile */\nconst label = `\n* the profile`\n"
		if err := os.WriteFile(filepath.Join(checkout, rel), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := scan(t, checkout); len(got) != 1 || !strings.HasPrefix(got[0], rel+":4: ") {
			t.Errorf("reported %q, want %s:4 once", got, rel)
		}
	})
}
