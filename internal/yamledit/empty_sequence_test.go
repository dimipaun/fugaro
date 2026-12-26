package yamledit

import "testing"

func TestAnEmptySequenceTakesAnItem(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"items", "a: 1\n# who\nl:\n  - x\n  - y\nb: 2\n", "a: 1\n# who\nl: []\nb: 2\n"},
		{"absent", "a: 1\n", "a: 1\nl: []\n"},
		{"last key", "a: 1\nl:\n  - x\n", "a: 1\nl: []\n"},
		{"already", "l: []\nb: 2\n", "l: []\nb: 2\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SetEmptySequence([]byte(tc.src), []string{"l"})
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			back, err := AddListItem(got, []string{"l"}, "z")
			if err != nil {
				t.Fatalf("adding to the emptied list: %v", err)
			}
			if !Changed(got, back) {
				t.Error("nothing was added")
			}
		})
	}
}

func TestRemoveFromAnEmptySequenceIsANoOp(t *testing.T) {
	const doc = "a: []\n"
	out, err := RemoveListItem([]byte(doc), []string{"a"}, "x")
	if err != nil || string(out) != doc {
		t.Errorf("got %q, %v", out, err)
	}
}
