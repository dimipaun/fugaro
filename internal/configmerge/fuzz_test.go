package configmerge

import "testing"

// FuzzMerge3 pins the merge's identity: a document merged with itself comes
// back unchanged, byte for byte. It is the one property every other case
// leans on — an unchanged key is never touched.
func FuzzMerge3(f *testing.F) {
	f.Add("a: 1\n")
	f.Add("a: 1\nb: 1\n")
	f.Add("# c\na: 1\nb: 2\n")
	f.Add("a:\n  b:\n    c: 1\n")
	f.Add("a:\n  - x\n  - y\n")
	f.Add("a: \"5\"\nb: 5\n")
	f.Fuzz(func(t *testing.T, doc string) {
		res, err := Merge3([]byte(doc), []byte(doc), []byte(doc))
		if err != nil {
			// A document the parser refuses has no merge to be an identity
			// on; the refusal is itself the contract.
			return
		}
		if len(res.Conflicts) != 0 {
			t.Fatalf("self-merge conflicts: %+v", res.Conflicts)
		}
		if string(res.Merged) != doc {
			t.Fatalf("self-merge is not the identity:\n in: %q\nout: %q", doc, res.Merged)
		}
	})
}
