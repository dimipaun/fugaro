package credsvc

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestPersonalPoolEditWireRefusesAnUnknownOpAndAnExtraField(t *testing.T) {
	if PersonalPoolEditPath != "/v1/pool/personal/edit" {
		t.Fatalf("path moved: %q", PersonalPoolEditPath)
	}
	for _, c := range []struct {
		req  PersonalPoolEditRequest
		want string
	}{
		{PersonalPoolEditRequest{Op: "add", Pool: "mine", Rule: "failover", Members: []string{"a"}}, `{"op":"add","pool":"mine","rule":"failover","members":["a"]}`},
		{PersonalPoolEditRequest{Op: "remove", Pool: "mine", Members: []string{"a"}}, `{"op":"remove","pool":"mine","members":["a"]}`},
		{PersonalPoolEditRequest{Op: "rename", Pool: "mine", To: "new"}, `{"op":"rename","pool":"mine","to":"new"}`},
		{PersonalPoolEditRequest{Op: "move", Pool: "mine", To: "new", Members: []string{"a"}}, `{"op":"move","pool":"mine","to":"new","members":["a"]}`},
	} {
		b, err := json.Marshal(c.req)
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != c.want {
			t.Errorf("got %s, want %s", b, c.want)
		}
		got, err := readPersonalPoolEditRequest(b)
		if err != nil || !reflect.DeepEqual(got, c.req) {
			t.Errorf("reading %s: %+v, %v", b, got, err)
		}
	}
	for _, body := range []string{
		`{"op":"set","pool":"mine"}`,
		`{"pool":"mine"}`,
		`{"op":"add","pool":"mine","principal":{}}`,
		`{"op":"add","pool":"mine"}{}`,
	} {
		if _, err := readPersonalPoolEditRequest([]byte(body)); err == nil {
			t.Errorf("%s was accepted", body)
		}
	}
	b, err := json.Marshal(PersonalPoolEditAnswer{Pools: []PersonalPoolRecord{}})
	if err != nil || string(b) != `{"pools":[]}` {
		t.Errorf("answer: %s, %v", b, err)
	}
}
