package task

// verify_scope_test.go is S1 (docs/test-level-selection/verify-scope.md): the
// launch's verify scope (verify_run / verify_packages) is a task field an
// older runner would refuse, since Parse decodes with DisallowUnknownFields.
// It is additive — a task that names no scope writes no key — and a scope the
// run cannot use is refused where it is written rather than at bootstrap.

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestTaskVerifyScopeRoundTrip: both fields survive the wire, and a task that
// names no scope is byte-identical to what the release before them wrote.
func TestTaskVerifyScopeRoundTrip(t *testing.T) {
	s := &Spec{Version: 1, RunID: "20261018-120000-abcd", Repo: "acme/app", Ref: "main",
		Task: "x", VerifyRun: "^TestDoctor", VerifyPackages: "./internal/cli"}
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	data, err := s.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["verify_run"] != "^TestDoctor" || doc["verify_packages"] != "./internal/cli" {
		t.Fatalf("wire = %v", doc)
	}
	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.VerifyRun != s.VerifyRun || got.VerifyPackages != s.VerifyPackages {
		t.Fatalf("round trip = %q/%q", got.VerifyRun, got.VerifyPackages)
	}

	plain := &Spec{Version: 1, RunID: "20261018-120000-abcd", Repo: "acme/app", Ref: "main", Task: "x"}
	b, err := plain.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "verify_run") || strings.Contains(string(b), "verify_packages") {
		t.Fatalf("a scope-less task carries a key:\n%s", b)
	}
}

// TestTaskVerifyScopeValidation: the fields are set together or not at all, a
// regex the command cannot compile is refused, and a review job carries none.
func TestTaskVerifyScopeValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		mut  func(*Spec)
		want string
	}{
		{"run without packages", func(s *Spec) { s.VerifyRun = "^TestDoctor" }, "verify_packages"},
		{"packages without run", func(s *Spec) { s.VerifyPackages = "./internal/cli" }, "verify_run"},
		{"an invalid regex", func(s *Spec) {
			s.VerifyRun, s.VerifyPackages = "[", "./internal/cli"
		}, "regular expression"},
		{"a review job", func(s *Spec) {
			s.ReviewPRs, s.VerifyRun, s.VerifyPackages = []int{7}, "^TestDoctor", "./internal/cli"
		}, "review"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Spec{Version: 1, RunID: "20261018-120000-abcd", Repo: "acme/app", Ref: "main", Task: "x"}
			tc.mut(s)
			err := s.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
}
