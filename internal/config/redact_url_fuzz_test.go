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
		"U:P@h@h2", "U:P@h/p/q@r",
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

// TestRedactURLsInNeverLeaksTheUserinfo is the same seeded junk inside a
// sentence, the shape an error message or an argv element carries a URL in:
// the userinfo goes and the words around the URL stay.
func TestRedactURLsInNeverLeaksTheUserinfo(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	pieces := []string{"a", "Z", "9", "/", "#", "?", "@", ":", "%", "%40", "é", "日", "://", "https:", "//", "+", ".", "-", "_", "[", "]", "\\", "&", "=", "\""}
	gen := func() string {
		var b strings.Builder
		b.WriteString("fk")
		for i, n := 0, 1+r.Intn(6); i < n; i++ {
			b.WriteString(pieces[r.Intn(len(pieces))])
		}
		return b.String()
	}
	templates := []string{
		"https://U:P@h", "see https://U:P@h/x now", "--base-url=https://U:P@h", "-base-url=http://U:P@h:8/x",
		"x \"https://U:P@h\" must be", "a,https://U:P@h b", "ftp://U:P@h", "https://U@h\nnext line",
		"in -s=Https://U:P@h/p@th", "https://U:P@h/?q=a@b and https://v:q@h2", "\thttps://U:P@[::1]:8/x\t", "--base-url=https://h/v1?key=P now", "see https://h#P", "-base-url=https://U@h?k=P",
		"U:P@h", "-base-url=U:P@h/x", "see U:P@h now", "U:P@h/x?next=https://y", "U:P@h@h2 now", "U:P@h/p/q@r", "U:P?x@h",
		"x \"https://U:P ss@h\" must be", "'https://U:P ss@h' now", "--base-url \"https://U:P ss@h/v1\" now",
	}
	for n := 0; n < 20000; n++ {
		u, p := gen(), gen()
		tpl := templates[r.Intn(len(templates))]
		if strings.Contains(tpl, "ss@") && strings.ContainsAny(u+p, "\"'") {
			continue // a quote in the junk unbalances the quoting the template relies on
		}
		in := strings.NewReplacer("U", u, "P", p).Replace(tpl)
		out := RedactURLsIn(in)
		if len(out) > len(in) {
			t.Fatalf("grew %q -> %q", in, out)
		}
		if (strings.Contains(tpl, "P") && strings.Contains(out, p)) || strings.Contains(out, u) {
			t.Fatalf("leak tpl=%q u=%q p=%q -> %q", tpl, u, p, out)
		}
		if strings.Contains(tpl, "ss@") && strings.Contains(out, "ss@") {
			t.Fatalf("leak tpl=%q -> %q", tpl, out)
		}
		if strings.ContainsAny(u+p, "\"'") {
			continue // an odd quote in the junk opens a quote that swallows the words after it, on purpose
		}
		for _, word := range []string{"see", "now", "must be", "--base-url=", "-base-url=", "next line", "in -s="} {
			if strings.Contains(tpl, word) && !strings.Contains(out, word) {
				t.Fatalf("lost %q: %q -> %q", word, in, out)
			}
		}
	}
}

func TestRedactURLArgWithASpace(t *testing.T) {
	for _, in := range []string{"fkuser:pa ss@host", "fkuser:pa ss:x@host"} {
		if got := RedactURLArg(in); got != "host" {
			t.Errorf("%q -> %q", in, got)
		}
	}
}

func TestRedactURLsInKeepsAPrincipalLabel(t *testing.T) {
	for _, in := range []string{"you (user:admin@example.com) hold admin", "user:a.b@corp.example.org.", "by user:x@example.com, then"} {
		if got := RedactURLsIn(in); got != in {
			t.Errorf("%q -> %q", in, got)
		}
	}
	for _, in := range []string{"fkuser:fakepass@example.com/v1", "xuser:fakepass@example.com", "user:fakepass@h", "db-user:fakepass@example.com", "app_user:fakepass@example.com", "svc.user:fakepass@example.com", "path/user:fakepass@example.com", "user:a:fakepass@example.com", "user:fakepass@x@example.com"} {
		if got := RedactURLsIn(in); strings.Contains(got, "fakepass") {
			t.Errorf("leak %q -> %q", in, got)
		}
	}
}
