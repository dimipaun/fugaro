package yamledit

import "testing"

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
