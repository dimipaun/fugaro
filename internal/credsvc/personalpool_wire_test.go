package credsvc

import (
	"encoding/json"
	"testing"
)

func TestPersonalPoolWireShapesAreStable(t *testing.T) {
	if PersonalPoolListPath != "/v1/pool/personal/list" || PersonalPoolRmPath != "/v1/pool/personal/rm" {
		t.Fatalf("paths moved: %q %q", PersonalPoolListPath, PersonalPoolRmPath)
	}
	for _, c := range []struct {
		name string
		v    any
		want string
	}{
		{"list request", PersonalPoolListRequest{}, `{}`},
		{"list answer", PersonalPoolListAnswer{Pools: []PersonalPoolRecord{}}, `{"pools":[]}`},
		{"rm request", PersonalPoolRmRequest{Pool: "mine"}, `{"pool":"mine"}`},
		{"rm answer", PersonalPoolRmAnswer{Pool: "mine", Removed: true}, `{"pool":"mine","removed":true}`},
	} {
		b, err := json.Marshal(c.v)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("%s: got %s, want %s", c.name, b, c.want)
		}
	}
}
