package config

import (
	"errors"
	"testing"
)

func TestRenameTopLevel(t *testing.T) {
	for _, tc := range []struct {
		src, want string
		err, both bool
	}{
		{src: "profiles: 1\na: {profiles: 2}\n", want: "templates: 1\na: {profiles: 2}\n"},
		{src: "a: 1\n"},
		{src: ""},
		{src: "---\n"},
		{src: "profiles: [\n"},
		{src: "- profiles\n"},
		{src: "profiles: 1\ntemplates: 2\n", err: true, both: true},
		{src: "&k profiles: 1\n", err: true},
		{src: "!!str profiles: 1\n", err: true},
		{src: "a: &a {b: 1}\n<<: *a\nprofiles: 1\n", err: true},
		{src: "a: &a {profiles: 1}\n<<: *a\n", err: true},
	} {
		if tc.want == "" {
			tc.want = tc.src
		}
		got, err := RenameTopLevel([]byte(tc.src), "profiles", "templates")
		var old *OldNameError
		if errors.As(err, &old) != tc.err || (err != nil) != tc.err || (tc.err && old.Both != tc.both) || string(got) != tc.want {
			t.Errorf("%q = %q, %v", tc.src, got, err)
		}
	}
}

func TestReadOldNames(t *testing.T) {
	const old = "version: 1\nproject: aurora\ngcp_project: proj-1234\nprofiles: {}\n"
	parses := func() bool { _, ps := ParseProjectRepos([]byte(old), ReposAnchor{}); return len(ps) == 0 }
	first, second := ReadOldNames(), ReadOldNames()
	first()
	if !ReadsOldNames() || !parses() {
		t.Error("one command's end turned another's off")
	}
	second()
	if ReadsOldNames() || parses() {
		t.Error("the old names are read after the command that reads them")
	}
}
