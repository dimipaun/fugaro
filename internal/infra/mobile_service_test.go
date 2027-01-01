package infra

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

func TestSettleMobileService(t *testing.T) {
	all := slices.Sorted(maps.Values(mobileParts))
	at := func(parts ...string) []string {
		var out []string
		for _, p := range parts {
			out = append(out, mobileParts[p])
		}
		return out
	}
	for name, tc := range map[string]struct {
		vars           string
		state, tainted []string
		orchestrator   bool
		held           any // nil for no key at all
		drops          []string
	}{
		"nothing recorded, nothing there": {vars: `{}`},
		"off, nothing there":              {vars: `{"enable_mobile_service": false}`},
		"on, nothing there yet":           {vars: `{"enable_mobile_service": true}`, held: []any{}},
		"on and whole":                    {vars: `{"enable_mobile_service": true, "mobile_service_held": ["key"]}`, state: all},
		"on, half created": {vars: `{"enable_mobile_service": true}`, state: at("account", "service", "key"), tainted: at("service"),
			held: []any{"account", "key"}, drops: at("service")},
		"off, as an older release recorded phones": {vars: `{"enable_mobile_service": false}`, state: all,
			held: []any{"account", "key", "public", "ring", "role", "service"}},
		"on, its public binding gone from the cloud": {vars: `{"enable_mobile_service": true}`, state: WithoutMobilePublic(all),
			held: []any{"account", "key", "ring", "role", "service"}},
		"another machine's": {vars: `{}`, state: all,
			held: []any{"account", "key", "public", "ring", "role", "service"}},
		"the key of a retiring orchestrator": {vars: `{}`, state: at("ring", "key", "role")},
		"the key is the orchestrator's":      {vars: `{"enable_mobile_service": false}`, state: at("ring", "key", "role"), orchestrator: true},
	} {
		t.Run(name, func(t *testing.T) {
			out, drops, err := SettleMobileService([]byte(tc.vars), MobileFacts{State: tc.state, Tainted: tc.tainted, OrchestratorStays: tc.orchestrator})
			if err != nil {
				t.Fatal(err)
			}
			var before, doc map[string]any
			if err := json.Unmarshal([]byte(tc.vars), &before); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatal(err)
			}
			if doc[MobileServiceKey] != before[MobileServiceKey] {
				t.Errorf("the switch moved from %v to %v", before[MobileServiceKey], doc[MobileServiceKey])
			}
			held, ok := doc[mobileServiceHeld]
			if ok != (tc.held != nil) || ok && !slices.Equal(held.([]any), tc.held.([]any)) {
				t.Errorf("held = %v (%v), want %v", held, ok, tc.held)
			}
			slices.Sort(tc.drops)
			if !slices.Equal(drops, tc.drops) {
				t.Errorf("drops = %v, want %v", drops, tc.drops)
			}
		})
	}
}

// The account comes before the service only when asked for.
func TestSettleMobileServiceMakesTheAccountFirst(t *testing.T) {
	out, _, err := SettleMobileService([]byte(`{}`), MobileFacts{Account: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := `"mobile_service_held":["account"]`; !strings.Contains(strings.Join(strings.Fields(string(out)), ""), want) {
		t.Errorf("settled %s, want %s", out, want)
	}
}

// An earlier release's database role stays while a service that may need it is
// there, and goes once that service is proven to need none.
func TestKeepMobileDatabase(t *testing.T) {
	service := mobileParts["service"]
	for name, tc := range map[string]struct {
		vars   string
		state  []string
		proven bool
		kept   bool
		drops  bool
	}{
		"never held":                 {vars: `{}`, state: []string{service}},
		"an older service may serve": {vars: `{}`, state: []string{service, MobileDatabaseAddress}, kept: true},
		"said so already":            {vars: `{"mobile_database_kept": true}`, state: []string{service, MobileDatabaseAddress}, kept: true},
		"proven":                     {vars: `{"mobile_database_kept": true}`, state: []string{service, MobileDatabaseAddress}, proven: true, drops: true},
		"no service":                 {vars: `{"mobile_database_kept": true}`, state: []string{MobileDatabaseAddress}, drops: true},
		"gone":                       {vars: `{"mobile_database_kept": true}`, state: []string{service}, proven: true},
	} {
		out, drops, err := KeepMobileDatabase([]byte(tc.vars), tc.state, tc.proven)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(out), mobileDatabaseKept); got != tc.kept {
			t.Errorf("%s: %s, want kept %v", name, out, tc.kept)
		}
		if (len(drops) == 1) != tc.drops {
			t.Errorf("%s: drops %q", name, drops)
		}
	}
}

// The document of a run's own last write wins whole: a held list it dropped does
// not come back from the one the run started with.
func TestCarriedMobileServiceTakesTheLastDocument(t *testing.T) {
	vars := []byte(`{}`)
	var err error
	for _, prev := range []string{`{"enable_mobile_service": true, "mobile_service_held": []}`, `{"enable_mobile_service": true}`} {
		if vars, err = CarriedMobileService(vars, []byte(prev)); err != nil {
			t.Fatal(err)
		}
	}
	if s := string(vars); strings.Contains(s, mobileServiceHeld) || !strings.Contains(s, MobileServiceKey) {
		t.Errorf("carried %s", s)
	}
}

// goldenMobileState is a state holding the service the golden mobile plan
// creates, its values edited by edit.
func goldenMobileState(t *testing.T, edit func(container map[string]any)) *tf.State {
	t.Helper()
	return goldenMobileTemplate(t, func(template map[string]any) { edit(template["containers"].([]any)[0].(map[string]any)) })
}

func goldenMobileTemplate(t *testing.T, edit func(template map[string]any)) *tf.State {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("tf", "testdata", "golden", "installation-mobile.plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var plan tf.Plan
	if err := json.Unmarshal(b, &plan); err != nil {
		t.Fatal(err)
	}
	for _, rc := range plan.ResourceChanges {
		if rc.Address != mobileParts["service"] {
			continue
		}
		after := rc.Change.After
		edit(after["template"].([]any)[0].(map[string]any))
		raw, err := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{"child_modules": []any{
			map[string]any{"resources": []any{map[string]any{"address": rc.Address, "values": after}}}}}}})
		if err != nil {
			t.Fatal(err)
		}
		var st tf.State
		if err := json.Unmarshal(raw, &st); err != nil {
			t.Fatal(err)
		}
		return &st
	}
	t.Fatal("the golden plan holds no mobile service")
	return nil
}

// What the state's service runs is what every other apply keeps, over this
// machine's older document and over an output a failed apply recorded.
func TestSettleMobileServiceKeepsWhatRuns(t *testing.T) {
	const image = "us-east5-docker.pkg.dev/p/g/o/fugaro-credentials:9.0.0@sha256:aa"
	st := goldenMobileState(t, func(c map[string]any) {
		c["image"] = image
		c["env"] = append(c["env"].([]any), map[string]any{"name": "FUGARO_IMPLICIT_ADMINS", "value": `["owner@example.com"]`},
			map[string]any{"name": "FUGARO_FIREBASE_API_KEY", "value": "a-web-key"})
	})
	out, _, err := SettleMobileService([]byte(`{"enable_mobile_service": true, "mobile_service_config": {"image": "older"}}`),
		MobileFacts{State: st.Addresses(), Running: RunningMobileConfig(st), Prior: InstallationOutputs{MobileServiceConfig: json.RawMessage(`{"image": "never ran"}`)}})
	if err != nil {
		t.Fatal(err)
	}
	config, err := MobileServiceConfigOf(out)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Image           string           `json:"image"`
		FirebaseProject string           `json:"firebase_project"`
		RTDBURL         string           `json:"rtdb_url"`
		URL             string           `json:"url"`
		JobAccounts     []map[string]any `json:"job_accounts"`
		ImplicitAdmins  []string         `json:"implicit_admins"`
		APIKey          string           `json:"firebase_api_key"`
	}
	if err := json.Unmarshal(config, &got); err != nil {
		t.Fatal(err)
	}
	if got.Image != image || MobileConfigImage(config) != image || got.FirebaseProject == "" || got.RTDBURL == "" || got.URL == "" ||
		len(got.JobAccounts) == 0 || !slices.Equal(got.ImplicitAdmins, []string{"owner@example.com"}) || got.APIKey != "a-web-key" {
		t.Errorf("the settled config is %s", config)
	}
}

// A service this release cannot read whole is no config at all, and never half
// of one.
func TestRunningMobileConfigIsWholeOrNothing(t *testing.T) {
	for name, edit := range map[string]func(map[string]any){
		"no environment": func(c map[string]any) { delete(c, "env") },
		"no image":       func(c map[string]any) { delete(c, "image") },
	} {
		if got := RunningMobileConfig(goldenMobileState(t, edit)); got != nil {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := RunningMobileConfig(&tf.State{}); got != nil {
		t.Errorf("an empty state: %s", got)
	}
}

// Only what the cloud holds and the state does not is adopted, at the module's
// own addresses.
func TestMailboxKeyImports(t *testing.T) {
	for _, i := range MailboxKeyImports(&tf.State{}, "ring", "key") {
		checkModuleAddress(t, i.To)
	}
	if got := MailboxKeyImports(&tf.State{}, "ring", "key"); len(got) != 2 {
		t.Errorf("imports %v, want the ring and the key", got)
	}
	if got := MailboxKeyImports(&tf.State{}, "ring", ""); len(got) != 1 || got[0].ID != "ring" {
		t.Errorf("imports %v, want the ring alone", got)
	}
	var held tf.State
	if err := json.Unmarshal([]byte(`{"values":{"root_module":{"resources":[{"address":"`+mailboxRingAddress+`"},{"address":"`+mailboxKeyAddress+`"}]}}}`), &held); err != nil {
		t.Fatal(err)
	}
	if got := MailboxKeyImports(&held, "ring", "key"); len(got) != 0 || !MailboxKeyInState(&held) {
		t.Errorf("a key the state holds was imported again: %v", got)
	}
}

// A try is counted from what the state's service says, and it outlives the next
// update's own write of the config.
func TestNextMobileAttempt(t *testing.T) {
	st := goldenMobileState(t, func(map[string]any) {})
	vars := `{"enable_mobile_service": true, "credentials_service": {"image": "i", "firebase_project": "f", "rtdb_url": "r"}, "mobile_service_config": `
	attempt := func(doc []byte) string {
		t.Helper()
		config, err := MobileServiceConfigOf(doc)
		if err != nil {
			t.Fatal(err)
		}
		var got struct{ Attempt json.Number }
		if err := json.Unmarshal(config, &got); err != nil {
			t.Fatal(err)
		}
		return got.Attempt.String()
	}
	doc := []byte(vars + string(RunningMobileConfig(st)) + `}`)
	if got := attempt(doc); got != "" {
		t.Fatalf("a service on its first try reads attempt %s", got)
	}
	for _, want := range []string{"1", "2"} {
		next, err := NextMobileAttempt(doc)
		if err != nil || attempt(next) != want {
			t.Fatalf("attempt %s, %v, want %s", attempt(next), err, want)
		}
		st := goldenMobileTemplate(t, func(template map[string]any) { template["labels"].(map[string]any)[mobileAttemptLabel] = want })
		doc = []byte(vars + string(RunningMobileConfig(st)) + `}`)
		if on, err := SetMobileServiceOn(doc, ""); err != nil || attempt(on) != want {
			t.Errorf("the next update has attempt %s, %v, want %s", attempt(on), err, want)
		}
	}
	if _, err := NextMobileAttempt([]byte(`{}`)); err == nil {
		t.Error("a document with no service has an attempt")
	}
}

// Each service's attempt is the state's, whatever the tfvars say, and one
// more only where the state already holds the image the tfvars name.
func TestSettleAttempts(t *testing.T) {
	state := func(addr, label string) *tf.State {
		var st tf.State
		raw := `{"format_version":"1.0","values":{"root_module":{"child_modules":[{"resources":[{"address":"` + addr + `","values":{"template":[{"labels":{` +
			label + `},"containers":[{"image":"new"}]}]}}]}]}}}`
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		return &st
	}
	const at2 = `"fugaro_attempt":"2"`
	for key, addr := range attemptServices {
		for name, tc := range map[string]struct {
			state *tf.State
			svc   string
			again bool
			want  any
		}{
			"none anywhere":                {state(addr, ""), `{"image":"new"}`, false, nil},
			"a first retry":                {state(addr, ""), `{"image":"new"}`, true, 1.0},
			"another machine's tfvars":     {state(addr, at2), `{"image":"new"}`, false, 2.0},
			"tfvars of a try that was not": {state(addr, ""), `{"image":"new","attempt":5}`, false, nil},
			"counts on from the state":     {state(addr, at2), `{"image":"new","attempt":1}`, true, 3.0},
			"a new image needs no try":     {state(addr, at2), `{"image":"newer"}`, true, 2.0},
			"a state without the service":  {&tf.State{}, `{"image":"new","attempt":5}`, true, 5.0},
		} {
			t.Run(key+", "+name, func(t *testing.T) {
				var again []string
				if tc.again {
					again = []string{key}
				}
				next, moved, err := SettleAttempts([]byte(`{"`+key+`":`+tc.svc+`}`), tc.state, again)
				var doc map[string]map[string]any
				if slices.Contains(moved, key) != strings.Contains(tc.svc, "newer") {
					t.Errorf("moved = %v for %s", moved, tc.svc)
				}
				if err != nil || json.Unmarshal(next, &doc) != nil || doc[key]["attempt"] != tc.want {
					t.Errorf("attempt %v, %v; want %v", doc[key]["attempt"], err, tc.want)
				}
			})
		}
	}
	if next, _, err := SettleAttempts([]byte(`{}`), state(credentialsServiceAddress, at2), []string{"credentials_service"}); err != nil || string(next) != `{}` {
		t.Errorf("tfvars with no service became %s, %v", next, err)
	}
}
