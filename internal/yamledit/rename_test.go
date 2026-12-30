package yamledit

import (
	"strings"
	"testing"
)

func TestRenameSeqItem(t *testing.T) {
	src := []byte("pools:\n  # mine\n  - name: a   # old\n    members:\n      - x\n  - name: b\n")
	got, err := RenameSeqItem(src, []string{"pools"}, "name", "a", "c")
	if want := "pools:\n  # mine\n  - name: c   # old\n    members:\n      - x\n  - name: b\n"; err != nil || string(got) != want {
		t.Errorf("%v\n%s", err, got)
	}
	if got, err := RenameSeqItem(src, []string{"pools"}, "name", "z", "c"); err != nil || Changed(src, got) {
		t.Errorf("an item that is not there: %v\n%s", err, got)
	}
}

func TestRenameKey(t *testing.T) {
	for _, tc := range []struct {
		name, src, want string
		reason          Reason
	}{
		{name: "comments and values holding the word",
			src:  "# profiles: mine\nprofiles:   # the profiles\n  # profiles\n  fast: \"profiles\"\n\nnote: profiles\n",
			want: "# profiles: mine\njob_shapes:   # the profiles\n  # profiles\n  fast: \"profiles\"\n\nnote: profiles\n"},
		{name: "the same name nested and inside a block scalar",
			src:  "a:\n  profiles: 1\ntext: |\n  profiles: 2\nprofiles:\n  profiles: {profiles: 3}\n  profile: 4\n",
			want: "a:\n  profiles: 1\ntext: |\n  profiles: 2\njob_shapes:\n  profiles: {profiles: 3}\n  profile: 4\n"},
		{name: "flow mapping", src: "{a: {profiles: 1}, profiles: {x: 1},\n  b: 2} # end", want: "{a: {profiles: 1}, job_shapes: {x: 1},\n  b: 2} # end"},
		{name: "flow key with no value", src: "{profiles, a: 1}\n", want: "{job_shapes, a: 1}\n"},
		{name: "flow value", src: "profiles: {profiles: 1}\n", want: "job_shapes: {profiles: 1}\n"},
		{name: "double-quoted key", src: "\"profiles\" : 1\n", want: "\"job_shapes\" : 1\n"},
		{name: "single-quoted key", src: "'profiles': 1\n", want: "'job_shapes': 1\n"},
		{name: "explicit key", src: "? profiles\n: 1\n", want: "? job_shapes\n: 1\n"},
		{name: "no value and no final newline", src: "a: 1\nprofiles:", want: "a: 1\njob_shapes:"},
		{name: "byte-order mark and CRLF", src: "\ufeffprofiles:\r\n  a: 1  \r\n", want: "\ufeffjob_shapes:\r\n  a: 1  \r\n"},
		{name: "document markers", src: "---\nprofiles: 1\n...\n", want: "---\njob_shapes: 1\n...\n"},
		{name: "anchored value and its alias", src: "profiles: &p {a: 1}\nb: *p\n", want: "job_shapes: &p {a: 1}\nb: *p\n"},
		{name: "a tab the reader accepts", src: "profiles: {\n\ta: 1}\nb: 2\n", want: "job_shapes: {\n\ta: 1}\nb: 2\n"},

		{name: "non-ASCII text before the key on its line", src: "{é: ü, profiles: 1}\n", want: "{é: ü, job_shapes: 1}\n"},

		{name: "absent", src: "a:\n  profiles: 1\nb: [\n\tprofiles]\n# profiles:\n", want: "a:\n  profiles: 1\nb: [\n\tprofiles]\n# profiles:\n"},
		{name: "already renamed", src: "job_shapes: 1\n", want: "job_shapes: 1\n"},
		{name: "empty", src: "", want: ""},
		{name: "comments only", src: "# profiles:\n", want: "# profiles:\n"},

		{name: "both present", src: "job_shapes: 1\nprofiles: 2\n", reason: ReasonBothKeys},
		{name: "both present, one quoted", src: "{profiles: 1, 'job_shapes': 2}\n", reason: ReasonBothKeys},
		{name: "written twice", src: "profiles: 1\nprofiles: 2\n", reason: ReasonDuplicateKey},
		{name: "merge key", src: "<<: {profiles: 1}\nprofiles: 2\n", reason: ReasonMergeKey},
		{name: "anchored key", src: "&k \"profiles\": 1\n", reason: ReasonAnchorOrAlias},
		{name: "not a mapping", src: "- profiles\n", reason: ReasonNotAMapping},
		{name: "two documents", src: "profiles: 1\n---\nprofiles: 2\n", reason: ReasonMultiDocument},
		{name: "malformed", src: "profiles: [\n", reason: ReasonMalformed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if tc.reason != "" {
				want = tc.src
			}
			got, err := RenameKey([]byte(tc.src), "profiles", "job_shapes")
			if ReasonOf(err) != tc.reason || (err != nil) != (tc.reason != "") {
				t.Errorf("error %v, want reason %q", err, tc.reason)
			}
			if string(got) != want {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		})
	}
}

// A caller shows this error to the person who has to edit the file.
func TestRenameKeyNamesBothKeys(t *testing.T) {
	_, err := RenameKey([]byte("profiles: 1\njob_shapes: 2\n"), "profiles", "job_shapes")
	if want := "yamledit: RenameKey: both the old and the new key are written (at profiles, job_shapes)"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

// The last check reads the result back: a key too long for YAML's one-line form
// would give a document that no longer parses.
func TestRenameKeyReadsItsResultBack(t *testing.T) {
	src := "profiles: 1\n"
	got, err := RenameKey([]byte(src), "profiles", strings.Repeat("k", 1100))
	if err == nil || string(got) != src {
		t.Errorf("got %.40q, %v, want the source and a refusal", got, err)
	}
}
