package credsvc

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/routing"
)

// D4762, D4770: the grant refuses two pools with no designation and pins the
// one pool it resolved.

const twoPoolsLine = "you have 2 pools of your own: choose one with fugaro accounts pool designate POOL"

func launcherPoolSource() creds.GrantSource {
	return creds.GrantSource{Kind: string(routing.KindLauncherPool)}
}

func grantedSlip(t *testing.T, s *slips, answer []byte) creds.Slip {
	t.Helper()
	var got SlipGrantResponse
	if err := json.Unmarshal(answer, &got); err != nil {
		t.Fatal(err)
	}
	return s.slip(t, got.Slip)
}

func TestGrantRefusesTwoPoolsWithNoDesignation(t *testing.T) {
	s := personalGrantSvc(t, nil)
	me := routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub}
	declarePersonal(t, s, me, "one", testPoolCredential)
	declarePersonal(t, s, me, "two", testPoolCredential)
	_, answer := personalGrant(t, s, s.launcherBearer(), "", launcherPoolSource())
	if !strings.Contains(string(answer), twoPoolsLine) {
		t.Errorf("the refusal reads %s, want it to say %q", answer, twoPoolsLine)
	}
	if strings.Contains(string(answer), requestRefused) {
		t.Errorf("the refusal carries the generic prefix: %s", answer)
	}
	if ids := s.slipIDs(t); len(ids) != 0 {
		t.Errorf("a refused grant wrote slips %v", ids)
	}
}

func TestGrantServesOnePoolWithNoDesignation(t *testing.T) {
	s := personalGrantSvc(t, nil)
	declarePersonal(t, s, routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub}, "solo", testPoolCredential)
	if resp, answer := personalGrant(t, s, s.launcherBearer(), "", launcherPoolSource()); resp.StatusCode != http.StatusOK {
		t.Fatalf("the grant is answered %d, want 200: %s", resp.StatusCode, answer)
	}
}

func TestGrantPinsTheResolvedPool(t *testing.T) {
	s := personalGrantSvc(t, nil)
	declarePersonal(t, s, routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub}, "solo", testPoolCredential)
	resp, answer := personalGrant(t, s, s.launcherBearer(), "", launcherPoolSource())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the grant is answered %d: %s", resp.StatusCode, answer)
	}
	if sl := grantedSlip(t, s, answer); sl.ResolvedPool != "solo" || sl.NamedPool != "" {
		t.Errorf("the slip pins %q over named %q, want %q over none", sl.ResolvedPool, sl.NamedPool, "solo")
	}
}

func TestADesignationIsNotPinned(t *testing.T) {
	s := personalGrantSvc(t, nil)
	me := routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub}
	declarePersonal(t, s, me, "one", testPoolCredential)
	declarePersonal(t, s, me, "two", testPoolCredential)
	d := routing.Designation{Principal: me, Project: testProject, Pool: "one"}
	if err := creds.WriteDesignation(context.Background(), s.server.cfg.DB.(creds.DB), d); err != nil {
		t.Fatal(err)
	}
	resp, answer := personalGrant(t, s, s.launcherBearer(), "", launcherPoolSource())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a designated launcher with two pools is answered %d, want 200: %s", resp.StatusCode, answer)
	}
	if sl := grantedSlip(t, s, answer); sl.ResolvedPool != "" {
		t.Errorf("the slip pins %q, want a designation read per call", sl.ResolvedPool)
	}
}

func TestGrantKeepsAResumesPool(t *testing.T) {
	const pausedRun, resumedRun = "20261120-090000-abcd", "20261120-120000-beef"
	s := newPauses(t, nil)
	s.writePause(t, s.slug, pausedRun, creds.Pause{
		Launcher: personLauncher, ResolvedPool: "solo", Chain: pausedRun,
		ResumeAt: s.now.Add(-time.Minute).UnixMilli(), PausedSeconds: 1800,
	})
	pools := &recordingPools{pool: "solo"}
	designatePools(t, pools)
	resp, body := s.resumeAs(t, resumeBody(t, s.slug, resumedRun, pausedRun), s.launcherToken())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the resume is answered %d: %s", resp.StatusCode, body)
	}
	sl := s.slip(t, grantAnswer(t, body).Slip)
	if sl.ResolvedPool != "solo" || sl.NamedPool != "" || pools.named != "solo" {
		t.Errorf("the resumed slip pins %q (named %q, asked for %q), want %q pinned and asked for", sl.ResolvedPool, sl.NamedPool, pools.named, "solo")
	}
}

func TestASecondPoolMidRunKeepsThePinnedPool(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	s.declares(t, lpLauncher(), "solo", testPoolCredential)
	b := lpBinding(lpLauncher(), lpCoverage(), "")
	b.slip.ResolvedPool = "solo"
	s.declares(t, lpLauncher(), "second", testPoolCredential)
	if step, kept := lpStep(s.walk(t, callBody("pin-second"), b)); !kept || !step.personal || step.name.Name != "solo" {
		t.Errorf("the step is %+v (kept %v), want the pinned pool %q", step, kept, "solo")
	}
	// An unpinned slip meets the second pool and is refused at the call.
	_, _, err := s.lookup(t, lpLauncher())
	if err == nil {
		t.Error("an unpinned lookup with two pools was not refused")
	}
}

func TestAPinnedPoolNeverShadowsAPublishedName(t *testing.T) {
	s := newLauncherPools(t, true, lpPools()...)
	s.declares(t, lpLauncher(), lpOtherPool, testPoolCredential)
	b := lpBinding(lpLauncher(), lpCoverage(), "")
	b.slip.ResolvedPool = lpOtherPool
	if step, kept := lpStep(s.walk(t, callBody("pin-shadow"), b)); kept && step.personal {
		t.Errorf("the walk served a personal pool named %q that the node holds", lpOtherPool)
	}
}

func TestAPinnedPoolSurvivesAPauseAndResume(t *testing.T) {
	s := newPauses(t, nil)
	sl := s.claimedSlip(t, 3600, testSlipCredential)
	s.db.Set(creds.PathSlip(sl.id)+"/resolved_pool", json.RawMessage(`"solo"`))
	s.pauseOK(t, sl)
	rec, found := s.record(t, s.slug, s.run)
	if !found || rec.ResolvedPool != "solo" {
		t.Fatalf("the pause record is %+v (found %v), want the slip's pinned pool %q", rec, found, "solo")
	}
}

func TestASlipWithoutAPinResolvesPerCall(t *testing.T) {
	s := newPauses(t, nil)
	sl := s.claimedSlip(t, 3600, testSlipCredential)
	s.pauseOK(t, sl)
	if rec, found := s.record(t, s.slug, s.run); !found || rec.ResolvedPool != "" {
		t.Fatalf("the pause record is %+v (found %v), want no pin for a slip with none", rec, found)
	}
}

func TestGrantNeverPinsANameTheNodeHolds(t *testing.T) {
	s := personalGrantSvc(t, lpPools())
	declarePersonal(t, s, routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub}, lpSharedPool, testPoolCredential)
	resp, answer := personalGrant(t, s, s.launcherBearer(), "", launcherPoolSource())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the grant is answered %d: %s", resp.StatusCode, answer)
	}
	if sl := grantedSlip(t, s, answer); sl.ResolvedPool != "" {
		t.Errorf("the slip pins %q, a name the node holds", sl.ResolvedPool)
	}
}

func requiredPoolGrant(t *testing.T, s *slips, named string) (*http.Response, []byte) {
	t.Helper()
	return s.grantWith(t, s.launcherBearer(), mustBody(t, SlipGrantRequest{
		Slug: s.slug, Run: s.run, Account: testJobSA, MaxRuntimeSeconds: 3600,
		Sources: []creds.GrantSource{launcherPoolSource()}, NamedPool: named, PoolRequired: true,
	}))
}

func TestGrantRefusesARequiredPoolThatIsMissing(t *testing.T) {
	me := routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub}
	for name, setup := range map[string]func(*testing.T, *slips){
		"no pool":        func(*testing.T, *slips) {},
		"one empty pool": func(t *testing.T, s *slips) { declarePersonal(t, s, me, "solo") },
		"dangling designation": func(t *testing.T, s *slips) {
			declarePersonal(t, s, me, "solo", testPoolCredential)
			d := routing.Designation{Principal: me, Project: testProject, Pool: "gone"}
			if err := creds.WriteDesignation(context.Background(), s.server.cfg.DB.(creds.DB), d); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := personalGrantSvc(t, nil)
			setup(t, s)
			resp, answer := requiredPoolGrant(t, s, "")
			e, err := ReadWireError(resp.StatusCode, answer)
			if err != nil {
				t.Fatalf("ReadWireError: %v: %s", err, answer)
			}
			if resp.StatusCode != StatusRequestRefused || e.Error != ErrorNoPool || e.Message != noPoolLine {
				t.Errorf("the grant is answered %d %q %q", resp.StatusCode, e.Error, e.Message)
			}
			lines := auditLines(t, s.audit)
			if len(lines) != 1 {
				t.Fatalf("wrote %d audit lines, want one: %v", len(lines), lines)
			}
			wantSlipLine(t, lines[0], PurposeSlipGrant, ErrorNoPool, map[string]any{
				"caller": testLauncherAccount, "run": "", "repository": "", "job": "", "credential": "", "tier": "",
			})
			wantNoSlipWritten(t, s)
		})
	}
}

func TestGrantAdmitsARequiredPool(t *testing.T) {
	me := routing.Principal{Kind: routing.PrincipalPerson, ID: testLauncherSub}
	for name, tc := range map[string]struct {
		pools              []string
		named, designation string
	}{
		"sole pool":   {pools: []string{"solo"}},
		"named":       {pools: []string{"one", "two"}, named: "two"},
		"designation": {pools: []string{"one", "two"}, designation: "one"},
	} {
		t.Run(name, func(t *testing.T) {
			s := personalGrantSvc(t, nil)
			for _, pool := range tc.pools {
				declarePersonal(t, s, me, pool, testPoolCredential)
			}
			if tc.designation != "" {
				d := routing.Designation{Principal: me, Project: testProject, Pool: tc.designation}
				if err := creds.WriteDesignation(context.Background(), s.server.cfg.DB.(creds.DB), d); err != nil {
					t.Fatal(err)
				}
			}
			resp, answer := requiredPoolGrant(t, s, tc.named)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("the grant is answered %d, want 200: %s", resp.StatusCode, answer)
			}
			grantedSlip(t, s, answer)
		})
	}
}

func TestAResumeIgnoresPoolRequired(t *testing.T) {
	const resumedRun = "20261120-120000-beef"
	s := pausedWith(t, -time.Minute)
	resp, body := s.resumeAs(t, mustBody(t, SlipGrantRequest{
		Slug: s.slug, Run: resumedRun, Account: testJobSA, MaxRuntimeSeconds: 3600,
		Resumes: pausedRunForResume, PoolRequired: true,
	}), s.launcherToken())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the resume is answered %d: %s", resp.StatusCode, body)
	}
}
