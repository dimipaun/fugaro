package gitprov

import (
	"slices"
	"strings"
	"testing"
)

func TestLandReadChecksHaveFourAnswers(t *testing.T) {
	done := func(c string) CheckRun { return CheckRun{Status: "completed", Conclusion: c} }
	running := CheckRun{Status: "in_progress"}
	for name, tc := range map[string]struct {
		runs []CheckRun
		want LandChecks
	}{
		"nothing reported":         {nil, LandChecksNone},
		"passed":                   {[]CheckRun{done("success"), done("skipped"), done("neutral")}, LandChecksPass},
		"failed":                   {[]CheckRun{done("success"), done("failure")}, LandChecksFail},
		"failed beside a running":  {[]CheckRun{running, done("timed_out")}, LandChecksFail},
		"running":                  {[]CheckRun{done("success"), running}, LandChecksPending},
		"a status nobody knows":    {[]CheckRun{{Status: "waiting"}}, LandChecksPending},
		"finished with no outcome": {[]CheckRun{done("success"), done("")}, LandChecksPending},
		"every one skipped":        {[]CheckRun{done("skipped")}, LandChecksPending},
	} {
		if got := LandChecksOf(tc.runs); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestLandReadIncompletePathsTouchEverything(t *testing.T) {
	auth := func(paths []string) bool { return slices.Contains(paths, "auth/a.go") }
	for _, tc := range []struct {
		r    LandRead
		want bool
	}{
		{LandRead{}, true},
		{LandRead{Paths: []string{"b.go"}}, true},
		{LandRead{Paths: []string{"b.go"}, PathsComplete: true}, false},
		{LandRead{Paths: []string{"auth/a.go"}, PathsComplete: true}, true},
	} {
		if got := tc.r.Touches(auth); got != tc.want {
			t.Errorf("Touches of %+v = %v", tc.r, got)
		}
	}
}

func TestLandReadRefusesAnAbbreviatedCommit(t *testing.T) {
	sha := strings.Repeat("a", 40)
	info := PRInfo{Number: 1, State: PROpen, HeadSHA: sha, Base: "main", SourceBranch: "b"}
	if err := CheckLandHead(info, sha); err != nil {
		t.Fatal(err)
	}
	if err := CheckLandHead(info, sha[:12]); err == nil {
		t.Error("an abbreviated commit was accepted")
	}
	info.Base = ""
	if err := CheckLandHead(info, sha); err == nil {
		t.Error("a pull request with no base was accepted")
	}
}
