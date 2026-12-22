package bitbucket

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

const tagSHA = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567"

func refEntry(typ, name, sha string) string {
	return fmt.Sprintf(`{"type": %q, "name": %q, "target": {"hash": %q}}`, typ, name, sha)
}

func refsRoute(name string) string {
	return "/2.0/repositories/acme/web/refs?q=" + url.QueryEscape(`name="`+escapeBBQL(name)+`"`)
}

func refsReply(entries ...string) commitsReply {
	return commitsReply{status: 200, ctype: "application/json", body: `{"values": [` + strings.Join(entries, ",") + `]}`}
}

func TestResolveRefBranch(t *testing.T) {
	f := newCommitsServer(t)
	f.routes[refsRoute("main")] = refsReply(refEntry("branch", "main", commitSHA))
	got, err := f.provider(t).ResolveRef(ctx, "main")
	if err != nil || got != commitSHA {
		t.Fatalf("ResolveRef = %q, %v", got, err)
	}
}

func TestResolveRefTag(t *testing.T) {
	f := newCommitsServer(t)
	f.routes[refsRoute("v1.0")] = refsReply(refEntry("tag", "v1.0", tagSHA))
	got, err := f.provider(t).ResolveRef(ctx, "v1.0")
	if err != nil || got != tagSHA {
		t.Fatalf("ResolveRef = %q, %v", got, err)
	}
}

func TestResolveRefAmbiguous(t *testing.T) {
	f := newCommitsServer(t)
	f.routes[refsRoute("v1")] = refsReply(refEntry("branch", "v1", commitSHA), refEntry("tag", "v1", tagSHA))
	_, err := f.provider(t).ResolveRef(ctx, "v1")
	if err == nil || !strings.Contains(err.Error(), "both a branch and a tag") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveRefMissing(t *testing.T) {
	f := newCommitsServer(t)
	f.routes[refsRoute("nope")] = refsReply()
	_, err := f.provider(t).ResolveRef(ctx, "nope")
	if err == nil || !strings.Contains(err.Error(), "no branch or tag named nope") {
		t.Fatalf("err = %v", err)
	}
}

// The proxy admits only CallRefList: GET .../refs, never refs/branches or refs/tags.
func TestResolveRefUsesTheRefList(t *testing.T) {
	f := newCommitsServer(t)
	f.routes[refsRoute("main")] = refsReply(refEntry("branch", "main", commitSHA))
	if _, err := f.provider(t).ResolveRef(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if len(f.seen) != 1 || !strings.HasPrefix(f.seen[0], "/2.0/repositories/acme/web/refs?q=") {
		t.Fatalf("requests = %v", f.seen)
	}
}

func TestResolveRefEscapesTheName(t *testing.T) {
	name := `a"b\c`
	f := newCommitsServer(t)
	f.routes[refsRoute(name)] = refsReply(refEntry("branch", name, commitSHA))
	if _, err := f.provider(t).ResolveRef(ctx, name); err != nil {
		t.Fatalf("ResolveRef: %v (seen %v)", err, f.seen)
	}
	if !strings.Contains(f.seen[0], url.QueryEscape(`name="a\"b\\c"`)) {
		t.Fatalf("filter not escaped: %v", f.seen)
	}
}

func TestResolveRefTakesOnlyAnExactName(t *testing.T) {
	f := newCommitsServer(t)
	f.routes[refsRoute("main")] = refsReply(refEntry("branch", "main-old", tagSHA), refEntry("branch", "main", commitSHA))
	got, err := f.provider(t).ResolveRef(ctx, "main")
	if err != nil || got != commitSHA {
		t.Fatalf("ResolveRef = %q, %v", got, err)
	}
	f.routes[refsRoute("x")] = refsReply(refEntry("branch", "xy", commitSHA))
	if _, err := f.provider(t).ResolveRef(ctx, "x"); err == nil {
		t.Fatal("a near name was taken")
	}
}
