package config

import (
	"math/rand"
	"strings"
	"testing"
)

// TestRedactURLNeverLeaksTheUserinfo throws seeded junk at RedactURL: whatever
// shape the text has, the output holds neither the fake user nor the fake
// password, never grows, and never panics.
func TestRedactURLNeverLeaksTheUserinfo(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	pieces := []string{"a", "Z", "9", "/", "#", "?", "@", ":", "%", "%40", " ", "\t", "\n", "é", "日", "://", "https:", "//", "+", ".", "-", "_", "[", "]", "\\", "&", "="}
	gen := func() string {
		var b strings.Builder
		b.WriteString("fk")
		for i, n := 0, 1+r.Intn(6); i < n; i++ {
			b.WriteString(pieces[r.Intn(len(pieces))])
		}
		return b.String()
	}
	templates := []string{
		"U:P@h", "https://U:P@h", "https://U:P@h/x", "https://U:P@h:443/x", "https://U:P@[::1]:8/x",
		"U:P@", "see U:P@h", "see https://U:P@h", "https://U:P@h https://v:q@h2", "U:P@h and https://v:q@h2",
		"https://U:P@h/p@th", "https://U:P@h/?q=a@b", "  https://U:P@h", "x\nhttps://U:P@h", "U@h", "https://U@h",
		"//U:P@h", "https:/U:P@h", "U:P@h/x?y=1", "a,https://U:P@h", "ftp://U:P@h", "U://P@h",
	}
	for n := 0; n < 20000; n++ {
		u, p := gen(), gen()
		if r.Intn(8) == 0 {
			p = "//" + p
		}
		if r.Intn(10) == 0 {
			u = "fkuser"
		}
		tpl := templates[r.Intn(len(templates))]
		in := strings.NewReplacer("U", u, "P", p).Replace(tpl)
		out := RedactURL(in)
		if len(out) > len(in) {
			t.Fatalf("grew %q -> %q", in, out)
		}
		if (strings.Contains(tpl, "P") && strings.Contains(out, p)) || (len(u) >= 3 && strings.Contains(out, u)) {
			t.Fatalf("leak tpl=%q u=%q p=%q -> %q", tpl, u, p, out)
		}
	}
}
