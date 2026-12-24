package testreg

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestRunResultIgnoresUnknownFields(t *testing.T) {
	const doc = `{"run":"r1","pr":7,"later":1,"loop":{"seconds":2,"later":true},
		"selection":{"total":3,"loop":[{"path":"a_test.go","later":"x"}]}}`
	var got RunResult
	if err := json.Unmarshal([]byte(doc), &got); err != nil {
		t.Fatal(err)
	}
	want := RunResult{Run: "r1", PR: 7, Loop: Split{Seconds: 2},
		Selection: &Selection{Total: 3, Loop: []Pick{{Path: "a_test.go"}}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestStubsReturnEmpty(t *testing.T) {
	ctx := context.Background()
	var store Store = StubStore{}
	var selector Selector = StubSelector{}
	called := false
	reg, err := store.Fold(ctx, func(*Registry) { called = true })
	if err != nil || called || !reflect.DeepEqual(reg, Registry{}) {
		t.Errorf("Fold = %+v, %v, edit called %v", reg, err, called)
	}
	if reg, err := store.Load(ctx); err != nil || !reflect.DeepEqual(reg, Registry{}) {
		t.Errorf("Load = %+v, %v", reg, err)
	}
	if err := store.Record(ctx, RunResult{}); err != nil {
		t.Error(err)
	}
	if sel, err := selector.Select(ctx, Request{}); err != nil || !reflect.DeepEqual(sel, Selection{}) {
		t.Errorf("Select = %+v, %v", sel, err)
	}
}
