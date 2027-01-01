package identitywire_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

func TestLaunchRouteAdmitsLaunchersOnly(t *testing.T) {
	rt, ok := identitywire.RouteFor(identitywire.LaunchPath)
	if !ok {
		t.Fatal("RouteFor(LaunchPath) is not found")
	}
	for _, c := range []identitywire.CallerClass{identitywire.ClassPerson, identitywire.ClassServiceAccount, identitywire.ClassOrchestrator} {
		if !rt.AdmitsClass(c) {
			t.Errorf("the launch route refuses the launcher class %q", c)
		}
	}
	if rt.AdmitsClass(identitywire.ClassJobAccount) || rt.OperatorsOnly {
		t.Error("the launch route admits a job account or is operators-only")
	}
}

func TestLaunchRequestRoundTrips(t *testing.T) {
	raw := `{"slug":"acme-sandbox","run":"fb-20261120-041919-8271","profile":"standard","entry":"base","timeout_seconds":3600,"services":["redis"],"slip":"s-1","person_slip":"p-1","resumes":"fb-20261119-041919-0000","attempt":"wi-1:2","probe":true}`
	var req identitywire.LaunchRequest
	if err := identitywire.DecodeStrict([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(req)
	if err != nil || string(out) != raw {
		t.Fatalf("round trip gave %s, %v", out, err)
	}
	if err := identitywire.DecodeStrict([]byte(`{"slug":"a","args":["x"]}`), &req); err == nil {
		t.Error("an unknown field, args, was accepted")
	}
}

// The tag set is pinned exactly: a field a caller could use to name a
// command, an env value, a job or an identity would give it reach the service
// never granted (D4607), and every field is omitempty, so a round trip cannot
// catch an added one.
func TestLaunchRequestFieldsAreBounded(t *testing.T) {
	rt := reflect.TypeOf(identitywire.LaunchRequest{})
	var got []string
	for i := range rt.NumField() {
		f := rt.Field(i)
		got = append(got, strings.Split(f.Tag.Get("json"), ",")[0])
		switch f.Type.Kind() {
		case reflect.String, reflect.Int, reflect.Bool:
		case reflect.Slice:
			if f.Type.Elem().Kind() != reflect.String {
				t.Errorf("field %s is a slice of %s", f.Name, f.Type.Elem())
			}
		default:
			t.Errorf("field %s has the unbounded type %s", f.Name, f.Type)
		}
	}
	want := []string{"slug", "run", "profile", "entry", "timeout_seconds", "services", "slip", "person_slip", "resumes", "attempt", "backend", "docker", "probe"}
	sort.Strings(got)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Errorf("LaunchRequest's fields are %v, want exactly %v", got, want)
	}
}

func TestLaunchServicesAreTheCatalogsClosedSet(t *testing.T) {
	if !slices.Equal(identitywire.LaunchServices, config.ServiceNames) {
		t.Errorf("LaunchServices %v differs from config.ServiceNames %v", identitywire.LaunchServices, config.ServiceNames)
	}
}

func TestLaunchRefusalReasonsAreShort(t *testing.T) {
	for _, typ := range []string{identitywire.LaunchNotAdmitted, identitywire.LaunchNoScope, identitywire.LaunchBadAsk, identitywire.LaunchNoTitle, identitywire.LaunchLaunched, identitywire.LaunchNotDeployed, identitywire.LaunchRejected, identitywire.LaunchResumeRefused, identitywire.LaunchHeld} {
		r, ok := identitywire.LaunchReason(typ)
		if !ok || len(identitywire.LaunchRefusalMessage(r)) >= 140 {
			t.Errorf("%s: reason %q ok=%v is missing or too long", typ, r, ok)
		}
	}
	if _, ok := identitywire.LaunchReason(identitywire.LaunchUnknown); ok {
		t.Error("unknown is not a refusal")
	}
	if len(identitywire.LaunchRefusalMessage(identitywire.LaunchRejectedForbidden)) >= 140 {
		t.Error("the 403 reason is too long")
	}
	if len(identitywire.LaunchHeldMessage) >= 140 {
		t.Error("the hold's message is too long")
	}
}
