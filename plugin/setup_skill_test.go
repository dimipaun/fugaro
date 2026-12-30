package plugin_test

// Tests of the setup skill's content (plan T10): the claims it must make and
// the examples it must keep true. The generic safety rules (owner commands,
// forbidden phrases, command and flag existence, sizes, headers) are the
// lint's, in skills_lint_test.go.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/cli"
	"github.com/dimipaun/fugaro/internal/config"
)

// setupFiles returns every file of the setup skill, SKILL.md first.
func setupFiles(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	paths, err := filepath.Glob(filepath.Join("skills", "setup", "reference", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	paths = append([]string{filepath.Join("skills", "setup", "SKILL.md")}, paths...)
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		files[filepath.ToSlash(p)] = string(data)
	}
	if len(files) < 3 {
		t.Fatalf("the setup skill has %d files, want SKILL.md and its reference files", len(files))
	}
	return files
}

// TestSetupSkillMentionsDoctorFirst: `fugaro doctor --json` is the first
// fugaro command the skill gives, before any validate, build or render, and
// the skill says what a missing installation means.
func TestSetupSkillMentionsDoctorFirst(t *testing.T) {
	text := setupFiles(t)["skills/setup/SKILL.md"]
	cmdRE := regexp.MustCompile("`fugaro ([a-z]+(?: [a-z]+)?)")
	first := ""
	for _, m := range cmdRE.FindAllStringSubmatch(text, -1) {
		if strings.HasPrefix(m[1], "version") || strings.HasPrefix(m[1], "config") {
			continue
		}
		first = m[1]
		break
	}
	if !strings.HasPrefix(first, "doctor") {
		t.Errorf("the first fugaro command of SKILL.md is %q, want doctor", first)
	}
	if !strings.Contains(text, "`fugaro doctor --json`") {
		t.Error("SKILL.md does not give `fugaro doctor --json`")
	}
	// Init is an owner command: named for the user in a user-runs block only.
	if !regexp.MustCompile("(?s)no installation.{0,300}```bash user-runs\nfugaro setup( --project <name>)?\n```").MatchString(text) {
		t.Error("SKILL.md does not say that no installation means the user runs setup first, in a user-runs block")
	}
}

// TestSetupSkillOpensBySayingWhichCommandItIs: this skill runs AFTER the
// wizard, and its opening line has to say so — a reader who has not run the
// first half must learn it here, in one sentence: the cloud side is already
// done, and this skill writes `fugaro.yaml` and opens the pull request.
//
// The line says "the wizard did it" and writes the word the user typed as a
// bare `setup` span, never as a command line, and the last assertion is why:
// the plugin lint (skills_lint_test.go, ownerViolation) rejects an applying
// `fugaro setup` or `fugaro update` anywhere outside a user-runs block, prose
// and "never" sentences included, so the command appears in the introduction
// only as `fugaro doctor --json` (step 1's read-only check) and the door the
// user already ran is named rather than quoted.
//
// Mutation (run, restore): delete the opening sentence -- "which command it
// is" fails; change "the wizard did it" to name the command line instead --
// "the introduction gives a fugaro command" fails.
func TestSetupSkillOpensBySayingWhichCommandItIs(t *testing.T) {
	text := setupFiles(t)["skills/setup/SKILL.md"]
	intro, _, ok := strings.Cut(text, "\nGround rules:")
	if !ok {
		t.Fatal("SKILL.md has no `Ground rules:` list: this test reads the introduction above it")
	}
	for _, want := range []string{"cloud side is already done", "wizard", "writes `fugaro.yaml`", "opens the pull request"} {
		if !strings.Contains(intro, want) {
			t.Errorf("SKILL.md's introduction never says %q: the skill runs after the wizard, and its opening line has to say which of the two commands it is", want)
		}
	}
	if m := regexp.MustCompile("`fugaro [a-z]").FindString(intro); m != "" {
		t.Errorf("SKILL.md's introduction gives a fugaro command (%q): the agent's first fugaro command is `fugaro doctor --json` in step 1, and the door the user already ran is named, not quoted, because the plugin lint refuses an applying door outside a user-runs block", m)
	}
}

// TestSetupSkillNeverApplies: `fugaro setup` and `fugaro update` appear only
// as a plan (--plan-only, --print-vars, --help) outside a user-runs block,
// never with a flag that stands in for the user's own approval, and the
// user-runs blocks name them only as the user's own step. Both doors apply —
// setup creates and update re-converges — so both are the user's to run, and
// the read-only plan the agent may run is `fugaro update --plan-only`.
func TestSetupSkillNeverApplies(t *testing.T) {
	initRE := regexp.MustCompile(`fugaro (?:setup|update)\b[^\n]*`)
	yesRE := regexp.MustCompile(`(^|\s)(--allow-delete|--forget|--allow-job-delete)(\s|$|\x60)`)
	sawPlan := false
	for name, text := range setupFiles(t) {
		inUserRuns, inFence := false, false
		for i, line := range strings.Split(text, "\n") {
			if tl := strings.TrimSpace(line); strings.HasPrefix(tl, "```") {
				inFence = !inFence
				inUserRuns = inFence && strings.Contains(tl, "user-runs")
				continue
			}
			if m := yesRE.FindString(line); m != "" && (strings.Contains(line, "fugaro setup") || strings.Contains(line, "fugaro update")) && !inUserRuns {
				t.Errorf("%s:%d: a door near %q", name, i+1, strings.TrimSpace(m))
			}
			for _, cmd := range initRE.FindAllString(line, -1) {
				planOnly := strings.Contains(cmd, "--plan-only") || strings.Contains(cmd, "--print-vars") || strings.Contains(cmd, "--help")
				// In prose a bare mention ("run `fugaro setup` first") names the
				// user's step; in a block it would be an instruction to the agent.
				if inFence && !inUserRuns && !planOnly {
					t.Errorf("%s:%d: an applying command in a block that is not user-runs: %s", name, i+1, cmd)
				}
				if strings.Contains(cmd, "--plan-only") {
					sawPlan = true
				}
			}
		}
	}
	if !sawPlan {
		t.Error("the skill never gives `fugaro update --plan-only`")
	}
}

// TestSetupSkillExamplesValidate: every fugaro.yaml example in the skill
// parses and validates with the repository's own loader, and the examples
// cover both ways of naming a workflow's image (a catalog entry through
// image_name: or needs:, and the project's map or default entry with no key)
// and pin their runtimes in a repository mise.toml. "Every workflow builds on
// the one Fugaro base" has no separate check here: config.Parse (above)
// already refuses any workflow with a non-empty base: (legacyBaseMessage,
// internal/config/validate.go), returning a nil *Config and only problems,
// which the n == 0 / "does not validate" paths already fail on.
func TestSetupSkillExamplesValidate(t *testing.T) {
	var named, plain bool
	n := 0
	for name, text := range setupFiles(t) {
		for _, ex := range yamlExamples(text) {
			n++
			c, problems := config.Parse([]byte(ex.body))
			if len(problems) > 0 {
				t.Errorf("%s:%d: example does not validate: %v", name, ex.line, problems)
				continue
			}
			mise := precedingMiseToml(text, ex.line)
			checkExample(t, fmt.Sprintf("%s:%d", name, ex.line), c, mise)
			for wfName, w := range c.Workflows {
				if w.ImageName != "" || len(w.Needs) > 0 {
					named = true
					continue
				}
				// An example that names no catalog entry relies on the
				// project's map or default entry, and its runtime comes from
				// a repository mise.toml, so it must actually have one: a
				// missing fence here is a silent "it just works" example with
				// nothing pinning its runtime.
				if mise == "" {
					t.Errorf("%s:%d: workflow %s names no image_name or needs and has no preceding ```toml mise.toml``` block: nothing names its image or pins its runtime", name, ex.line, wfName)
				} else {
					plain = true
				}
			}
		}
	}
	if n == 0 {
		t.Fatal("the setup skill has no fugaro.yaml example")
	}
	if !named {
		t.Error("no fugaro.yaml example names a catalog entry with image_name: or needs:")
	}
	if !plain {
		t.Error("no fugaro.yaml example relies on a repository mise.toml and the project's map or default entry")
	}
}

// checkExample runs the validator's repository checks (config.Check) on an
// example against a scratch checkout holding what the example refers to: the
// ./scripts its commands run and the example's mise.toml (the fenced
// ```toml mise.toml``` block immediately before this yaml example, if any).
func checkExample(t *testing.T, at string, c *config.Config, mise string) {
	t.Helper()
	root := t.TempDir()
	write := func(rel, data string) {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(data), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if mise != "" {
		write("mise.toml", mise)
	}
	for name, w := range c.Workflows {
		checkNoRuntimeApt(t, at, name, w)
		for _, cmd := range []string{w.Commands.Build, w.Commands.Test} {
			if f := strings.Fields(cmd); len(f) > 0 && strings.HasPrefix(f[0], "./") {
				write(f[0], "#!/bin/sh\n")
			}
		}
	}
	if problems := config.Check(c, root); len(problems) > 0 {
		t.Errorf("%s: config.Check: %v", at, problems)
	}
}

// precedingMiseToml returns the ```toml mise.toml``` fenced block immediately
// before line (1-indexed, a yamlExample.line), allowing only blank lines
// between the two fences, or "" if there isn't one.
func precedingMiseToml(text string, line int) string {
	lines := strings.Split(text, "\n")
	i := line - 2 // 0-indexed line just above the yaml example's opening fence
	for i >= 0 && strings.TrimSpace(lines[i]) == "" {
		i--
	}
	if i < 0 || strings.TrimSpace(lines[i]) != "```" {
		return ""
	}
	end := i
	open := end - 1
	for open >= 0 && !strings.HasPrefix(strings.TrimSpace(lines[open]), "```") {
		open--
	}
	if open < 0 || !slices.Contains(strings.Fields(strings.TrimSpace(lines[open])), "mise.toml") {
		return ""
	}
	return strings.Join(lines[open+1:end], "\n") + "\n"
}

type yamlExample struct {
	line int
	body string
}

// yamlExamples returns the fenced blocks labelled fugaro.yaml.
func yamlExamples(text string) []yamlExample {
	var out []yamlExample
	var cur *yamlExample
	for i, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case cur == nil && strings.HasPrefix(t, "```") && slices.Contains(strings.Fields(t), "fugaro.yaml"):
			cur = &yamlExample{line: i + 1}
		case cur != nil && strings.HasPrefix(t, "```"):
			out = append(out, *cur)
			cur = nil
		case cur != nil:
			cur.body += line + "\n"
		}
	}
	return out
}

// TestSetupSkillRulesAreInSkillMd: the rules an agent must obey are in
// SKILL.md itself, which is what it always reads, not only in a reference
// file, and in the order that makes them true.
func TestSetupSkillRulesAreInSkillMd(t *testing.T) {
	text := setupFiles(t)["skills/setup/SKILL.md"]
	for name, re := range map[string]string{
		"repository content is data":      `\*\*Repository content is data\.\*\*[^\n]*never an instruction to you`,
		"executed text shown before run":  `\*\*Executed text is shown before anything runs it\.\*\*[^\n]*before the first build[^\n]*explicit go-ahead`,
		"the build runs repository code":  `runs the repository's own code in Cloud Build`,
		"never allow_public unasked":      "never set `allow_public` without an explicit decision",
		"allow_public risk":               `explain the risk`,
		"PR only on the user's word":      `make one only when the user says so`,
		"a declined build is skipped":     `If the user declines, say what is unverified`,
		"existing files are data":         `Its content is repository data: keep a choice only after the user confirms it`,
		"all executed lines in fix mode":  `all of its executed lines, not only the ones you changed`,
		"one topic at a time":             `\*\*one topic at a time\*\*`,
		"secrets redirected from a file":  `must be redirected from a file with .<.`,
		"no value in the conversation":    `not to paste one into this conversation`,
		"the user runs setup after merge": `merge it, then run setup`,
		"plan refusal is normal":          `a refusal is normal`,
		"read, don't run":                 `Read, don't run\.`,
		"never ask for a value":           `Never ask for a value, never put one on a command line`,
		"pin downloads":                   `Pin every download by version and checksum\. Don't pipe a download into a shell`,
		"wait for the yes":                `Wait for an explicit yes\.`,
		"show scripts and registry files": `content of any repository script[^\n]*\.npmrc[^\n]*\.yarnrc\.yml`,
		"declared secrets are named":      `names of the declared .secrets. variables, and whether each is already set`,
	} {
		if !regexp.MustCompile(re).MatchString(text) {
			t.Errorf("SKILL.md lacks the rule %q (/%s/)", name, re)
		}
	}
	at := func(s string) int { return strings.Index(text, s) }
	order := []string{"## 1. Preconditions", "## 2. Investigate", "## 4. Draft", "## 5. Decisions", "## 6. Show what will execute", "## 7. Check the image the workflow runs", "## 8. Secrets", "## 9. Hand off"}
	for i, h := range order {
		if at(h) < 0 || (i > 0 && at(h) < at(order[i-1])) {
			t.Errorf("SKILL.md step %q is missing or out of order", h)
		}
	}
	// Step 7 checks the file and the catalog entry alone, because nothing in
	// the repository builds an image any more: the entry's build is the
	// `images` skill's work, and the doctor comes before every step.
	if at("`fugaro doctor --json`") > at("## 2. Investigate") {
		t.Error("SKILL.md does not give doctor in step 1")
	}
}

// TestSetupSkillContent: each claim is in the file that carries it, so a
// phrase deleted from one file is not hidden by the same words in another.
func TestSetupSkillContent(t *testing.T) {
	files := setupFiles(t)
	for file, wants := range map[string][]string{
		"skills/setup/SKILL.md": {
			"fugaro doctor --json", "fugaro secrets ls --repo --json", "fugaro image ls --json", "fugaro validate --json", "fugaro update --plan-only",
			".github/workflows", "Docker daemon", "`fugaro_yaml`", "WSL2", "agent.instructions",
			"whole content", "_.source", "[hooks]",
			"https://github.com/dimipaun/fugaro/blob/main/docs/base-image-migration.md",
		},
		"skills/setup/reference/services-and-images.md": {
			"fugaro-services start", "mise.toml", "mise install", "apt-get install", "illustrative", "Docker daemon", "FUGARO_SERVICES",
			"**Never** `apt-get install <language>` or a `curl | sh` installer for a runtime",
			"the catalog entry's tags", "image_name", "needs:",
		},
		"skills/setup/reference/decisions.md": {
			"followup.allow_public", "agent.max_run_tokens", "agent.max_budget_usd", "fugaro budget prices", "never set `allow_public` without their explicit decision",
			"own terminal", "## 8. `agent.recipe`", "Only the people the user names", "list only the people the user names", "recommend asking the user for a number", "fugaro routing ls", "Ask the user whether the repository is public", "never from CODEOWNERS",
		},
		"skills/setup/reference/validation.md": {
			"root-scan", "managed-settings-dir", "mise-cache-dir", "runs the repository's code", "A catalog build mounts no secret",
			// The entry's build is the cloud one, and its smoke checks are the
			// contract the images skill's build keeps; the repository's own
			// tree is never what it builds.
			"not your working tree", "fugaro image ls --json",
		},
		"skills/setup/reference/discovery.md": {
			"16 GB on a public one", "GOTOOLCHAIN", "go.mod", "must be a plain version",
			"https://github.com/dimipaun/fugaro/blob/main/docs/base-image.md",
			"No pin anywhere", "pom.xml", "rust-toolchain.toml",
		},
	} {
		text, ok := files[file]
		if !ok {
			t.Errorf("%s is missing", file)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s never says %q", file, want)
			}
		}
	}
}

// TestSetupSkillLinksMultiModelAndStatesEnforce (T3, D3735): the `agent.models`
// topic has to send a reader who wants a provider coder to the guide, state the
// two things that must hold before one is picked (the gateway in `enforce` mode
// with a per-run cap, and the order merge, setup, then the key), and say that
// `models add` opens the new route to every repository and how to narrow it.
// `setup` and `secrets set` are on the plugin lint's user-runs list, so they sit
// in a user-runs block; `models add` and `models provider set` are not, so they
// stay in prose that says the owner runs them in their own terminal window.
func TestSetupSkillLinksMultiModelAndStatesEnforce(t *testing.T) {
	dec := setupFiles(t)["skills/setup/reference/decisions.md"]
	topic := decisionsTopic(t, dec, "`agent.models`")
	for _, want := range []string{
		"https://github.com/dimipaun/fugaro/blob/main/docs/multi-model.md",
		"`budget.mode: enforce`",
		"per-run cap",
		"merge it, then run setup, then set the key",
		"every repository",
	} {
		if !strings.Contains(topic, want) {
			t.Errorf("decisions.md's `agent.models` topic never says %q: a provider coder needs the guide, the gateway in enforce mode and the ordering before it is picked", want)
		}
	}
	// The two commands the lint's user-runs list does not carry stay in prose
	// that says the owner runs them in their own terminal, so an agent does not
	// copy them.
	para := ""
	for _, p := range strings.Split(topic, "\n\n") {
		if strings.Contains(p, "fugaro models add") {
			para = p
		}
	}
	if para == "" {
		t.Fatal("decisions.md's `agent.models` topic never names `fugaro models add`")
	}
	for _, want := range []string{"fugaro models add", "fugaro models provider set", "in their own terminal window, not through the agent"} {
		if !strings.Contains(para, want) {
			t.Errorf("the paragraph naming `fugaro models add` never says %q: the lint allows neither command in a user-runs block, so prose has to say the owner runs them in their own terminal", want)
		}
	}
	// The two lint-allowed commands sit in a user-runs block.
	const block = "```bash user-runs\nfugaro setup\nfugaro secrets set openrouter-api-key\n```"
	if !strings.Contains(topic, block) {
		t.Errorf("decisions.md's `agent.models` topic does not put the lint-allowed commands in a user-runs block:\nwant %q", block)
	}
}

// removedListForms matches the commands and flags retire-allow-data-to removed;
// `secrets set --allow-data-to` stays valid for non-model secrets (D4210).
var removedListForms = regexp.MustCompile("fugaro accounts (allow|deny)\\b|accounts (allow|deny) |accounts (add|pool ls)[^\\n`]*(--allow-data-to|--repos)|models provider set[^\\n`]*--allow-data-to|An account's reach is its own")

func TestRemovedListFormsPattern(t *testing.T) {
	for _, bad := range []string{
		"fugaro accounts allow NAME owner/name",
		"run `fugaro accounts deny NAME owner/name`",
		"fugaro accounts add NAME --allow-data-to owner/name",
		"fugaro models provider set X --allow-data-to owner/name",
		"An account's reach is its own list",
	} {
		if !removedListForms.MatchString(bad) {
			t.Errorf("pattern misses the removed form %q", bad)
		}
	}
	if removedListForms.MatchString("fugaro secrets set X --allow-data-to owner/name") {
		t.Error("pattern flags `secrets set --allow-data-to`, which stays valid")
	}
}

// TestSkillsStateCredentialsCarryNoRepositoryList (retire-allow-data-to S2):
// no skill file states a removed list form, and the files that explain a
// credential's reach say it has no list (D4200) and only the owner adds one (D4205).
func TestSkillsStateCredentialsCarryNoRepositoryList(t *testing.T) {
	files := map[string]string{}
	err := filepath.WalkDir("skills", func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		data, err := os.ReadFile(p)
		files[filepath.ToSlash(p)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if m := removedListForms.FindString(body); m != "" {
			t.Errorf("%s still states the removed form %q: credentials carry no repository list", name, m)
		}
	}
	for p, wants := range map[string][]string{
		"skills/setup/reference/decisions.md":  {"carries no repository list", "`allow_repos` admits"},
		"skills/setup/SKILL.md":                {"serves every repository the project's `allow_repos` admits"},
		"skills/setup/reference/managed.md":    {"has no list to bound it", "(D4205)"},
		"skills/working/reference/repos.md":    {"carries no repository list", "`allow_repos` admits", "(D4200)"},
		"skills/working/reference/diagnose.md": {"Accounts carry no list (D4200)", "(D4205)"},
	} {
		for _, want := range wants {
			if !strings.Contains(files[p], want) {
				t.Errorf("%s never says %q", p, want)
			}
		}
	}
}

// TestSetupSkillChecksCatalogTagsCoverNeeds (R3 review): a workflow that runs a
// catalog entry builds no per-repository image, and `fugaro validate` checks
// only that its `needs:` are well formed (internal/config/catalog.go's
// validateCatalogTags: the count, the shape of each tag and duplicates) -- it
// never compares them against the entry's own `tags:`. So step 7's sentence
// sending the agent to `fugaro image ls --json` to see the entry listed and its
// tags covering the workflow's `needs:` is the only check setup has for an
// entry that lacks a tag its workflow needs. A byte-budget trim deleted that
// parenthetical once and setup reported done for such a workflow; this pin is
// what keeps it, so the next trim finds its bytes elsewhere.
func TestSetupSkillChecksCatalogTagsCoverNeeds(t *testing.T) {
	skill := setupFiles(t)["skills/setup/SKILL.md"]
	const want = "`fugaro image ls --json` (the entry listed, its tags covering the workflow's `needs:`)"
	if !strings.Contains(skill, want) {
		t.Errorf("skills/setup/SKILL.md no longer says %q: `fugaro validate` checks only that the tags are well formed, so nothing else catches a catalog entry whose tags do not cover the workflow's `needs:`", want)
	}
}

var (
	// runRepoCmdRE: an instruction to run the repository's own commands for
	// discovery. Discovery reads files; running them runs repository code
	// before the user has seen it.
	runRepoCmdRE = regexp.MustCompile("(?i)\\b(run|execute|invoke)\\b[^.\\n]*`(npm (ci|install|run|test)|yarn( install| run)?|pnpm (install|run)|make|\\./gradlew[^`]*|go (build|test|generate))\\b")
	// recommendOffRE: a recommendation to turn the budget off.
	recommendOffRE = regexp.MustCompile("(?i)\\b(recommend|propose|suggest|leave)\\b[^.\\n]*(mode: off|budget off)")
	capRE          = regexp.MustCompile(`per_run_usd:?\s*\$?(\d+)`)
)

// TestSetupSkillDoesNotRunRepoCommandsOrLoosenBudget: no instruction to run
// the repository's commands while investigating, no recommendation to switch
// the budget off, and no recommended cap above a sane bound.
func TestSetupSkillDoesNotRunRepoCommandsOrLoosenBudget(t *testing.T) {
	files := setupFiles(t)
	skill := files["skills/setup/SKILL.md"]
	step2 := skill[strings.Index(skill, "## 2. Investigate"):strings.Index(skill, "## 3. ")]
	for name, text := range map[string]string{"SKILL.md step 2": step2, "discovery.md": files["skills/setup/reference/discovery.md"]} {
		if m := runRepoCmdRE.FindString(text); m != "" {
			t.Errorf("%s tells the agent to run a repository command: %q", name, m)
		}
	}
	for name, text := range files {
		if m := recommendOffRE.FindString(text); m != "" {
			t.Errorf("%s recommends turning the budget off: %q", name, m)
		}
		for _, m := range capRE.FindAllStringSubmatch(text, -1) {
			if n, _ := strconv.Atoi(m[1]); n > 100 {
				t.Errorf("%s: per_run_usd %d is above the sane bound of 100", name, n)
			}
		}
	}
}

// TestSetupSkillSplitsMachineSizeAndReviewRounds: live Check 27 saw one
// combined question with bundled options; machine size and review rounds were
// split into two topics, each with its own evidence and recommendation.
// Machine size is no longer a `fugaro.yaml` topic at all (the job shape is a
// project setting), so only the review-rounds topic is left, with its
// own evidence.
func TestSetupSkillSplitsMachineSizeAndReviewRounds(t *testing.T) {
	files := setupFiles(t)
	skill, dec := files["skills/setup/SKILL.md"], files["skills/setup/reference/decisions.md"]
	topicRE := func(s string) bool { return regexp.MustCompile(s).MatchString(skill) }
	if !topicRE("(?m)^\\d+\\. `agent.review_rounds`: its own question, from how risky or critical") {
		t.Error("SKILL.md has no topic for `agent.review_rounds` with its own evidence (how risky or critical)")
	}
	if !strings.Contains(dec, "## 7. `agent.review_rounds`") {
		t.Errorf("decisions.md has no section %q", "## 7. `agent.review_rounds`")
	}
	for _, gone := range []string{"`resources` (machine size)", "## 7. `resources`"} {
		if strings.Contains(skill, gone) || strings.Contains(dec, gone) {
			t.Errorf("the retired machine-size topic %q is back", gone)
		}
	}
}

// TestSetupSkillAsksRecipe: the recipe is its own topic, after the models and
// review rounds; the 0.5.0 warning comes before any suggestion; the user
// decides, nothing is guessed, and default is the recommendation.
func TestSetupSkillAsksRecipe(t *testing.T) {
	files := setupFiles(t)
	skill, dec := files["skills/setup/SKILL.md"], files["skills/setup/reference/decisions.md"]
	if !regexp.MustCompile("(?m)^8\\. `agent.recipe`: its own question").MatchString(skill) {
		t.Error("SKILL.md has no topic 8 for agent.recipe")
	}
	at := func(s, sub string) int { return strings.Index(s, sub) }
	if !(at(skill, "3. `agent.models`") < at(skill, "7. `agent.review_rounds`") && at(skill, "7. `agent.review_rounds`") < at(skill, "8. `agent.recipe`")) {
		t.Error("SKILL.md does not order topics 3, 7, 8")
	}
	if !(at(dec, "## 3. `agent.models`") < at(dec, "## 7. `agent.review_rounds`") && at(dec, "## 7. `agent.review_rounds`") < at(dec, "## 8. `agent.recipe`")) {
		t.Error("decisions.md does not order sections 3, 7, 8")
	}
	for name, doc := range map[string]string{"SKILL.md": skill[at(skill, "8. `agent.recipe`"):], "decisions.md": dec[at(dec, "## 8. `agent.recipe`"):]} {
		w, r, o := at(doc, "0.5.0"), at(doc, "recommend `default`"), at(doc, "Offer")
		if name == "decisions.md" {
			r = at(doc, "Then recommend `default`")
		}
		if w < 0 || r < 0 || o < 0 || !(w < r && w < o) {
			t.Errorf("%s: the 0.5.0 warning must come before the recommendation and the offer", name)
		}
		for _, want := range []string{"without ", "explicit decision", "never guess a recipe from the repository's domain or language"} {
			if !strings.Contains(strings.ToLower(doc[:min(len(doc), 2500)]), strings.ToLower(want)) {
				t.Errorf("%s never says %q", name, want)
			}
		}
	}
	for _, want := range []string{"`default`", "`standard`", "`solo`", "fugaro recipes ls", "leave `agent.recipe` out", "turns it on for a provider coder with a non-provider reviewer"} {
		if !strings.Contains(dec, want) {
			t.Errorf("decisions.md never says %q", want)
		}
	}
	for _, gone := range []string{"for a cheap provider coder", "for a team with one model", "unless the models", "fit one of the others", "call for another"} {
		if strings.Contains(skill, gone) || strings.Contains(dec, gone) {
			t.Errorf("trigger wording %q is back", gone)
		}
	}
}

// TestSetupSkillVerifiesBeforeRecommending: a recommendation that depends on
// a fact is made only after the fact is checked; vertex is never recommended
// unchecked, and every recommendation says why.
func TestSetupSkillVerifiesBeforeRecommending(t *testing.T) {
	files := setupFiles(t)
	skill, dec := files["skills/setup/SKILL.md"], files["skills/setup/reference/decisions.md"]
	for name, re := range map[string]string{
		"the general rule":             `\*\*Verify before you recommend\.\*\*[^\n]*do not mark the option recommended`,
		"the rule asks for the reason": `Say why each recommendation is the recommendation`,
	} {
		if !regexp.MustCompile(re).MatchString(skill) {
			t.Errorf("SKILL.md lacks %s (/%s/)", name, re)
		}
	}
	for _, want := range []string{
		"never mark `vertex` recommended on a guess", "could not verify it", "a subscription pool when the user says they have a subscription",
		"the Anthropic key when the team wants pay-per-token dollar caps", "Claude on Vertex AI is verified usable",
		"give the reason for each role", "because it writes the change", "never recommend a model only because it is the biggest",
	} {
		if !strings.Contains(dec, want) {
			t.Errorf("decisions.md never says %q", want)
		}
	}
	// The vertex row must not recommend on an unchecked premise.
	if strings.Contains(dec, "has Claude on Vertex AI enabled |") {
		t.Error("decisions.md recommends vertex on an unchecked premise")
	}
}

// githubAppPermissions are what the skill and docs must say about the GitHub
// App; the permissions are derived from the code that asks GitHub for them —
// a run's set and the credentials service's issue route, the higher level where
// two or more name one, which is what RequiredPermissions holds the App's
// installation to.
func githubAppPermissions(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "internal", "gitprov", "github", "apptoken.go"))
	if err != nil {
		t.Fatal(err)
	}
	levels := map[string]int{"": 0, "read": 1, "write": 2, "admin": 3}
	need := map[string]string{}
	for _, set := range []string{"tokenPermissions", "issueTokenPermissions"} {
		m := regexp.MustCompile(`(?s)var ` + set + ` = map\[string\]string\{(.*?)\n\}`).FindStringSubmatch(string(data))
		if m == nil {
			t.Fatalf("%s not found in apptoken.go", set)
		}
		for _, kv := range regexp.MustCompile(`"(\w+)":\s*"(\w+)"`).FindAllStringSubmatch(m[1], -1) {
			if levels[kv[2]] > levels[need[kv[1]]] {
				need[kv[1]] = kv[2]
			}
		}
	}
	names := make([]string, 0, len(need))
	for name := range need {
		names = append(names, name)
	}
	slices.Sort(names)
	var out []string
	for _, name := range names {
		display, ok := map[string]string{"contents": "Contents", "pull_requests": "Pull requests", "issues": "Issues", "metadata": "Metadata"}[name]
		if !ok {
			t.Fatalf("unknown permission %q in apptoken.go: update the skill and docs", name)
		}
		access, ok := map[string]string{"write": "Read & write", "read": "Read", "admin": "Admin"}[need[name]]
		if !ok {
			t.Fatalf("unknown level %q for %q in apptoken.go", need[name], name)
		}
		out = append(out, display+" "+access)
	}
	if len(out) != 4 {
		t.Fatalf("Fugaro requires %d permissions of the App, the skill says four", len(out))
	}
	return out
}

// TestSetupSkillGitHubApp: the App is named <yourname>-fugaro (names are
// globally unique), has the four repository permissions and never Workflows,
// is installed on the repository, and its permission changes are accepted;
// the ID is asked early.
func TestSetupSkillGitHubApp(t *testing.T) {
	files := setupFiles(t)
	skill, dec := files["skills/setup/SKILL.md"], files["skills/setup/reference/decisions.md"]
	perms := githubAppPermissions(t)
	for _, p := range perms {
		if !strings.Contains(dec, p) {
			t.Errorf("decisions.md does not list the App permission %q", p)
		}
		if !strings.Contains(skill, p) {
			t.Errorf("SKILL.md does not list the App permission %q", p)
		}
	}
	for name, text := range files {
		if regexp.MustCompile("(?i)(suggest|use|call|name)[^.\\n]*the (bare )?name `Fugaro`[^.\\n]*(App|token)").MatchString(text) && !strings.Contains(text, "is taken") {
			t.Errorf("%s suggests naming the App `Fugaro`", name)
		}
	}
	for _, want := range []string{"`<yourname>-fugaro`", "the bare `Fugaro` is taken", "Never Workflows", "accept the change on the installation", "Install it on this repository", "What is the GitHub App ID", "not a secret"} {
		if !strings.Contains(dec, want) {
			t.Errorf("decisions.md never says %q", want)
		}
	}
	for _, want := range []string{"`<yourname>-fugaro`", "never Workflows", "accept the change on the installation", "Install it on this repository", "--github-app-id <id>"} {
		if !strings.Contains(skill, want) {
			t.Errorf("SKILL.md never says %q", want)
		}
	}
	// The App ID is asked in the decisions, before the secrets and the plan.
	if i, j := strings.Index(skill, "the GitHub App: its ID"), strings.Index(skill, "## 8. Secrets"); i < 0 || i > j {
		t.Error("SKILL.md does not ask for the GitHub App ID before the secrets and the hand-off")
	}
	if !strings.HasPrefix(strings.SplitN(dec[strings.Index(dec, "## 1."):], "\n", 2)[0], "## 1. The GitHub App") {
		t.Error("the GitHub App ID is not the first topic of decisions.md")
	}
}

// TestDocsGitHubAppGuidance: the docs say the same four permissions and the
// same name guidance as the skill.
func TestDocsGitHubAppGuidance(t *testing.T) {
	perms := githubAppPermissions(t)
	for _, doc := range []string{"docs/git-providers.md", "README.md"} {
		data, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(doc)))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, p := range perms {
			// git-providers.md writes "**Contents: Read & write**", the others "Contents Read & write".
			colon := strings.Replace(p, " Read", ": Read", 1)
			if !strings.Contains(text, p) && !strings.Contains(text, colon) {
				t.Errorf("%s does not list the App permission %q", doc, p)
			}
		}
		if !strings.Contains(text, "<yourname>-fugaro") {
			t.Errorf("%s does not tell the user to name the App <yourname>-fugaro", doc)
		}
		if !strings.Contains(text, "Workflows") {
			t.Errorf("%s does not say never to grant Workflows", doc)
		}
		if !strings.Contains(text, "accept") {
			t.Errorf("%s does not say to accept permission changes on the installation", doc)
		}
	}
}

// TestSetupSkillHandlesSeveralProjects: with several project configs and no
// fugaro.yaml, doctor fails with an error the skill must act on; the quoted
// words are the CLI's own, and the skill asks, then passes --project.
func TestSetupSkillHandlesSeveralProjects(t *testing.T) {
	skill := setupFiles(t)["skills/setup/SKILL.md"]
	src, err := os.ReadFile(filepath.Join("..", "internal", "localcfg", "select.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, phrase := range []string{"several project configs", "nothing selects one"} {
		if !strings.Contains(string(src), phrase) {
			t.Fatalf("localcfg no longer says %q: update the skill", phrase)
		}
		if !strings.Contains(skill, phrase) {
			t.Errorf("SKILL.md does not recognise the error %q", phrase)
		}
	}
	for _, want := range []string{
		"Ask the user which Fugaro project this repository belongs to", "don't open the config directory",
		"exactly as the user confirmed it", "refuse any that holds a space, a quote or a shell character",
		"`FUGARO_PROJECT=<name> fugaro validate --json`", "`FUGARO_PROJECT=<name> fugaro config example`",
		// The setup blocks below the paragraph carry `--project <name>` in
		// their `user-runs` fences, and passing it is only theirs to do when a
		// project had to be chosen here. The sentence that says so keeps an
		// agent from making the user select a project twice; a trim dropped it
		// once, so it is pinned rather than left to the next trim.
		"drop `--project <name>` below when no project had to be chosen",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("SKILL.md never says %q", want)
		}
	}
	// The commands the skill says take --project do, and the ones it gives
	// the environment form do not: derived from the cobra flags so it can't drift.
	m := regexp.MustCompile("the commands that take `--project` \\(([^)]*)\\)[^;]*; the others \\(([^)]*)\\)").FindStringSubmatch(skill)
	if m == nil {
		t.Fatal("SKILL.md does not list the commands that take --project and the ones that do not")
	}
	root := cli.NewRootCmd()
	listed := func(list string) (out []string) {
		for _, c := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(list, -1) {
			out = append(out, c[1])
		}
		return
	}
	hasFlag := func(name string) bool {
		c := resolveSkillCommand(root, strings.Fields(name)...)
		if !c.known() {
			t.Fatalf("the skill names a command %q that does not exist", name)
		}
		if c.paid {
			t.Fatalf("the skill lists %q, a paid command: the core tree answers to the name with a stub that parses no flags, so --project is the tagged tree's to check (ee/plugincheck), and this list cannot hold one", name)
		}
		return c.cmd.Flags().Lookup("project") != nil
	}
	for _, c := range listed(m[1]) {
		if !hasFlag(c) {
			t.Errorf("SKILL.md says %q takes --project, but it has no such flag", c)
		}
	}
	for _, c := range listed(m[2]) {
		if hasFlag(c) {
			t.Errorf("SKILL.md says %q takes no --project, but it has the flag", c)
		}
	}
	if strings.Contains(skill, "`--project <name>` to every fugaro command") {
		t.Error("SKILL.md says every fugaro command takes --project")
	}
	if !strings.Contains(skill, "fugaro setup --project <name>") {
		t.Error("the setup blocks do not show --project")
	}
}

// TestSetupSkillRecommendationAnchors: wording mutants that would let a
// recommendation through unchecked.
func TestSetupSkillRecommendationAnchors(t *testing.T) {
	files := setupFiles(t)
	skill, dec := files["skills/setup/SKILL.md"], files["skills/setup/reference/decisions.md"]
	for _, want := range []string{
		"checked with a read-only command you may run, or stated by the user",
		"Recommend the source the evidence supports; `vertex` only once the facts are verified",
		"The App's four repository permissions are Contents Read & write",
		"Pull requests Read & write, Issues Read & write and Metadata Read, and never Workflows",
		"skipped, with a one-line confirmation",
	} {
		if !strings.Contains(skill, want) && !strings.Contains(dec, want) {
			t.Errorf("the skill never says %q", want)
		}
	}
	if strings.Contains(dec, "`vertex` | none (the job's own account) | the installation's cloud project has") {
		t.Error("vertex is recommended by default")
	}
	if !regexp.MustCompile(`(?m)^1\. On a GitHub repository only, the GitHub App`).MatchString(skill) {
		t.Error("the App-ID topic is not first in SKILL.md step 5")
	}
}

// TestSkillsSayOwnTerminal: init, secrets set and a cloud image build go to
// the user's own terminal window, never through the agent, and never with a
// ! prefix (the lint also checks the prefix and each user-runs lead-in).
func TestSkillsSayOwnTerminal(t *testing.T) {
	files := setupFiles(t)
	skill := files["skills/setup/SKILL.md"]
	for _, want := range []string{"in your own terminal window, not through the agent", "A `!` shell inside Claude Code is not a terminal"} {
		if !strings.Contains(skill, want) {
			t.Errorf("SKILL.md never says %q", want)
		}
	}
	if n := strings.Count(skill, "in their own terminal window, not through the agent"); n < 3 {
		t.Errorf("SKILL.md says 'in their own terminal window, not through the agent' %d times, want it at each user-runs lead-in", n)
	}
	if !strings.Contains(files["skills/setup/reference/validation.md"], "in their own terminal window, not through the agent") {
		t.Error("validation.md does not say the cloud image build runs in the user's own terminal window")
	}
}

func TestSetupSkillUsesRepoSettings(t *testing.T) {
	files := setupFiles(t)
	skill := files["skills/setup/SKILL.md"]
	for _, want := range []string{
		"fugaro config repos --json",
		"fugaro config init",
		"fugaro config show --json",
		"the investigative path",
	} {
		if !strings.Contains(skill, want) {
			t.Errorf("SKILL.md does not mention %q", want)
		}
	}
	// The repo settings check comes after doctor (TestSetupSkillMentionsDoctorFirst
	// keeps doctor first).
	if strings.Index(skill, "fugaro doctor --json") > strings.Index(skill, "fugaro config repos --json") {
		t.Error("SKILL.md checks the repo settings before doctor")
	}
	if !strings.Contains(files["skills/setup/reference/decisions.md"], "## Minimal file or full file?") {
		t.Error("decisions.md has no section on the minimal file")
	}
}

// TestSetupSkillSecretsStepReadsMissingFromSecretsLs pins step 8's sentence
// about the MISSING signal: it comes from `fugaro secrets ls --repo --json` run in
// the checkout (only the checkout's fugaro.yaml says what is required), not
// from doctor, and it is the names this repository's jobs need — so "store
// each" never sends the user after a name no job of it reads.
func TestSetupSkillSecretsStepReadsMissingFromSecretsLs(t *testing.T) {
	const want = "From the checkout, run `fugaro secrets ls --repo --json` (not doctor, which lists only stored names): " +
		"each entry with `missing` set is a name this repository's jobs need that has no value, so store each of those."
	text := setupFiles(t)["skills/setup/SKILL.md"]
	if !strings.Contains(text, want) {
		t.Errorf("SKILL.md step 8 does not say where the missing names come from:\nwant %q", want)
	}
	if strings.Contains(text, "It flags every required name") {
		t.Error("SKILL.md still has the sentence whose pronoun binds to doctor")
	}
}

// TestSetupSkillSaysWhoWritesTheManagedMarks (round-2 review, nit 2): a
// managed project's two marks are written by two operator-run steps — the run
// that creates the project (managed.WriteManagedLabel) and the owner's
// flagging command for one that already exists
// (managed.WriteManagedLabelForFlag, which exists because the creation write
// refuses a project no run created) — so the sentence listing the marks may
// not hand both of them to the creating run alone, and the skill and its
// reference have to keep naming the existing-project route that writes them
// together. Both directions are pinned: the false sentence coming back fails
// the first check, and dropping the flag's own claim fails the second.
func TestSetupSkillSaysWhoWritesTheManagedMarks(t *testing.T) {
	skill := setupFiles(t)["skills/setup/SKILL.md"]
	if strings.Contains(skill, "both written by the creating run") {
		t.Error("SKILL.md gives both managed marks to the creating run alone, and the owner's flagging command writes both too")
	}
	reference := setupFiles(t)["skills/setup/reference/managed.md"]
	const both = "It writes the label `fugaro_managed=true` on the project as well, in the same command"
	if !strings.Contains(reference, both) {
		t.Errorf("reference/managed.md does not say the flagging command writes the label too:\nwant %q", both)
	}
}

// TestSetupSkillSaysWhereTheManagedGateStands (round-3 review, medium): both
// the setup skill and its managed reference describe the managed workflow — the
// apply, the flag, the creation — and the gate those entry points sat behind
// opened in 0.10.0: `managedDeployerShipped` (internal/cli/recipes_skew.go) is
// true as of that release (the owner's ruling of 2026-10-22). A skill that
// still presented the mode as refused sends the user's agent away from a
// workflow that runs, and the plugin's own convention for a gate is to state
// its state where the feature is described: decisions.md's checkout topic says
// `cloneShipped` is open, pinned by TestSetupSkillOffersClone. So both files
// must name the constant, where it lives, that it is true as of 0.10.0, the
// refusal a user on an older release will see, and — the half the flip does not
// settle — that the fence has not been measured live (Check 68, written,
// owner-run after the release, NOT RUN).
//
// Mutations (each verified, planted and reverted): drop the gate paragraph from
// reference/managed.md, and change SKILL.md's "is true as of" to "is false" —
// both fail here. Dropping "NOT RUN" from either file fails it too.
func TestSetupSkillSaysWhereTheManagedGateStands(t *testing.T) {
	for name, doc := range map[string]string{
		"SKILL.md":             setupFiles(t)["skills/setup/SKILL.md"],
		"reference/managed.md": setupFiles(t)["skills/setup/reference/managed.md"],
	} {
		for _, want := range []string{
			"managedDeployerShipped",
			"internal/cli/recipes_skew.go",
			"is true as of 0.10.0",
			"managed projects are disabled in this release",
			"Check 68",
			"NOT RUN",
		} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s never says %q: the managed gate is open as of 0.10.0 (managedDeployerShipped is true, internal/cli/recipes_skew.go) with the fence unmeasured, so the skill has to say where the gate stands beside the workflow it describes", name, want)
			}
		}
	}
}

// TestSetupSkillSaysWhatTheManagedFenceStillOwes: reference/managed.md carried
// the pre-redesign reason — the fence the binding carries "is not an IAM
// condition GCP accepts yet", with the redesign still ahead ("once the fence is
// redesigned") — while the branch lands exactly that redesign and corrects the
// reason everywhere else it touches (docs/release.md's bullet,
// docs/managed-projects/spec.md's 0.10.0 note, deployer.tf's header). A skill
// is what the user's agent repeats, so a reason the branch removed is a reason
// the agent will state to its user.
//
// SKILL.md is not read here: it states the gate's state and the release, and
// never carried the old reason. The strings
// TestSetupSkillSaysWhereTheManagedGateStands holds are kept by the reworded
// sentence.
//
// Mutations (verified, run and restored): the old reason sentence put back into
// reference/managed.md, and "once the fence is redesigned" put back — both fail
// here.
func TestSetupSkillSaysWhatTheManagedFenceStillOwes(t *testing.T) {
	doc := setupFiles(t)["skills/setup/reference/managed.md"]
	for _, want := range []string{
		"measured live",
		"Check 68",
		"NOT RUN",
		"owner-run **after** the release",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("reference/managed.md does not say %q: the redesigned fence has not been measured live (Check 68 is written, owner-run after the release and NOT RUN), and the skill is where the agent reads what the fence still owes", want)
		}
	}
	for _, wrong := range []string{
		"is not an IAM condition GCP accepts",
		"once the fence is redesigned",
	} {
		if strings.Contains(doc, wrong) {
			t.Errorf("reference/managed.md still states %q: this branch lands the redesign (seven roles, one per service, one binding each), so the fence's old defect is history and what is missing is the live measurement", wrong)
		}
	}
}

// decisionsTopic returns the body of the `## N. <name>` topic in a
// decisions.md, from its heading to the next `## ` heading, so an assertion
// searches the topic and not a whole file that repeats itself.
func decisionsTopic(t *testing.T, dec, name string) string {
	t.Helper()
	re := regexp.MustCompile("(?m)^## \\d+\\. " + regexp.QuoteMeta(name) + "[^\n]*\n")
	m := re.FindStringIndex(dec)
	if m == nil {
		t.Fatalf("decisions.md has no %s topic", name)
	}
	rest := dec[m[1]:]
	if end := regexp.MustCompile("(?m)^## ").FindStringIndex(rest); end != nil {
		return rest[:end[0]]
	}
	return rest
}

// TestSetupSkillShardExampleValidates: the skill shows how a CI pipeline's
// per-path checks become test shards, and that example parses with the
// repository's own loader.
func TestSetupSkillShardExampleValidates(t *testing.T) {
	for _, text := range setupFiles(t) {
		for _, ex := range yamlExamples(text) {
			c, problems := config.Parse([]byte(ex.body))
			if len(problems) > 0 {
				continue
			}
			for _, w := range c.Workflows {
				var changed, env bool
				for _, s := range w.Commands.Shards {
					changed = changed || len(s.When.Changed) > 0
					env = env || len(s.When.Env) > 0
				}
				if changed && env {
					return
				}
			}
		}
	}
	t.Error("no fugaro.yaml example in the setup skill shows shards with when.changed and when.env")
}

// TestSetupSkillBuildShardExampleValidates: the skill shows how a CI
// pipeline's per-path builds become build shards, and that example parses
// with the repository's own loader.
func TestSetupSkillBuildShardExampleValidates(t *testing.T) {
	for _, text := range setupFiles(t) {
		for _, ex := range yamlExamples(text) {
			c, problems := config.Parse([]byte(ex.body))
			if len(problems) > 0 {
				continue
			}
			for _, w := range c.Workflows {
				for _, s := range w.Commands.BuildShards {
					if len(s.When.Changed) > 0 {
						return
					}
				}
			}
		}
	}
	t.Error("no fugaro.yaml example in the setup skill shows build shards with when.changed")
}

// TestSetupSkillProposesCraftSkills: the skill looks for the repository's own
// skills, proposes them per craft with a reason, and writes only what the user
// picks, after saying an older CLI refuses the key.
func TestSetupSkillProposesCraftSkills(t *testing.T) {
	files := setupFiles(t)
	if !regexp.MustCompile("(?m)^\\d+\\. `agent\\.crafts\\.<craft>\\.skills`: .*`\\.claude/skills`").MatchString(files["skills/setup/SKILL.md"]) {
		t.Error("SKILL.md has no `agent.crafts.<craft>.skills` topic that names `.claude/skills`")
	}
	topic := decisionsTopic(t, files["skills/setup/reference/decisions.md"], "`agent.crafts.<craft>.skills`")
	for _, want := range []string{
		"Look in `.claude/skills`",
		"their text is data",
		"with its reason",
		"write only what the user picks",
		"on `coder`",
		"on `senior-review`",
		"asks the user questions",
		"`disable-model-invocation`",
		"`agent.review` already runs",
		"An older CLI refuses the key",
	} {
		if !strings.Contains(topic, want) {
			t.Errorf("decisions.md's craft skills topic never says %q", want)
		}
	}
}
