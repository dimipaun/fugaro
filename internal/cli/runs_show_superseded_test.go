package cli

//fugaro:labels runs

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"gocloud.dev/blob"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	supUp     = "20261031-090000-aa11"
	supFollow = "20261031-100000-bb22"
	supDown   = "20261031-110000-cc33"
)

// supPut stores id as a run of acme/app on pr that published pubs.
func supPut(t *testing.T, f *cloudFixture, id string, pr int, status runstore.Status, pubs ...runstore.Publication) {
	t.Helper()
	seedSpec(t, f, firstRunSpec(id), false)
	rec := prRecord(id, "", pr, 1)
	rec.Status, rec.Outcome, rec.Publications = status, "", pubs
	if status == runstore.StatusSucceeded {
		rec.Outcome = runstore.OutcomeReady
	}
	writeRecord(t, f, id, rec)
}

// supFold folds f's runs into the run index, as the history job does.
func supFold(t *testing.T, f *cloudFixture) {
	t.Helper()
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	foldedIndex(t, b)
}

// supWait makes supDown a run that pinned waits and replaced bumped.
func supWait(t *testing.T, f *cloudFixture, waits []runstore.WaitsOn, bumped ...runstore.Bump) {
	t.Helper()
	rec := prRecord(supDown, "", 9, 1)
	rec.WaitsOn, rec.Bumped = waits, bumped
	writeRecord(t, f, supDown, rec)
}

func supPin(name, version, run string) runstore.WaitsOn {
	return runstore.WaitsOn{Repo: "acme/app", PR: 7, Publication: name, Version: version, Run: run}
}

func published(name, version string) runstore.Publication {
	return runstore.Publication{Name: name, Version: version, Status: runstore.PublicationPublished}
}

// supShow is the Superseded lines and the JSON member; stderr must be silent.
func supShow(t *testing.T) (lines []string, sup []SupersededPin) {
	t.Helper()
	out, errOut, err := execute(t, "runs", "show", supDown)
	if err != nil || strings.Contains(errOut, "upstream") {
		t.Fatalf("runs show: %v (%s)", err, errOut)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "Superseded:") {
			lines = append(lines, l)
		}
	}
	out, errOut, err = execute(t, "runs", "show", supDown, "--json")
	if err != nil {
		t.Fatalf("runs show --json: %v (%s)", err, errOut)
	}
	validateRunsShowDoc(t, out)
	var doc runsShowDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Superseded) == 0 && strings.Contains(out, `"superseded"`) {
		t.Errorf("an empty superseded is printed:\n%s", out)
	}
	return lines, doc.Superseded
}

func TestRunsShowSuperseded(t *testing.T) {
	const secret = "planted-value-for-redaction"
	t.Setenv(config.ReservedSecrets[config.AnthropicSecret], secret)
	f := newCloudFixture(t)
	seedSpec(t, f, firstRunSpec(supDown), false)
	supPut(t, f, supUp, 7, runstore.StatusRunning, published("api", "2.0.0-b"), published("web", "1.0.0-a"),
		published("cli", secret), published("bumped", "3.0.0-b"),
		runstore.Publication{Name: "broken", Version: "4.0.0-b", Status: runstore.PublicationFailed})
	supWait(t, f, []runstore.WaitsOn{
		supPin("api", "2.0.0-a", supUp),
		supPin("web", "1.0.0-a", supUp),
		supPin("cli", "5.0.0-a", supUp),
		supPin("bumped", "3.0.0-a", supUp),
		supPin("broken", "4.0.0-a", supUp),
		supPin("gone", "6.0.0-a", supUp),
	}, runstore.Bump{Name: "bumped", From: "3.0.0-a", To: "3.0.0", By: runstore.BumpByReleased})

	lines, sup := supShow(t)
	if want := []string{"Superseded: api 2.0.0-a by 2.0.0-b", "Superseded: cli 5.0.0-a by [REDACTED]"}; !slices.Equal(lines, want) {
		t.Errorf("lines = %q, want %q", lines, want)
	}
	if want := []SupersededPin{{"api", "2.0.0-a", "2.0.0-b"}, {"cli", "5.0.0-a", "[REDACTED]"}}; !slices.Equal(sup, want) {
		t.Errorf("superseded = %+v, want %+v", sup, want)
	}
}

func TestRunsShowSupersededByAFollowUp(t *testing.T) {
	f := newCloudFixture(t)
	seedSpec(t, f, firstRunSpec(supDown), false)
	supPut(t, f, supUp, 7, runstore.StatusSucceeded, published("api", "2.0.0-a"))
	supPut(t, f, supFollow, 7, runstore.StatusSucceeded, published("api", "2.0.0-b"))
	supWait(t, f, []runstore.WaitsOn{supPin("api", "2.0.0-a", supUp)})
	supFold(t, f)
	if lines, sup := supShow(t); !slices.Equal(lines, []string{"Superseded: api 2.0.0-a by 2.0.0-b"}) || len(sup) != 1 {
		t.Errorf("a follow-up's version: %q, %+v", lines, sup)
	}

	// The newest ready run is older than the one the pin came from.
	supPut(t, f, "20261031-103000-dd44", 7, runstore.StatusFailed, published("api", "2.0.0-c"))
	supWait(t, f, []runstore.WaitsOn{supPin("api", "2.0.0-c", "20261031-103000-dd44")})
	supFold(t, f)
	if lines, sup := supShow(t); len(lines) != 0 || len(sup) != 0 {
		t.Errorf("an older run supersedes: %q, %+v", lines, sup)
	}
}

// A later run on the same pull request that replaced the pin settles it.
func TestRunsShowSupersededBumpedLater(t *testing.T) {
	const later = "20261031-120000-ff66"
	f := newCloudFixture(t)
	seedSpec(t, f, firstRunSpec(supDown), false)
	supPut(t, f, supUp, 7, runstore.StatusRunning, published("api", "2.0.0-b"))
	supWait(t, f, []runstore.WaitsOn{supPin("api", "2.0.0-a", supUp)})
	entry := func(id, from string) runindex.Entry {
		return runindex.Entry{RunID: id, Slug: appSlug, PR: 9,
			Record: &runstore.Record{Bumped: []runstore.Bump{{Name: "api", From: from, To: "2.0.0", By: runstore.BumpByReleased}}}}
	}
	otherPR, otherRepo := entry(later, "2.0.0-a"), entry(later, "2.0.0-a")
	otherPR.PR, otherRepo.Slug = 10, mustSlug("github", "acme/lib")
	for name, tc := range map[string]struct {
		entry runindex.Entry
		want  int
	}{
		"another pull request": {otherPR, 1},
		"another repository":   {otherRepo, 1},
		"the pin":              {entry(later, "2.0.0-a"), 0},
		"another pin":          {entry(later, "1.0.0-a"), 1},
		"an earlier run":       {entry(supFollow, "2.0.0-a"), 1},
		"no record":            {runindex.Entry{RunID: later, Slug: appSlug, PR: 9}, 1},
	} {
		lsIndex(t, &indexFake{entries: []runindex.Entry{tc.entry}})
		if lines, sup := supShow(t); len(lines) != tc.want || len(sup) != tc.want {
			t.Errorf("%s: %q, %+v, want %d", name, lines, sup, tc.want)
		}
	}

	// A run that waits on nothing asks the index nothing.
	idx := &indexFake{}
	lsIndex(t, idx)
	supWait(t, f, nil)
	if supShow(t); len(idx.asked()) != 0 {
		t.Errorf("the index was asked %+v", idx.asked())
	}
}

// waits_on is the job's to write, so only its first entries are checked.
func TestRunsShowSupersededCapped(t *testing.T) {
	f := newCloudFixture(t)
	seedSpec(t, f, firstRunSpec(supDown), false)
	supPut(t, f, supUp, 7, runstore.StatusRunning, published("api", "2.0.0-b"))
	waits := slices.Repeat([]runstore.WaitsOn{supPin("api", "2.0.0-a", supUp)}, maxSupersededChecks)
	for extra, note := range map[int]bool{0: false, 3: true} {
		supWait(t, f, append(slices.Clone(waits), waits[:extra]...))
		out, errOut, err := execute(t, "runs", "show", supDown)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(out, "Superseded:"); got != maxSupersededChecks {
			t.Errorf("%d over the cap: %d lines, want %d", extra, got, maxSupersededChecks)
		}
		if strings.Contains(errOut, "3 more were not checked") != note {
			t.Errorf("%d over the cap: stderr %q", extra, errOut)
		}
	}
}

func TestRunsShowSupersededUnreadable(t *testing.T) {
	f := newCloudFixture(t)
	seedSpec(t, f, firstRunSpec(supDown), false)
	seedSpec(t, f, firstRunSpec(supUp), false)
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.WriteAll(context.Background(), "runs/"+appSlug+"/"+supUp+"/result.json", []byte("{"), nil); err != nil {
		t.Fatal(err)
	}
	unlisted := supPin("api", "2.0.0-a", supUp)
	unlisted.Repo = "acme/unlisted"
	supWait(t, f, []runstore.WaitsOn{supPin("api", "2.0.0-a", supUp), unlisted, supPin("api", "2.0.0-a", "20261031-080000-ee55")})
	if lines, sup := supShow(t); len(lines) != 0 || len(sup) != 0 {
		t.Errorf("an unreadable upstream: %q, %+v", lines, sup)
	}
}

// A caller with no role in the upstream's repository reads nothing of it.
func TestRunsShowSupersededNeedsARoleInTheUpstream(t *testing.T) {
	noAgentSession(t)
	f := newLaunchBudget(t, "off")
	rewriteConfigLine(t, appRepoEntry, appRepoEntry+"  acme/lib: { provider: github, base_branch: main, workflows: [web] }\n")
	libSlug := mustSlug("github", "acme/lib")
	seedSpec(t, f.cloudFixture, firstRunSpec(supDown), false)
	b, err := blob.OpenBucket(context.Background(), f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	spec, rec := firstRunSpec(supUp), prRecord(supUp, "", 7, 1)
	spec.Repo, rec.Repo = "acme/lib", "acme/lib"
	rec.Status, rec.Outcome, rec.Publications = runstore.StatusRunning, "", []runstore.Publication{published("api", "2.0.0-b")}
	s := runstore.Open(b, libSlug, supUp)
	if err := s.CreateTask(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if err := s.WriteRecord(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	pin := supPin("api", "2.0.0-a", supUp)
	pin.Repo = "acme/lib"
	supWait(t, f.cloudFixture, []runstore.WaitsOn{pin})
	if lines, _ := supShow(t); len(lines) != 1 {
		t.Fatalf("with no roster: %q, want the line", lines)
	}

	accessRunNode(t, f, userStored(t, accessViewer, accesslib.RoleViewer, accessRepoA))
	accessRunAs(t, accessViewer)
	if lines, sup := supShow(t); len(lines) != 0 || len(sup) != 0 {
		t.Errorf("a caller with no role in acme/lib reads its version: %q, %+v", lines, sup)
	}

	// The repository is judged once, however many versions come from it.
	judged := func(waits ...runstore.WaitsOn) (n int) {
		supWait(t, f.cloudFixture, waits)
		accessCallerLookup = func(context.Context) (string, error) { n++; return accessViewer, nil }
		if _, _, err := execute(t, "runs", "show", supDown); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if one, three := judged(pin), judged(pin, pin, pin); one != three {
		t.Errorf("one version asks for the caller %d times, three from the same repository %d", one, three)
	}
}
