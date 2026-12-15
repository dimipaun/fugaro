package gcpfake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
)

func TestGCSFakeWithRealClient(t *testing.T) {
	ctx := context.Background()
	g := NewGCS(t)
	c := g.Client(t)
	obj := c.Bucket("runs").Object("runs/acme-app/x/task.json")
	w := obj.If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
	_, _ = w.Write([]byte("{}"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	gen := w.Attrs().Generation
	w = obj.If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
	_, _ = w.Write([]byte("{}"))
	if err := w.Close(); err == nil {
		t.Fatal("DoesNotExist overwrite succeeded")
	}
	r, err := obj.NewReader(ctx)
	if err != nil || r.Attrs.Generation != gen {
		t.Fatalf("reader gen = %v, %v", r, err)
	}
	data, _ := io.ReadAll(r)
	r.Close()
	if string(data) != "{}" {
		t.Fatalf("data = %q", data)
	}
	it := c.Bucket("runs").Objects(ctx, &storage.Query{Prefix: "runs/", Delimiter: "/"})
	a, err := it.Next()
	if err != nil || a.Prefix != "runs/acme-app/" {
		t.Fatalf("prefix listing = %+v, %v", a, err)
	}
	if _, err := it.Next(); !errors.Is(err, iterator.Done) {
		t.Fatalf("second item = %v", err)
	}
	if err := obj.If(storage.Conditions{GenerationMatch: gen + 1}).Delete(ctx); err == nil {
		t.Fatal("mismatched delete succeeded")
	}
	if err := obj.If(storage.Conditions{GenerationMatch: gen}).Delete(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := obj.Attrs(ctx); !errors.Is(err, storage.ErrObjectNotExist) {
		t.Fatalf("after delete: %v", err)
	}
}

// TestGCSFakeResumableUpload covers the path the client takes above its
// chunk size: an initiating POST, then chunks sent to the session URL.
func TestGCSFakeResumableUpload(t *testing.T) {
	ctx := context.Background()
	g := NewGCS(t)
	obj := g.Client(t).Bucket("runs").Object("cache/big")
	want := bytes.Repeat([]byte("0123456789abcdef"), 40_000) // 640 KB: three 256 KiB chunks
	w := obj.If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
	w.ChunkSize = 256 * 1024
	if _, err := w.Write(want); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := obj.NewReader(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if !bytes.Equal(got, want) || r.Attrs.Generation != w.Attrs().Generation {
		t.Fatalf("read %d bytes at generation %d, wrote %d at %d", len(got), r.Attrs.Generation, len(want), w.Attrs().Generation)
	}
	var chunks int
	for _, req := range g.Requests() {
		if strings.Contains(req.Query, "upload_id=") {
			chunks++
		}
	}
	if chunks < 3 {
		t.Fatalf("%d resumable chunks, want at least 3", chunks)
	}
}

// TestGCSFakeRefusesUnimplementedPreconditions: a precondition the fake
// does not evaluate must fail the test rather than pass unchecked.
func TestGCSFakeRefusesUnimplementedPreconditions(t *testing.T) {
	ctx := context.Background()
	g := NewGCS(t)
	var mu sync.Mutex
	var unhandled []string
	g.failf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		unhandled = append(unhandled, fmt.Sprintf(format, args...))
	}
	reported := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := len(unhandled)
		unhandled = nil
		return n
	}
	obj := g.Client(t).Bucket("runs").Object("k")
	w := obj.NewWriter(ctx)
	_, _ = w.Write([]byte("v1"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	mg := w.Attrs().Metageneration
	calls := map[string]func() error{
		"upload": func() error {
			w := obj.If(storage.Conditions{MetagenerationNotMatch: mg + 1}).NewWriter(ctx)
			_, _ = w.Write([]byte("v2"))
			return w.Close()
		},
		"delete":                   func() error { return obj.If(storage.Conditions{GenerationNotMatch: 1}).Delete(ctx) },
		"delete by metageneration": func() error { return obj.If(storage.Conditions{MetagenerationMatch: mg}).Delete(ctx) },
		"patch by metageneration": func() error {
			_, err := obj.If(storage.Conditions{MetagenerationMatch: mg}).Update(ctx, storage.ObjectAttrsToUpdate{CustomTime: time.Now()})
			return err
		},
		"patch": func() error {
			_, err := obj.If(storage.Conditions{MetagenerationNotMatch: mg + 1}).Update(ctx, storage.ObjectAttrsToUpdate{CustomTime: time.Now()})
			return err
		},
	}
	for name, call := range calls {
		reported()
		if err := call(); err == nil {
			t.Errorf("%s with an unimplemented precondition succeeded", name)
		}
		if reported() == 0 {
			t.Errorf("%s with an unimplemented precondition was not reported", name)
		}
	}
}

// A bucket insert gives the bucket the project's convenience bindings, and
// a policy set must carry the etag of the policy it replaces.
func TestGCSBucketInsertAndSetPolicy(t *testing.T) {
	g := NewGCS(t)
	g.AddProject("proj-1234", 42)
	c := &http.Client{}
	do := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(method, g.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	if code, _ := do("POST", "/storage/v1/b?project=other-project", `{"name":"b1"}`); code != 403 {
		t.Fatalf("insert into an unknown project: %d", code)
	}
	code, out := do("POST", "/storage/v1/b?project=proj-1234", `{"name":"b1","labels":{"fugaro":"tfstate"}}`)
	if code != 200 || out["projectNumber"] != "42" {
		t.Fatalf("insert: %d %v", code, out)
	}
	if code, _ := do("POST", "/storage/v1/b?project=proj-1234", `{"name":"b1"}`); code != 409 {
		t.Fatalf("second insert: %d", code)
	}
	if got := g.Inserted("b1")["labels"]; !reflect.DeepEqual(got, map[string]any{"fugaro": "tfstate"}) {
		t.Fatalf("inserted labels = %v", got)
	}
	if !reflect.DeepEqual(g.BucketPolicy("b1"), ConvenienceBindings("proj-1234")) {
		t.Fatalf("policy = %v", g.BucketPolicy("b1"))
	}
	etag := g.BucketPolicyEtag("b1")
	if code, _ := do("PUT", "/storage/v1/b/b1/iam", `{"etag":"stale","bindings":[]}`); code != 412 {
		t.Fatalf("stale set: %d", code)
	}
	if code, _ := do("PUT", "/storage/v1/b/b1/iam", `{"etag":"`+etag+`","bindings":[{"role":"r","members":["user:a@example.com"]}]}`); code != 200 {
		t.Fatalf("set: %d", code)
	}
	if got := g.BucketPolicy("b1"); len(got) != 1 || got[0].Role != "r" || g.BucketPolicyEtag("b1") == etag {
		t.Fatalf("after set: %v, etag %s", got, g.BucketPolicyEtag("b1"))
	}
	if code, _ := do("PUT", "/storage/v1/b/b1/iam", `{"etag":"`+etag+`","bindings":[]}`); code != 412 {
		t.Fatalf("set with the old etag: %d", code)
	}
}

// AnswerMissingAs403 models a caller without storage.objects.list: a missing
// object under the prefix answers 403, a missing one elsewhere still 404, and
// a present one under the prefix is read as usual.
func TestGCSFakeAnswersMissingAs403UnderPrefix(t *testing.T) {
	ctx := context.Background()
	g := NewGCS(t)
	g.AnswerMissingAs403("runs", "tokens/")
	g.Put("runs", "tokens/acme-app/r1/budget-token", []byte("x"))
	c := g.Client(t)
	status := func(name string) int {
		_, err := c.Bucket("runs").Object(name).NewReader(ctx)
		var ae *googleapi.Error
		switch {
		case err == nil:
			return http.StatusOK
		case errors.As(err, &ae):
			return ae.Code
		case errors.Is(err, storage.ErrObjectNotExist):
			return http.StatusNotFound
		}
		t.Fatalf("read %s: %v", name, err)
		return 0
	}
	for name, want := range map[string]int{
		"tokens/acme-app/r2/budget-token": http.StatusForbidden,
		"runs/acme-app/r2/task.json":      http.StatusNotFound,
		"tokens/acme-app/r1/budget-token": http.StatusOK,
	} {
		if got := status(name); got != want {
			t.Errorf("read %s = %d, want %d", name, got, want)
		}
	}
}

// TestFakePatchMovesUpdated: a metadata patch (a lease renewal or a pin) moves
// the object's updated and metageneration, leaves its generation and its body
// alone, and carries the metadata the patch set — all stamped by the fake's
// own clock, which SetClock fixes.
func TestFakePatchMovesUpdated(t *testing.T) {
	ctx := context.Background()
	g := NewGCS(t)
	base := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	g.SetClock(func() time.Time { return base })
	obj := g.Client(t).Bucket("runs").Object("fugaro/leases/update")
	w := obj.NewWriter(ctx)
	_, _ = w.Write([]byte(`{"holder":{"host":"builder-7"}}`))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := obj.Attrs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !before.Updated.Equal(base) {
		t.Fatalf("the object's updated = %v, want the fake's clock %v", before.Updated, base)
	}
	later := base.Add(2 * time.Minute)
	g.SetClock(func() time.Time { return later })
	if _, err := obj.Update(ctx, storage.ObjectAttrsToUpdate{Metadata: map[string]string{"fugaro-pin": "layer@7"}}); err != nil {
		t.Fatal(err)
	}
	after, err := obj.Attrs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Updated.Equal(later) {
		t.Fatalf("a metadata patch left updated at %v, want %v", after.Updated, later)
	}
	if after.Metageneration != before.Metageneration+1 {
		t.Fatalf("metageneration = %d, want %d", after.Metageneration, before.Metageneration+1)
	}
	if after.Generation != before.Generation {
		t.Fatalf("a metadata patch moved the generation from %d to %d", before.Generation, after.Generation)
	}
	if got := after.Metadata["fugaro-pin"]; got != "layer@7" {
		t.Fatalf("the patch's metadata = %v, want fugaro-pin layer@7", after.Metadata)
	}
}

// TestFakeSendsDate: every answer carries the fake's clock in its Date header,
// which is the server time a caller judges a lease's age against (R4), not the
// machine's real clock net/http would stamp.
func TestFakeSendsDate(t *testing.T) {
	g := NewGCS(t)
	noon := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	g.SetClock(func() time.Time { return noon })
	g.Put("runs", "fugaro/leases/update", []byte(`{}`))
	resp, err := http.Get(g.URL + "/storage/v1/b/runs/o/fugaro/leases/update")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if got, want := resp.Header.Get("Date"), noon.Format(http.TimeFormat); got != want {
		t.Fatalf("Date header = %q, want %q", got, want)
	}
}
