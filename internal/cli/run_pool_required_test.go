package cli

//fugaro:labels run

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/task"
)

func TestChainRequiresPool(t *testing.T) {
	pool := routing.Source{Kind: routing.KindLauncherPool}
	key := routing.Source{Kind: routing.KindAnthropic, Admit: []string{"acme/app"}}
	mixed := routing.Table{{Match: "claude-*", Chain: []routing.Source{pool, key}}}
	two := routing.Table{{Match: "claude-a", Chain: []routing.Source{pool, key}}, {Match: "claude-b", Chain: []routing.Source{pool}}}
	for name, tc := range map[string]struct {
		table  routing.Table
		models []string
		repo   string
		want   bool
	}{
		"pool only":        {routing.Table{{Match: "claude-*", Chain: []routing.Source{pool}}}, []string{"claude-a"}, "acme/app", true},
		"fallback":         {mixed, []string{"claude-a"}, "acme/app", false},
		"admit is ignored": {mixed, []string{"claude-a"}, "acme/other", false},
		"one of two":       {two, []string{"claude-a", "claude-b"}, "acme/app", true},
		"no models":        {two, nil, "acme/app", false},
	} {
		if got := chainRequiresPool(tc.table, tc.models, tc.repo); got != tc.want {
			t.Errorf("%s: chainRequiresPool = %v, want %v", name, got, tc.want)
		}
	}
}

const poolOnlyTable = "model_routing:\n  - {match: \"claude-*\", chain: [{kind: launcher-pool}]}\ncrafts:\n  coder: {model: claude-sonnet-5-5}\n"

func poolOnlyRig(t *testing.T) *slipLaunchRig {
	t.Helper()
	return newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		f.appendConfig(t, poolOnlyTable)
		projectJobCheckoutYAML(t, cascadeLaunchYAML)
	})
}

// refused launches with the grant answered by answer and holds the launch to
// failing with want, starting nothing and releasing its claim.
func (r *slipLaunchRig) refused(t *testing.T, want string, answer func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error)) {
	t.Helper()
	prev := slipGrant
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		r.req, r.calls = req, r.calls+1
		return answer(req)
	}
	t.Cleanup(func() { slipGrant = prev })
	_, err := launchRun(context.Background(), r.env, appSlug, r.spec, time.Now())
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("the launch answered %v, want a refusal saying %q", err, want)
	}
	if r.rec.env != nil {
		t.Errorf("a refused launch started an execution with %v", r.rec.env)
	}
	// A claim left behind would answer the retry "already-launched".
	res, err := launchRun(context.Background(), r.env, appSlug, r.spec, time.Now())
	if err == nil {
		t.Errorf("the retry answered %+v, want the refusal again: the claim is released", res)
	}
}

func TestALaunchThatNeedsAPoolNeverStartsWithoutASlip(t *testing.T) {
	const line = "you have no pool: add your token with fugaro accounts add, or check fugaro accounts pool ls and designate one"
	granted := func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	}
	fails := func(err error) func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
			return credsvc.SlipGrantResponse{}, err
		}
	}
	for name, tc := range map[string]struct {
		setup  func(*testing.T, *slipLaunchRig)
		answer func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error)
		want   string
	}{
		"no pool":      {answer: fails(&noPoolError{line}), want: line},
		"grant failed": {answer: fails(errors.New("the service could not be reached")), want: "got no slip: the service could not be reached"},
		"route absent": {answer: fails(fmt.Errorf("%w: 404", errSlipRouteAbsent)), want: "run fugaro update"},
		"unusable id":  {answer: fails(nil), want: "no usable slip id"},
		"names unreadable": {setup: func(t *testing.T, r *slipLaunchRig) {
			r.env.lc.Crafts.Review.Access = "someone-elses-key"
		}, answer: granted, want: "crafts.review.access"},
	} {
		t.Run(name, func(t *testing.T) {
			r := poolOnlyRig(t)
			if tc.setup != nil {
				tc.setup(t, r)
			}
			r.refused(t, tc.want, tc.answer)
		})
	}
}

// A launch that requires a pool and has nothing to ask a slip of is refused.
func TestANeededPoolWithNoSlipToAskForIsRefused(t *testing.T) {
	r := poolOnlyRig(t)
	served := []string{envCredentialsServiceURL + "=" + launchCredsURL}
	for want, tc := range map[string]struct {
		env            []string
		deployedReview bool
	}{
		"a review-only job gets none": {served, true},
		"has no credentials service":  {nil, false},
	} {
		_, err := launchSlipEnv(context.Background(), r.env, r.spec, appSlug, "a@p.iam.gserviceaccount.com", tc.env, tc.deployedReview)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("launchSlipEnv answered %v, want a refusal saying %q", err, want)
		}
	}
}

func TestANeededPoolIsSaidToTheService(t *testing.T) {
	r := poolOnlyRig(t)
	r.launch(t, func(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	})
	if !r.req.PoolRequired {
		t.Errorf("the grant call asked %+v, want pool_required", r.req)
	}
}

func TestAResumeSendsNoPoolRequired(t *testing.T) {
	r := poolOnlyRig(t)
	r.spec.Resumes = "20261110-090000-abcd"
	prev := slipGrant
	t.Cleanup(func() { slipGrant = prev })
	slipGrant = func(_ context.Context, _ string, req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
		r.req, r.calls = req, r.calls+1
		return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
	}
	if _, err := runSlipEnv(context.Background(), r.env, r.spec, appSlug, "a@p.iam.gserviceaccount.com", launchCredsURL); err != nil {
		t.Fatal(err)
	}
	if r.calls != 1 || r.req.PoolRequired {
		t.Errorf("a resume made %d calls with %+v, want one with no pool_required", r.calls, r.req)
	}
}

func TestTheGrantCallReadsAPoolRefusal(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(credsvc.StatusRequestRefused)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	prev := slipIdentity
	slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: fakeLauncherToken}, nil }
	t.Cleanup(func() { slipIdentity = prev })
	req := credsvc.SlipGrantRequest{Slug: appSlug, PoolRequired: true}

	body = `{"error":"no_pool","message":"you have no pool: add one"}`
	_, err := slipGrantOverService(context.Background(), srv.URL, req)
	var none *noPoolError
	if !errors.As(err, &none) || none.line != "you have no pool: add one" {
		t.Errorf("a no_pool answer read as %v, want the service's line", err)
	}
	// What a service of the release before answers to the new member.
	body = `{"error":"request_refused","message":"refused: the body is not one JSON object of this route's fields"}`
	if _, err := slipGrantOverService(context.Background(), srv.URL, req); !errors.Is(err, errSlipRouteAbsent) {
		t.Errorf("an older service's answer read as %v, want the version skew", err)
	}
}

// serveRepoFile answers the forge's read of the repository's file.
func serveRepoFile(t *testing.T, yaml string, err error) {
	t.Helper()
	prev := readRepoConfigAtRef
	readRepoConfigAtRef = func(context.Context, *cloudEnv, string, string) ([]byte, error) { return []byte(yaml), err }
	t.Cleanup(func() { readRepoConfigAtRef = prev })
}

func grantSlip(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
	return credsvc.SlipGrantResponse{Slip: fakeSlipID, MaxRuntimeSeconds: req.MaxRuntimeSeconds}, nil
}

// With no checkout the slip is asked for from the file at the forge, and names
// what a launch from a checkout names, whatever the file writes.
func TestASlipWithNoCheckoutNamesWhatACheckoutNames(t *testing.T) {
	ask := func(t *testing.T, yaml string) credsvc.SlipGrantRequest {
		r := poolOnlyRig(t)
		if yaml != "" {
			serveRepoFile(t, yaml, nil)
			t.Chdir(t.TempDir())
		}
		if env := r.launch(t, grantSlip); !slices.Contains(env, envSlip+"="+fakeSlipID) {
			t.Fatalf("the launch handed the job %v, want its slip", env)
		}
		return r.req
	}
	want := ask(t, "")
	if !want.PoolRequired || len(want.Credentials) == 0 || !slices.Equal(want.Sources, []creds.GrantSource{{Kind: string(routing.KindLauncherPool)}}) {
		t.Fatalf("a launch from a checkout asked %+v", want)
	}
	const model = "  model: claude-sonnet-5-5\n"
	written := strings.Replace(cascadeLaunchYAML, model, "  model: other-model\n  crafts:\n    coder: { access: file-key, model: other-model }\n", 1)
	if written == cascadeLaunchYAML {
		t.Fatal("the fixture writes no agent.model")
	}
	for name, yaml := range map[string]string{"plain": cascadeLaunchYAML, "a file that writes an access and a model": written} {
		if got := ask(t, yaml); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: asked %+v, want %+v", name, got, want)
		}
	}
}

func TestPoolRequiredWithAnUnreadableFileAnswersAsBefore(t *testing.T) {
	ask := func(t *testing.T, r *slipLaunchRig) ([]string, error) {
		serveRepoFile(t, "", errors.New("the forge did not answer"))
		t.Chdir(t.TempDir())
		return runSlipEnv(context.Background(), r.env, r.spec, appSlug, "a@p.iam.gserviceaccount.com", launchCredsURL)
	}
	if _, err := ask(t, poolOnlyRig(t)); err == nil || !strings.Contains(err.Error(), "fugaro.yaml cannot be read at this run's ref") {
		t.Errorf("a launch that needs a pool answered %v, want the refusal", err)
	}
	r := newSlipLaunchRig(t)
	if env, err := ask(t, r); err != nil || env != nil || !strings.Contains(r.warned.String(), "fugaro.yaml cannot be read at this run's ref") {
		t.Errorf("a launch that needs none answered %v, %v saying %q, want no slip and the warning", env, err, r.warned)
	}
}

// poolOnlyNoModel is a pool-only installation whose own config names no model:
// only the repository's file does.
func poolOnlyNoModel(t *testing.T, table string) *slipLaunchRig {
	t.Helper()
	return newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		f.appendConfig(t, "model_routing:\n"+table)
		projectJobCheckoutYAML(t, cascadeLaunchYAML)
	})
}

const poolOnlyRoute = "  - {match: \"claude-*\", chain: [{kind: launcher-pool}]}\n"

// The daemon launches with no checkout, and the project layer's models resolve
// only over the file at the ref: a pool-only launch still gets its slip (#7365).
func TestALaunchWithNoCheckoutReadsItsModelsAtTheRef(t *testing.T) {
	r := poolOnlyNoModel(t, poolOnlyRoute)
	layer := "version: 1\nproject: aurora\ngcp_project: proj-1234\ndefaults:\n  agent:\n    models:\n      coder: claude-sonnet-5-5\n"
	r.spec.ProjectLayer = &task.ProjectLayer{SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(layer))), YAML: layer}
	// A layer applies to a file that names its project and GCP project.
	serveRepoFile(t, strings.Replace(cascadeLaunchYAML, "project: aurora\n", "project: aurora\ngcp_project: proj-1234\n", 1), nil)
	t.Chdir(t.TempDir())
	if env := r.launch(t, grantSlip); !slices.Contains(env, envSlip+"="+fakeSlipID) {
		t.Fatalf("the launch handed the job %v and said %q, want its slip", env, r.warned)
	}
	if !r.req.PoolRequired || !slices.Equal(r.req.Sources, []creds.GrantSource{{Kind: string(routing.KindLauncherPool)}}) {
		t.Errorf("the grant call asked %+v, want the launcher's pool, required", r.req)
	}
}

// With no model known, a launch is refused where the table has no other source,
// and starts with no slip and a warning where it may have one.
func TestALaunchThatKnowsNoModelIsRefusedOnAPoolOnlyTable(t *testing.T) {
	ask := func(t *testing.T, table string) (*slipLaunchRig, []string, error) {
		r := poolOnlyNoModel(t, table)
		serveRepoFile(t, "", errors.New("the forge did not answer"))
		t.Chdir(t.TempDir())
		env, err := runSlipEnv(context.Background(), r.env, r.spec, appSlug, "a@p.iam.gserviceaccount.com", launchCredsURL)
		return r, env, err
	}
	var held *noSlipError
	if _, _, err := ask(t, poolOnlyRoute); !errors.As(err, &held) {
		t.Errorf("a pool-only table answered %v, want the refusal the daemon holds the launch on", err)
	}
	r, env, err := ask(t, poolOnlyRoute+"  - {match: \"other-*\", chain: [{kind: anthropic}]}\n")
	if err != nil || env != nil || !strings.Contains(r.warned.String(), "without a slip") {
		t.Errorf("a table with another source answered %v, %v saying %q, want no slip and the warning", env, err, r.warned)
	}
}

// The service refuses every call of a slip that covers no source, so a launch
// that can name none keeps the project's own sources by asking for no slip.
func TestASlipThatWouldCoverNoSourceIsNotAskedFor(t *testing.T) {
	r := poolOnlyNoModel(t, "  - {match: \"other-*\", chain: [{kind: launcher-pool}, {kind: anthropic}]}\n")
	serveRepoFile(t, cascadeLaunchYAML, nil)
	t.Chdir(t.TempDir())
	env, err := runSlipEnv(context.Background(), r.env, r.spec, appSlug, "a@p.iam.gserviceaccount.com", launchCredsURL)
	if err != nil || env != nil || !strings.Contains(r.warned.String(), "no source of its models") {
		t.Errorf("answered %v, %v saying %q, want no slip and the warning", env, err, r.warned)
	}
}

const gonePoolTable = "model_routing:\n  - {match: \"claude-*\", chain: [{kind: launcher-pool}, {kind: pool, pool: subscription}]}\ncrafts:\n  coder: {model: claude-sonnet-5-5}\n"

// gonePoolRig is a launch whose routing names a pool the policy does not hold.
func gonePoolRig(t *testing.T, table string) *slipLaunchRig {
	t.Helper()
	return newSlipLaunchRigOver(t, func(t *testing.T, f *launchBudgetFixture) {
		f.appendConfig(t, table)
		projectJobCheckoutYAML(t, cascadeLaunchYAML)
	})
}

func refusePools(req credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
	for _, s := range req.Sources {
		if s.Pool != "" {
			return credsvc.SlipGrantResponse{}, errors.New("the installation's credentials service refused the grant call (400)")
		}
	}
	return grantSlip(req)
}

func TestARunLeftOnlyAGonePoolIsNotStarted(t *testing.T) {
	gonePoolRig(t, gonePoolTable).refused(t, `the pool "subscription" is not published; ask an operator to check the routing`, refusePools)
}

// Another source that needs no slip keeps the launch going, with the warning.
func TestAGonePoolBesideAnotherSourceStillLaunches(t *testing.T) {
	r := gonePoolRig(t, strings.Replace(gonePoolTable, "pool: subscription}", "pool: subscription}, {kind: anthropic, admit: [acme/app]}", 1))
	r.launch(t, refusePools)
	if !strings.Contains(r.warned.String(), "slip was not granted") {
		t.Errorf("the launch said %q, want the warning", r.warned)
	}
}

// A review never calls its coder, so only a gone pool of the reviewer's stops it.
func TestAReviewIsNotRefusedOverItsCodersGonePool(t *testing.T) {
	r := gonePoolRig(t, "model_routing:\n"+
		"  - {match: \"claude-sonnet-*\", chain: [{kind: launcher-pool}, {kind: pool, pool: subscription}]}\n"+
		"  - {match: \"claude-opus-*\", chain: [{kind: launcher-pool}, {kind: pool, pool: subscription}, {kind: anthropic, admit: [acme/app]}]}\n")
	// As on a machine whose own config states the crafts it published.
	crafts := config.Crafts{Coder: config.Craft{Model: "claude-sonnet-5-5"}, SeniorReview: config.Craft{Model: "claude-opus-5-5"}}
	p, _, err := r.env.policy.read(t.Context(), r.env.lc)
	if err != nil {
		t.Fatal(err)
	}
	p.Crafts, r.env.lc.Crafts = &crafts, crafts
	text, _ := recipe.CatalogText("review-only")
	r.spec.Recipe = &task.Recipe{Name: "review-only", Source: string(recipe.SourceCatalog), YAML: string(text)}
	r.launch(t, refusePools)
	if !strings.Contains(r.warned.String(), "slip was not granted") {
		t.Errorf("the launch said %q, want the warning", r.warned)
	}
}

// A refused slip over the published config reads it again and asks once more.
func TestARefusedSlipIsAskedAgainOverTheNewRouting(t *testing.T) {
	r := gonePoolRig(t, gonePoolTable)
	r.env.lc.MarkPublished()
	r.f.run.AddServiceURI(infra.CredentialsServiceName, launchCredsURL)
	prev := sharedFetch
	t.Cleanup(func() { sharedFetch = prev })
	reads := 0
	sharedFetch = func(ctx context.Context, _ func(string) string, _ time.Time, _, _ string) (*localcfg.Config, string, error) {
		if reads++; !skipsFreshCache(ctx) {
			t.Error("the second read may answer from the cache")
		}
		now := *r.env.lc
		now.ModelRouting = routing.Table{{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindLauncherPool}}}}
		return &now, "", nil
	}
	if env := r.launch(t, refusePools); !slices.Contains(env, envSlip+"="+fakeSlipID) {
		t.Errorf("the launch handed the job %v, want its slip", env)
	}
	if r.calls != 2 || reads != 1 || !r.req.PoolRequired {
		t.Errorf("%d grant calls and %d reads, the last asking %+v; want 2, 1 and pool_required", r.calls, reads, r.req)
	}
}

// The second ask is over the whole new config: a coder model published with its
// route is the one the slip covers.
func TestARefusedSlipIsAskedAgainOverTheNewCrafts(t *testing.T) {
	r := gonePoolRig(t, gonePoolTable)
	r.env.lc.MarkPublished()
	r.f.run.AddServiceURI(infra.CredentialsServiceName, launchCredsURL)
	prev := sharedFetch
	t.Cleanup(func() { sharedFetch = prev })
	sharedFetch = func(context.Context, func(string) string, time.Time, string, string) (*localcfg.Config, string, error) {
		now := *r.env.lc
		now.Crafts.Coder.Model = "new/coder"
		now.ModelRouting = routing.Table{
			{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindLauncherPool}}},
			{Match: "new/*", Chain: []routing.Source{{Kind: routing.KindAnthropic, Admit: []string{"acme/app"}}}},
		}
		return &now, "", nil
	}
	r.launch(t, refusePools)
	if want := (creds.GrantSource{Kind: string(routing.KindAnthropic)}); !slices.Contains(r.req.Sources, want) {
		t.Errorf("the last ask covers %+v, want the new coder's %+v among them", r.req.Sources, want)
	}
}

// Only a launch over the published config has another one to read: an edit of a
// local file is the next launch's.
func TestARefusedSlipOverALocalFileReadsNothingAgain(t *testing.T) {
	r := gonePoolRig(t, gonePoolTable)
	r.f.rewriteConfig(t, ", {kind: pool, pool: subscription}", "")
	r.refused(t, "is not published", refusePools)
}

// Gone is judged by the policy as it stands, not by the launch's first read.
func TestAGonePoolIsJudgedByTheCurrentPolicy(t *testing.T) {
	r := gonePoolRig(t, gonePoolTable)
	p, _, err := r.env.policy.read(t.Context(), r.env.lc)
	if err != nil {
		t.Fatal(err)
	}
	p.CraftPools = []config.Pool{{Name: "subscription"}}
	r.refused(t, "is not published", refusePools)
}

// A live pool beside a gone one still serves the run.
func TestALivePoolBesideAGoneOneStillLaunches(t *testing.T) {
	r := gonePoolRig(t, strings.Replace(gonePoolTable, "pool: subscription}", "pool: subscription}, {kind: pool, pool: live}", 1))
	publishPools(t, r.f.db, "live")
	r.launch(t, refusePools)
	if !strings.Contains(r.warned.String(), "slip was not granted") {
		t.Errorf("the launch said %q, want the warning", r.warned)
	}
}

// What the service says of the launcher's own pool is what they can fix.
func TestAGonePoolHidesNoBetterRefusal(t *testing.T) {
	for want, refusal := range map[string]error{
		"you have no pool": &noPoolError{"you have no pool"},
		"--pool NAME":      &multiplePoolsError{pools: []string{"a", "b"}},
	} {
		gonePoolRig(t, gonePoolTable).refused(t, want, func(credsvc.SlipGrantRequest) (credsvc.SlipGrantResponse, error) {
			return credsvc.SlipGrantResponse{}, refusal
		})
	}
}

// publishPools publishes a policy holding these pools.
func publishPools(t *testing.T, db *gcpfake.RTDB, names ...string) {
	t.Helper()
	var node map[string]any
	if err := json.Unmarshal([]byte(projectJobPolicy), &node); err != nil {
		t.Fatal(err)
	}
	var pools []any
	for _, name := range names {
		pools = append(pools, map[string]any{"name": name, "owner": "test@example.com", "strategy": "round-robin", "members": []any{}})
	}
	node["craft_pools"] = pools
	db.Set(projectpolicy.PathShared(), node)
}
