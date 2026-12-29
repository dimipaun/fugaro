package infra

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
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
		"turned off": {vars: `{"enable_mobile_service": false}`, state: all,
			held: []any{"account", "database", "key", "ring", "role"}, drops: at("service", "public")},
		"another machine's": {vars: `{}`, state: all,
			held: []any{"account", "database", "key", "public", "ring", "role", "service"}},
		"the key of a retiring orchestrator": {vars: `{}`, state: at("ring", "key", "role")},
		"the key is the orchestrator's":      {vars: `{"enable_mobile_service": false}`, state: at("ring", "key", "role"), orchestrator: true},
	} {
		t.Run(name, func(t *testing.T) {
			out, drops, err := SettleMobileService([]byte(tc.vars), tc.state, tc.tainted, InstallationOutputs{}, tc.orchestrator)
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

// An off recorded on one machine holds on every other: its update leaves no
// public service in the state, and that is what the others go by.
func TestMobileServiceWanted(t *testing.T) {
	for vars, want := range map[string]bool{
		`{}`: false,
		`{"enable_mobile_service": true, "mobile_service_held": []}`:              true,
		`{"enable_mobile_service": false, "mobile_service_held": ["public"]}`:     false,
		`{"mobile_service_held": ["account", "public", "service"]}`:               true,
		`{"mobile_service_held": ["account", "database", "key", "ring", "role"]}`: false,
	} {
		if got, err := MobileServiceWanted([]byte(vars), false); err != nil || got != want {
			t.Errorf("%s: %v, %v, want %v", vars, got, err, want)
		}
	}
}
