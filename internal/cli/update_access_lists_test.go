package cli

//fugaro:labels update,user

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

func people(names ...string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "user:" + n + "@example.com"
	}
	return out
}

// A teammate took a person off the published operators and this machine changed
// nothing: update finishes, and both copies of the list hold what the roster does,
// after it and after the next one.
func TestUpdateOverAnAccessListOnlyTheBucketChanged(t *testing.T) {
	for name, tc := range map[string]struct{ roster, installed, want []string }{
		"no roster, migrated here": {nil, people("kept"), people("kept")},
		"the roster as published":  {people("kept"), people("gone", "kept"), people("kept")},
		"the roster as it was":     {people("gone", "kept"), people("gone", "kept"), people("gone", "kept")},
		"a roster unlike both":     {people("kept", "rostered"), people("gone", "kept"), people("kept", "rostered")},
		"a roster of nobody":       {[]string{}, people("gone", "kept"), nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := newImagesWorld(t, nil)
			w.edit(t, func(d []byte) ([]byte, error) {
				return yamledit.SetSequence(d, []string{"terraform", "operators"}, people("gone", "kept"))
			})
			b := w.shareDocument(t)
			w.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"launchers": tc.installed, "operators": []string{}})}
			w.save(t)
			w.db.Set(accesslib.PathMigrated, nil)
			w.db.Set(accesslib.PathNode, nil)
			if tc.roster != nil {
				var grants []accesslib.Grant
				for _, p := range tc.roster {
					grants = append(grants, projectGrant(p, accesslib.RoleOperator))
				}
				w.db.Set(accesslib.PathNode, accessNodeDoc(grants...))
			}
			moveDocument(t, b, func(d []byte) ([]byte, error) {
				return yamledit.SetSequence(d, []string{"terraform", "operators"}, people("kept"))
			})
			for range 2 {
				out := w.run(t, "update")
				doc, _, err := b.Read(context.Background(), infra.ProjectConfigObject)
				if err != nil {
					t.Fatal(err)
				}
				pub, err := localcfg.Parse(doc)
				if err != nil {
					t.Fatal(err)
				}
				if got := pub.Terraform.Operators; !slices.Equal(got, tc.want) {
					t.Errorf("published operators %v, want %v\n%s", got, tc.want, out)
				}
				if got := w.localConfig(t).Terraform.Operators; !slices.Equal(got, tc.want) {
					t.Errorf("this machine's operators %v, want %v\n%s", got, tc.want, out)
				}
			}
		})
	}
}

// With no budget backend there is no roster: the lists are the config's, and the
// run applies the published ones, never this machine's old copy. A file of the
// first version spells the same list launchers, and its operators are the admins.
func TestUpdateWithNoRosterAppliesThePublishedLists(t *testing.T) {
	for name, recorded := range map[string]bool{"pulled before": true, "a first version's file, never pulled": false} {
		t.Run(name, func(t *testing.T) {
			p := newPinRig(t)
			p.appendConfig(t, "terraform:\n  launchers: "+yamlList(people("gone", "kept"))+"\n  operators: "+yamlList(people("boss"))+"\n")
			both := p.ourProjectDocument(t)
			gen := p.moveProject(t, both)
			file, err := localcfg.ReadConfigFile(p.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if recorded {
				s := strings.NewReplacer("version: 1\n", "version: "+strconv.Itoa(localcfg.ConfigVersion)+"\n", "  operators: ", "  admins: ", "  launchers: ", "  operators: ").Replace(string(file))
				file, err = yamledit.SetScalar([]byte(s), []string{"project_config_generation"}, strconv.FormatInt(gen, 10))
			} else {
				file, err = yamledit.RemoveKey(file, []string{"project_config_generation"})
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := localcfg.WriteConfigFile(p.cfg, file); err != nil {
				t.Fatal(err)
			}
			less, err := yamledit.SetSequence(both, []string{"terraform", "operators"}, people("kept"))
			if err != nil {
				t.Fatal(err)
			}
			p.moveProject(t, less)
			out := p.update(t)
			vars := p.tfvars(t)
			if got := jsonText(vars["launchers"]) + jsonText(vars["operators"]); got != jsonText(people("boss", "kept"))+jsonText(people("boss")) {
				t.Errorf("terraform was given %s\n%s", got, out)
			}
			lc, err := localcfg.Load(p.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(lc.Terraform.Operators, people("kept")) || !slices.Equal(lc.Terraform.Admins, people("boss")) {
				t.Errorf("the file after the update: %+v", lc.Terraform)
			}
		})
	}
}

// listsWorld is an installation two machines share: its roster holds grants, its
// outputs hold installed, and both files hold the published operators.
type listsWorld struct {
	*imagesWorld
	b     *blobx.Bucket
	files map[string][]byte
}

func newListsWorld(t *testing.T, operators, installed []string, grants ...accesslib.Grant) *listsWorld {
	w := newImagesWorld(t, nil)
	w.edit(t, func(d []byte) ([]byte, error) {
		return yamledit.SetSequence(d, []string{"terraform", "operators"}, operators)
	})
	b := w.shareDocument(t)
	w.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"launchers": installed, "operators": []string{}})}
	w.save(t)
	w.db.Set(accesslib.PathNode, accessNodeDoc(grants...))
	file, err := localcfg.ReadConfigFile(w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &listsWorld{w, b, map[string][]byte{"A": file, "B": file}}
}

// update runs it as machine m, and returns the operators published and m's own.
func (w *listsWorld) update(t *testing.T, m string) (out string, published, local []string) {
	t.Helper()
	if err := localcfg.WriteConfigFile(w.cfg, w.files[m]); err != nil {
		t.Fatal(err)
	}
	out = w.run(t, "update")
	var err error
	if w.files[m], err = localcfg.ReadConfigFile(w.cfg); err != nil {
		t.Fatal(err)
	}
	doc, _, err := w.b.Read(t.Context(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := localcfg.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out, pub.Terraform.Operators, w.localConfig(t).Terraform.Operators
}

func operatorGrants(members []string) []accesslib.Grant {
	var out []accesslib.Grant
	for _, m := range members {
		out = append(out, projectGrant(m, accesslib.RoleOperator))
	}
	return out
}

// B holds a list derived from the roster that never reached the bucket, and A has
// published a later one: the roster settles it, so B's update is not refused.
func TestUpdateSettlesARosterListThisMachineNeverPublished(t *testing.T) {
	for name, tc := range map[string]struct {
		agent bool
		later []string
	}{
		"an agent's update wrote it":     {true, people("kept", "new1", "new2")},
		"a failed update wrote it":       {false, people("kept", "new1", "new2")},
		"and the roster is now nobody's": {false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			w := newListsWorld(t, people("kept"), people("kept", "new1", "new2"), operatorGrants(people("kept", "new1"))...)
			if tc.agent {
				t.Setenv("CLAUDECODE", "1")
				w.update(t, "B")
				t.Setenv("CLAUDECODE", "")
			} else {
				var err error
				if w.files["B"], err = yamledit.SetSequence(w.files["B"], []string{"terraform", "operators"}, people("kept", "new1")); err != nil {
					t.Fatal(err)
				}
			}
			if !strings.Contains(string(w.files["B"]), "new1@") {
				t.Fatalf("B does not hold the roster's list:\n%s", w.files["B"])
			}
			w.db.Set(accesslib.PathMigrated, true)
			w.db.Set(accesslib.PathNode, accessNodeDoc(operatorGrants(tc.later)...))
			if out, pub, _ := w.update(t, "A"); !slices.Equal(pub, tc.later) {
				t.Fatalf("A published %v\n%s", pub, out)
			}
			for range 2 {
				if out, pub, local := w.update(t, "B"); !slices.Equal(pub, tc.later) || !slices.Equal(local, tc.later) {
					t.Errorf("after B: published %v, its own %v, want %v\n%s", pub, local, tc.later, out)
				}
			}
		})
	}
}

// While the roster is out of reach an update applies the installation's lists, so
// nobody loses a role, and sends none of them: a person taken off the published
// list is not put back. Once it is readable, both copies hold the roster's.
func TestUpdateWithAnUnreadRosterPublishesNoList(t *testing.T) {
	for name, file := range map[string][]string{
		"only the bucket changed":        people("gone", "kept"),
		"this machine holds another one": people("gone", "kept", "third"),
	} {
		t.Run(name, func(t *testing.T) {
			installed := append(people("gone", "kept"), "serviceAccount:ci@proj-1234.iam.gserviceaccount.com")
			slices.Sort(installed)
			w := newListsWorld(t, people("gone", "kept"), installed, operatorGrants(people("kept", "rostered"))...)
			var err error
			if w.files["B"], err = yamledit.SetSequence(w.files["B"], []string{"terraform", "operators"}, file); err != nil {
				t.Fatal(err)
			}
			moveDocument(t, w.b, func(d []byte) ([]byte, error) {
				return yamledit.SetSequence(d, []string{"terraform", "operators"}, people("kept"))
			})
			w.db.DenyRead(budget.PathMark)
			for range 2 {
				out, pub, local := w.update(t, "B")
				if !slices.Equal(pub, people("kept")) || !slices.Equal(local, people("kept")) || strings.Contains(out, "could not publish") {
					t.Errorf("unread: published %v, its own %v\n%s", pub, local, out)
				}
				if got := installationLaunchers(t); !slices.Equal(got, installed) {
					t.Errorf("unread: terraform was given %v, want the installation's %v", got, installed)
				}
			}
			w.db.DenyRead("")
			want := append([]string{installed[0]}, people("kept", "rostered")...)
			if out, pub, local := w.update(t, "B"); !slices.Equal(pub, want) || !slices.Equal(local, want) {
				t.Errorf("read again: published %v, its own %v, want %v\n%s", pub, local, want, out)
			}
		})
	}
}

// installationLaunchers is the launchers the last run gave the installation root.
func installationLaunchers(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "fugaro", "terraform", initProject, "installation", "gcp", "roots", "installation", "terraform.tfvars.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vars struct{ Launchers []string }
	if err := json.Unmarshal(data, &vars); err != nil {
		t.Fatal(err)
	}
	return vars.Launchers
}
