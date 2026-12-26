package task

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestKnownFailuresTaskRoundTrip(t *testing.T) {
	spec := func(k *KnownFailures) *Spec {
		return &Spec{Version: 1, RunID: "20260926-221530-a1b2", Repo: "o/r", Ref: "main", Task: "x", KnownFailures: k}
	}
	for _, k := range []*KnownFailures{
		nil,
		{Commit: "0123abc", RanAt: time.Date(2026, 12, 26, 1, 2, 3, 0, time.UTC), Tests: []string{"pkg.TestA/sub case", strings.Repeat("a", MaxKnownFailureBytes)}},
		{Tests: make200()},
		{FixCI: true},
	} {
		data, err := spec(k).Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if k == nil && strings.Contains(string(data), "known_failures") {
			t.Errorf("nil wrote the key: %s", data)
		}
		got, err := Parse(data)
		if err != nil {
			t.Errorf("%+v: %v", k, err)
		} else if !reflect.DeepEqual(got.KnownFailures, k) {
			t.Errorf("got %+v, want %+v", got.KnownFailures, k)
		}
	}
	for want, k := range map[string]KnownFailures{
		"at most 200":       {Tests: append(make200(), "x")},
		"is empty":          {Tests: []string{""}},
		"valid UTF-8":       {Tests: []string{"a\xff"}},
		"longer than":       {Tests: []string{strings.Repeat("a", MaxKnownFailureBytes+1)}},
		"control character": {Tests: []string{"a\nb"}},
		"U+2028":            {Tests: []string{"a\u2028b"}},
		"commit":            {Commit: "main\nrm"},
		"fix_ci":            {FixCI: true, Tests: []string{"a"}},
	} {
		if err := spec(&k).Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}

func make200() []string {
	s := make([]string, MaxKnownFailures)
	for i := range s {
		s[i] = "t"
	}
	return s
}
