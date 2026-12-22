package infra

import (
	"context"
	"io"
	"reflect"
	"testing"
)

func TestTeardownStubPlansNothing(t *testing.T) {
	ctx := context.Background()
	p, err := PlanTeardown(ctx, TeardownInput{Project: "acme", GCPProject: "proj-1234"})
	if err != nil || !reflect.ValueOf(p).IsZero() {
		t.Fatalf("plan %+v, %v", p, err)
	}
	if err := Quiesce(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := ApplyTeardown(ctx, p, io.Discard); err != nil {
		t.Fatal(err)
	}
}
