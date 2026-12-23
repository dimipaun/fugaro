package runstore

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestRecordWaitsOn(t *testing.T) {
	rec := Record{WaitsOn: []WaitsOn{{Repo: "acme/lib", PR: 7, Publication: "lib", Version: "1.0-rc1", Run: "20261222-090000-0001"}}}
	roundTripRecord(t, rec, `"waits_on":[{"repo":"acme/lib","pr":7,"publication":"lib","version":"1.0-rc1","run":"20261222-090000-0001"}]`)
}

func TestRecordBumped(t *testing.T) {
	rec := Record{Outcome: OutcomeReleasePending, Bumped: []Bump{
		{Name: "lib", From: "1.0-rc1", To: "1.0", By: BumpByReleased},
		{Name: "api", From: "2.0-rc1", By: BumpByAgent},
	}}
	roundTripRecord(t, rec, `"bumped":[{"name":"lib","from":"1.0-rc1","to":"1.0","by":"released"},{"name":"api","from":"2.0-rc1","by":"agent"}]`)
}

func roundTripRecord(t *testing.T, rec Record, want string) {
	t.Helper()
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), want) {
		t.Fatalf("%s does not hold %s", b, want)
	}
	var got Record
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.WaitsOn, rec.WaitsOn) || !reflect.DeepEqual(got.Bumped, rec.Bumped) {
		t.Fatalf("round trip: %+v", got)
	}
	empty, err := json.Marshal(Record{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(empty), "waits_on") || strings.Contains(string(empty), "bumped") {
		t.Fatalf("an empty record names them: %s", empty)
	}
}
