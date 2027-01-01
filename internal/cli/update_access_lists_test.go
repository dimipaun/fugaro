package cli

//fugaro:labels update,user

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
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
