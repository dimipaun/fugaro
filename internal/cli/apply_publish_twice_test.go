package cli

//fugaro:labels sharedcfg,config

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
)

// Two steps of one run each publish the project config. What a teammate
// published stays published, and this machine's own edit still lands (#7800).
func TestApplyPublishingTwiceKeepsATeammatesChange(t *testing.T) {
	w := newImageWorld(t, mineCatalog+mineImages+
		"pools:\n    - {name: p1, members: [vertex], owner: owner@example.com, allowed_users: [kept@example.com, gone@example.com]}\n", nil)
	b := w.shareDocument(t)
	w.record(t, nodeEtagOf(t, w.convergeRig))
	moveDocument(t, b, func(d []byte) ([]byte, error) {
		s := strings.Replace(string(d), "max_parallel: 20", "max_parallel: 40", 1)
		next := strings.Replace(strings.Replace(s, ", gone@example.com", "", 1), "- gone@example.com\n", "\n", 1)
		if s == string(d) || next == s {
			t.Fatalf("the fixture's keys are not in the document:\n%s", d)
		}
		return []byte(next), nil
	})
	w.edit(t, func(d []byte) ([]byte, error) {
		return append(d, "secret_rotation_days: 60\n"...), nil
	})
	owed(t, initflow.Installation, apply.Change{Kind: apply.Setting, Key: "secret_rotation_days"})
	owed(t, initflow.Policy, apply.Change{Kind: apply.Setting, Key: "secret_rotation_days"})
	out, errOut, err := executeStdin(t, "", "apply")
	if err != nil {
		t.Fatalf("apply: %v\n%s%s", err, out, errOut)
	}
	versions, err := b.ListVersions(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	doc, _, err := b.Read(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(doc); !strings.Contains(s, "max_parallel: 40") || strings.Contains(s, "gone@") || !strings.Contains(s, "secret_rotation_days: 60") {
		t.Errorf("published, after %d versions:\n%s\n%s", len(versions), s, errOut)
	}
	lc := w.localConfig(t)
	if lc.MaxParallel != 40 || lc.SecretRotationDays != 60 || len(lc.Pools[0].AllowedUsers) != 1 {
		t.Errorf("the file holds max_parallel %d, rotation %d, pools %+v", lc.MaxParallel, lc.SecretRotationDays, lc.Pools)
	}
}

// The same, in a run that also moves the base image pin, and for the base
// branch, which a config read from the file fills into every repository.
func TestPublishingTwiceTakesEveryKeyATeammateMoved(t *testing.T) {
	pin := regexp.MustCompile(`(?m)^( +base: ).*fugaro-base.*$`)
	for _, tc := range []struct{ name, door, from, to string }{
		{"apply", "apply", "base_branch: main", "base_branch: develop"},
		{"setup, pin moves", "setup", "max_parallel: 20", "max_parallel: 40"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newImageWorld(t, mineCatalog+mineImages, nil)
			w.edit(t, func(d []byte) ([]byte, error) {
				s := strings.Replace(string(d), "        base_branch: main\n", "", 1)
				if !strings.Contains(s, "\nbase_branch:") {
					s += "base_branch: main\n"
				}
				if tc.door == "setup" {
					old := pin.ReplaceAllString(s, "${1}"+pinnedRef("base", convergePrev))
					if old == s {
						t.Fatalf("the fixture has no base pin:\n%s", s)
					}
					s = old
				}
				return []byte(s), nil
			})
			b := w.shareDocument(t)
			w.record(t, nodeEtagOf(t, w.convergeRig))
			moveDocument(t, b, func(d []byte) ([]byte, error) {
				s := strings.Replace(string(d), tc.from, tc.to, 1)
				if s == string(d) {
					t.Fatalf("%q is not in the document:\n%s", tc.from, d)
				}
				return []byte(s), nil
			})
			w.edit(t, func(d []byte) ([]byte, error) { return append(d, "secret_rotation_days: 60\n"...), nil })
			in := initProjectName + "\n"
			if tc.door == "apply" {
				in = ""
				owed(t, initflow.Installation, apply.Change{Kind: apply.Setting, Key: "secret_rotation_days"})
				owed(t, initflow.Policy, apply.Change{Kind: apply.Setting, Key: "secret_rotation_days"})
			}
			if out, errOut, err := executeStdin(t, in, tc.door); err != nil {
				t.Fatalf("%s: %v\n%s%s", tc.door, err, out, errOut)
			}
			doc, _, err := b.Read(context.Background(), infra.ProjectConfigObject)
			if err != nil {
				t.Fatal(err)
			}
			if s := string(doc); !strings.Contains(s, tc.to) || strings.Contains(s, tc.from) || !strings.Contains(s, "secret_rotation_days: 60") {
				t.Errorf("published:\n%s", s)
			}
		})
	}
}

// --ours publishing the same config twice: a person taken off the list while
// the first publish ran stays off it.
func TestPublishingOursTwiceKeepsARemovedPersonOut(t *testing.T) {
	a, b := newCfgMachines(t)
	a.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone"))
	a.mustPublish()
	if out, err := b.run("config", "pull"); err != nil {
		t.Fatalf("pull: %v\n%s", err, out)
	}
	b.setBlock("terraform", accessYAML(oursAccessKey, "kept", "gone", "new"))
	b.use()
	raced := false
	projectPublishRace = func(context.Context, *blobx.Bucket) {
		if !raced {
			raced = true
			doc, _ := b.r.object()
			b.r.put(strings.Replace(string(doc), ", 'user:gone@example.com'", "", 1))
		}
	}
	t.Cleanup(func() { projectPublishRace = func(context.Context, *blobx.Bucket) {} })
	lc := b.r.lc()
	for range 2 {
		if _, err := publishProjectConfig(context.Background(), lc, projectPublishOptions{Resolve: configmergeOurs(), Out: &strings.Builder{}}); err != nil {
			t.Fatal(err)
		}
	}
	if doc, _ := b.r.object(); !raced || strings.Contains(string(doc), "gone@") {
		t.Errorf("raced %v, published:\n%s", raced, doc)
	}
}

func TestOneDefaultTouchesOnlyATie(t *testing.T) {
	cat := func(names ...string) *config.Catalog { // a leading * marks the default
		c := &config.Catalog{}
		for _, n := range names {
			c.Entries = append(c.Entries, config.Entry{Name: strings.TrimPrefix(n, "*"), Default: n[0] == '*'})
		}
		return c
	}
	for _, tc := range []struct{ entries, from, want *config.Catalog }{
		{cat("*a", "*b"), cat("a", "*b"), cat("a", "*b")},
		{cat("a", "*b"), cat("*a", "b"), cat("a", "*b")}, // one default: whoever moved it stands
		{cat("*a", "*b"), nil, cat("*a", "*b")},
		{cat("a", "b"), cat("*a"), cat("a", "b")},
	} {
		oneDefault(tc.entries.Entries, tc.from)
		if jsonText(tc.entries) != jsonText(tc.want) {
			t.Errorf("got %s, want %s", jsonText(tc.entries), jsonText(tc.want))
		}
	}
}
