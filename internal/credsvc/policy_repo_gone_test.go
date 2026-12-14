package credsvc

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

type pathRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *pathRecorder) Get(_ context.Context, path string, _ any) (bool, error) {
	r.mu.Lock()
	r.paths = append(r.paths, path)
	r.mu.Unlock()
	return false, nil
}

// TestPolicyRepoGone: the policy reader has no per-repository method, so a stray
// config/policy/repos child in the database is never read by the service (T14).
func TestPolicyRepoGone(t *testing.T) {
	if _, ok := reflect.TypeOf(RTDBPolicy{}).MethodByName("Admissions"); ok {
		t.Error("RTDBPolicy still reads a repository's own node")
	}
	if _, ok := reflect.TypeOf((*PolicyReader)(nil)).Elem().MethodByName("Admissions"); ok {
		t.Error("PolicyReader still has an Admissions method")
	}
	rec := &pathRecorder{}
	if _, _, err := (RTDBPolicy{DB: rec}).Shared(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, p := range rec.paths {
		if p != projectpolicy.PathShared() {
			t.Errorf("the policy reader read %s, want only the shared node", p)
		}
	}
}
