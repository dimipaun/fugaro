package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"google.golang.org/api/option"
	run "google.golang.org/api/run/v2"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

const skipEntry = "tools"

// skipRig is a run asked to refine a spec of two profile jobs, both on the
// image of a source-built entry: records live under dir, the jobs the cloud
// lists under fake.
type skipRig struct {
	r    *initRun
	lc   *localcfg.Config
	c    *infra.Clients
	fake *gcpfake.Run
	dir  string
	spec infra.InstallationSpec
}

func newSkipRig(t *testing.T) *skipRig {
	t.Helper()
	dir := t.TempDir()
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Region: "us-east5", Bucket: "file://" + dir,
		ImageCatalog: unbuiltCat(builtEntry(skipEntry))}
	fake := gcpfake.NewRun(t)
	svc, err := run.NewService(t.Context(), option.WithEndpoint(fake.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	s := &skipRig{lc: lc, c: &infra.Clients{Run: svc}, fake: fake, dir: dir}
	s.spec.ProfileJobs = map[string]infra.ProfileJob{}
	for _, profile := range []string{"standard", "zeta"} {
		name := gcp.ProfileJobName(profile, skipEntry)
		s.spec.ProfileJobs[name] = infra.ProfileJob{Profile: profile, Entry: skipEntry, Job: name,
			Env: map[string]string{infra.ImageNameEnv: skipEntry}}
	}
	s.fresh(t)
	return s
}

// fresh is a new run over the same installation.
func (s *skipRig) fresh(t *testing.T) {
	t.Helper()
	cmd := NewRootCmd()
	out := &syncBuf{}
	cmd.SetOut(out)
	s.r = newInitRun(cmd, &initOptions{})
	s.r.setProject(s.lc)
}

func (s *skipRig) refine(t *testing.T) infra.InstallationSpec {
	t.Helper()
	return s.r.skipUnbuiltProfileJobs(t.Context(), s.c, s.lc, s.spec)
}

func (s *skipRig) build(t *testing.T) {
	t.Helper()
	key, err := gcp.CatalogRecordKey(skipEntry)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(s.dir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"entry":"`+skipEntry+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (s *skipRig) job(name, condition string) {
	labels := `{"` + gcp.LabelManaged + `":"` + gcp.ManagedValue + `","` + gcp.LabelProfile + `":"standard","` + gcp.LabelEntry + `":"` + skipEntry + `"}`
	body := `{"name":"projects/proj-1234/locations/us-east5/jobs/` + name + `","labels":` + labels
	if condition != "" {
		body += `,"terminalCondition":{"type":"Ready","state":"` + condition + `"}`
	}
	s.fake.SetJobJSON(name, body+`}`)
}

func (s *skipRig) warnings() string { return strings.Join(s.r.res.Warnings, "\n") }

func standardJob() string { return gcp.ProfileJobName("standard", skipEntry) }

func TestRefinedJobsSkipsAnUnbuiltEntry(t *testing.T) {
	s := newSkipRig(t)
	got := s.refine(t)
	if len(got.ProfileJobs) != 0 {
		t.Fatalf("the jobs of an entry no build produced stay planned: %v", got.ProfileJobs)
	}
	if len(s.spec.ProfileJobs) != 2 {
		t.Fatal("the caller's spec was changed in place")
	}
	want := "image tools not built: " + selfCommand() + " image build tools, then update"
	if w := s.warnings(); w != want {
		t.Errorf("warnings = %q, want %q", w, want)
	}
}

// The longest entry name is 40 characters: the line stays one short line.
func TestRefinedJobsLinesStayShortAtTheLongestEntry(t *testing.T) {
	long := strings.Repeat("e", 40)
	s := newSkipRig(t)
	s.lc.ImageCatalog = unbuiltCat(builtEntry(long), builtEntry("b"), builtEntry("c"))
	s.spec.ProfileJobs = map[string]infra.ProfileJob{}
	for _, e := range []string{long, "b", "c"} {
		s.spec.ProfileJobs["j-"+e] = infra.ProfileJob{Profile: "standard", Entry: e, Job: "j-" + e, Env: map[string]string{infra.ImageNameEnv: e}}
	}
	check := func(what string) {
		t.Helper()
		for _, w := range s.r.res.Warnings {
			if n := len("Warning: " + strings.ReplaceAll(w, selfCommand(), "fugaro")); n > 140 {
				t.Errorf("%s: %d characters: %q", what, n, w)
			}
		}
	}
	s.refine(t)
	check("unbuilt")
	s.fresh(t)
	s.lc.Bucket = "bogus-scheme://" + strings.Repeat("x", 200)
	s.refine(t)
	if len(s.r.res.Warnings) != 1 {
		t.Fatalf("warnings = %q", s.r.res.Warnings)
	}
	check("record read failed")
}

func TestRefinedJobsNoRunsBucketKeepsAPrebuiltEntry(t *testing.T) {
	s := newSkipRig(t)
	s.lc.Bucket, s.lc.RunsBucket = "", ""
	s.lc.ImageCatalog = unbuiltCat(builtEntry(skipEntry), config.Entry{Name: "pre", Source: config.Source{Kind: config.SourceImage}})
	s.spec.ProfileJobs["j-pre"] = infra.ProfileJob{Profile: "standard", Entry: "pre", Job: "j-pre", Env: map[string]string{infra.ImageNameEnv: "pre"}}
	got := s.refine(t)
	if _, ok := got.ProfileJobs["j-pre"]; !ok || len(got.ProfileJobs) != 1 {
		t.Fatalf("jobs = %v; want only the prebuilt entry's job kept", got.ProfileJobs)
	}
	if strings.Contains(s.warnings(), "image pre ") {
		t.Errorf("a prebuilt entry is named: %q", s.warnings())
	}
}

func TestRefinedJobsKeepsALiveJobWithNoRecord(t *testing.T) {
	s := newSkipRig(t)
	s.job(standardJob(), "CONDITION_SUCCEEDED")
	got := s.refine(t)
	if _, ok := got.ProfileJobs[standardJob()]; !ok || len(got.ProfileJobs) != 1 {
		t.Fatalf("jobs = %v, want the Ready job kept and its twin dropped", got.ProfileJobs)
	}
}

// A Ready job an earlier release deployed on the default entry's image stays on
// it, with its stamp, until the entry's own image is built (#7856).
func TestRefinedJobsKeepsALiveJobOnTheImageItRuns(t *testing.T) {
	s := newSkipRig(t)
	name := standardJob()
	job := s.spec.ProfileJobs[name]
	job.Image = "reg/catalog-tools:latest"
	s.spec.ProfileJobs[name] = job
	s.fake.SetJobJSON(name, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+name+`","labels":{"`+gcp.LabelManaged+`":"`+gcp.ManagedValue+`","`+gcp.LabelProfile+`":"standard","`+gcp.LabelEntry+`":"`+skipEntry+`"},`+
		`"terminalCondition":{"type":"Ready","state":"CONDITION_SUCCEEDED"},"template":{"template":{"containers":[{"image":"reg/team:2","env":[{"name":"`+infra.ImageNameEnv+`","value":"team"}]}]}}}`)
	got := s.refine(t).ProfileJobs[name]
	if got.Image != "reg/team:2" || got.Env[infra.ImageNameEnv] != "team" || got.Env[infra.LegacyImageEntryEnv] != "team" {
		t.Fatalf("job = %+v, want the image and stamp it runs", got)
	}
	if !strings.Contains(s.warnings(), "image tools not built") {
		t.Errorf("the missing build is not named: %q", s.warnings())
	}
	s.build(t)
	s.fresh(t)
	if got := s.refine(t).ProfileJobs[name]; got.Image != "reg/catalog-tools:latest" || got.Env[infra.ImageNameEnv] != skipEntry {
		t.Fatalf("job = %+v, want its own image once built", got)
	}
}

// A job kept on the default entry's image follows that entry to the release's
// own pin: an update leaves no job on the image of the release behind.
func TestRefinedJobsKeptOnTheDefaultFollowsItsNewPin(t *testing.T) {
	s := newSkipRig(t)
	s.lc.ImageCatalog = unbuiltCat(builtEntry(skipEntry), config.Entry{Name: "base", Default: true, Source: config.Source{Kind: config.SourceImage, Image: "reg/fugaro-base:0.55.0"}})
	name := standardJob()
	job := s.spec.ProfileJobs[name]
	job.Image = "reg/catalog-tools:latest"
	s.spec.ProfileJobs[name] = job
	s.fake.SetJobJSON(name, `{"name":"projects/proj-1234/locations/us-east5/jobs/`+name+`","labels":{"`+gcp.LabelManaged+`":"`+gcp.ManagedValue+`","`+gcp.LabelProfile+`":"standard","`+gcp.LabelEntry+`":"`+skipEntry+`"},`+
		`"terminalCondition":{"type":"Ready","state":"CONDITION_SUCCEEDED"},"template":{"template":{"containers":[{"image":"reg/fugaro-base:0.54.0","env":[{"name":"`+infra.LegacyImageEntryEnv+`","value":"base"}]}]}}}`)
	if got := s.refine(t).ProfileJobs[name]; got.Image != "reg/fugaro-base:0.55.0" || got.Env[infra.ImageNameEnv] != "base" {
		t.Fatalf("job = %+v, want the default entry's new pin under its stamp", got)
	}
}

func TestRefinedJobsDoesNotKeepAJobThatIsNotReady(t *testing.T) {
	s := newSkipRig(t)
	s.job(standardJob(), "CONDITION_FAILED")
	if got := s.refine(t); len(got.ProfileJobs) != 0 {
		t.Fatalf("a job that is not Ready stays planned: %v", got.ProfileJobs)
	}
}

func TestRefinedJobsPlansAsTodayWhenTheReadFails(t *testing.T) {
	t.Run("build records", func(t *testing.T) {
		s := newSkipRig(t)
		s.lc.Bucket = "bogus-scheme://x"
		got := s.refine(t)
		if len(got.ProfileJobs) != 2 {
			t.Fatalf("a failed record read dropped jobs: %v", got.ProfileJobs)
		}
		if w := s.warnings(); !(strings.Contains(w, "not read") && strings.Contains(w, "; jobs planned")) {
			t.Errorf("no warning: %q", w)
		}
		s.refine(t)
		s.refine(t)
		if n := len(s.r.res.Warnings); n != 1 {
			t.Errorf("the failed read was said %d times, want once per run", n)
		}
	})
	t.Run("job listing", func(t *testing.T) {
		s := newSkipRig(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"denied"}}`, http.StatusForbidden)
		}))
		t.Cleanup(srv.Close)
		svc, err := run.NewService(t.Context(), option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
		if err != nil {
			t.Fatal(err)
		}
		s.c = &infra.Clients{Run: svc}
		if got := s.refine(t); len(got.ProfileJobs) != 2 {
			t.Fatalf("a failed listing dropped jobs: %v", got.ProfileJobs)
		}
		if !strings.Contains(s.warnings(), "not listed") {
			t.Errorf("no warning: %q", s.warnings())
		}
	})
}

func deniedRun(t *testing.T) *infra.Clients {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"denied"}}`, http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	svc, err := run.NewService(t.Context(), option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	return &infra.Clients{Run: svc}
}

// The listing warning names the unbuilt entries only, and says itself once
// however many calls and however different their specs.
func TestRefinedJobsListingWarningNamesOnlyUnbuiltAndOnce(t *testing.T) {
	s := newSkipRig(t)
	s.lc.ImageCatalog = unbuiltCat(builtEntry(skipEntry), builtEntry("other"), builtEntry("zzbuilt"))
	s.build(t)
	key, err := gcp.CatalogRecordKey("zzbuilt")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(s.dir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"entry":"zzbuilt"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, e := range []string{"other", "zzbuilt"} {
		n := gcp.ProfileJobName("standard", e)
		s.spec.ProfileJobs[n] = infra.ProfileJob{Profile: "standard", Entry: e, Job: n, Env: map[string]string{infra.ImageNameEnv: e}}
	}
	s.c = deniedRun(t)
	s.refine(t)
	only := s.spec
	only.ProfileJobs = map[string]infra.ProfileJob{}
	n := gcp.ProfileJobName("standard", "other")
	only.ProfileJobs[n] = s.spec.ProfileJobs[n]
	s.r.skipUnbuiltProfileJobs(t.Context(), s.c, s.lc, only)
	s.refine(t)
	if len(s.r.res.Warnings) != 1 {
		t.Fatalf("warnings = %q, want one", s.r.res.Warnings)
	}
	if w := s.warnings(); !strings.Contains(w, "jobs of other not listed") || strings.Contains(w, "zzbuilt") || strings.Contains(w, skipEntry) {
		t.Errorf("warning = %q, want the unbuilt entry only", w)
	}
}

func TestRefinedJobsRunAPIOffCountsNoLiveJob(t *testing.T) {
	s := newSkipRig(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Cloud Run Admin API has not been used in project 111 before or it is disabled.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"SERVICE_DISABLED","domain":"googleapis.com","metadata":{"service":"run.googleapis.com","consumer":"projects/111"}}]}}`))
	}))
	t.Cleanup(srv.Close)
	svc, err := run.NewService(t.Context(), option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	s.c = &infra.Clients{Run: svc}
	if got := s.refine(t); len(got.ProfileJobs) != 0 {
		t.Fatalf("a disabled Cloud Run API kept jobs planned: %v", got.ProfileJobs)
	}
	if strings.Contains(s.warnings(), "not read") {
		t.Errorf("a disabled API is a failed read: %q", s.warnings())
	}
}

func TestRefinedJobsNoRunsBucketCountsUnbuilt(t *testing.T) {
	s := newSkipRig(t)
	s.lc.Bucket, s.lc.RunsBucket = "", ""
	if got := s.refine(t); len(got.ProfileJobs) != 0 {
		t.Fatalf("with no runs bucket named the jobs stay planned: %v", got.ProfileJobs)
	}
	if strings.Contains(s.warnings(), "not read") {
		t.Errorf("a missing bucket is a failed read: %q", s.warnings())
	}
}

func TestRefinedJobsPlansTheJobOnceBuilt(t *testing.T) {
	s := newSkipRig(t)
	before := s.refine(t)
	s.build(t)
	s.fresh(t)
	after := s.refine(t)
	if len(before.ProfileJobs) != 0 || len(after.ProfileJobs) != 2 {
		t.Fatalf("before %d jobs, after %d; want 0 then 2", len(before.ProfileJobs), len(after.ProfileJobs))
	}
	a, _ := json.Marshal(before.ProfileJobs)
	b, _ := json.Marshal(after.ProfileJobs)
	if string(a) == string(b) {
		t.Error("the tfvars did not change once the image was built, so the fingerprint would not")
	}
	if s.warnings() != "" {
		t.Errorf("a built entry warns: %q", s.warnings())
	}
}

func TestRefinedJobsReadsOncePerRun(t *testing.T) {
	s := newSkipRig(t)
	var lists atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		lists.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	svc, err := run.NewService(t.Context(), option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	s.c = &infra.Clients{Run: svc}
	var opens atomic.Int32
	prev := openRecordBucket
	openRecordBucket = func(ctx context.Context, u string) (*blobx.Bucket, error) { opens.Add(1); return prev(ctx, u) }
	t.Cleanup(func() { openRecordBucket = prev })
	for range 4 {
		s.refine(t)
	}
	if opens.Load() != 1 || lists.Load() != 1 {
		t.Errorf("record reads = %d, listings = %d; want one of each per run", opens.Load(), lists.Load())
	}
	if n := len(s.r.res.Warnings); n != 1 {
		t.Errorf("the line was printed %d times", n)
	}
}

func TestUnbuiltEntryNamedOnce(t *testing.T) {
	t.Run("the switch's line first", func(t *testing.T) {
		s := newSkipRig(t)
		if !s.r.nameUnbuiltOnce(skipEntry) {
			t.Fatal("the first naming was refused")
		}
		s.refine(t)
		if w := s.warnings(); w != "" {
			t.Errorf("the entry was named a second time: %q", w)
		}
		if s.r.nameUnbuiltOnce(skipEntry) {
			t.Error("a third line may name it")
		}
	})
	t.Run("the converge's line first", func(t *testing.T) {
		s := newSkipRig(t)
		s.refine(t)
		if s.r.nameUnbuiltOnce(skipEntry) {
			t.Error("the switch would name an entry the converge already named")
		}
	})
	t.Run("another entry is its own line", func(t *testing.T) {
		s := newSkipRig(t)
		s.r.nameUnbuiltOnce("other")
		s.refine(t)
		if s.warnings() == "" {
			t.Error("naming another entry silenced this one")
		}
	})
}
