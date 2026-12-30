package cli

//fugaro:labels doctor,access

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func TestCallerRole(t *testing.T) {
	const (
		me     = "user:me@example.com"
		bucket = "fugaro-tfstate-proj-1234"
		create = "storage.objects.create"
	)
	grant := func(role accesslib.Role, scope string) accesslib.Grant { return userStored(t, me, role, scope) }
	cases := []struct {
		name  string
		setup func(*localcfg.Config, *gcpfake.RTDB, *gcpfake.GCS)
		want  callerRoleAnswer
	}{
		{"admin", func(_ *localcfg.Config, db *gcpfake.RTDB, _ *gcpfake.GCS) {
			db.Set(accesslib.PathNode, accessNodeDoc(grant(accesslib.RoleAdmin, "project")))
		}, callerRoleAnswer{Member: me, Role: "admin", Converges: true}},
		{"operator without bucket write", func(_ *localcfg.Config, db *gcpfake.RTDB, _ *gcpfake.GCS) {
			db.Set(accesslib.PathNode, accessNodeDoc(grant(accesslib.RoleOperator, "project")))
		}, callerRoleAnswer{Member: me, Role: "operator"}},
		{"viewer without bucket write", func(_ *localcfg.Config, db *gcpfake.RTDB, _ *gcpfake.GCS) {
			db.Set(accesslib.PathNode, accessNodeDoc(grant(accesslib.RoleViewer, "project")))
		}, callerRoleAnswer{Member: me, Role: "viewer"}},
		{"operator with bucket write", func(_ *localcfg.Config, db *gcpfake.RTDB, g *gcpfake.GCS) {
			db.Set(accesslib.PathNode, accessNodeDoc(grant(accesslib.RoleOperator, "project")))
			g.SetHeldPermissions(bucket, create)
		}, callerRoleAnswer{Member: me, Role: "operator", Converges: true}},
		{"none with bucket write", func(_ *localcfg.Config, db *gcpfake.RTDB, g *gcpfake.GCS) {
			db.Set(accesslib.PathNode, accessNodeDoc(userStored(t, "user:other@example.com", accesslib.RoleAdmin, "project")))
			g.SetHeldPermissions(bucket, create)
		}, callerRoleAnswer{Member: me, Role: "none", Converges: true}},
		{"the configured state bucket", func(lc *localcfg.Config, db *gcpfake.RTDB, g *gcpfake.GCS) {
			lc.Terraform.StateBucket = "my-state"
			db.Set(accesslib.PathNode, accessNodeDoc(grant(accesslib.RoleOperator, "project")))
			g.SetHeldPermissions("my-state", create)
		}, callerRoleAnswer{Member: me, Role: "operator", Converges: true}},
		{"no backend", func(lc *localcfg.Config, _ *gcpfake.RTDB, _ *gcpfake.GCS) {
			lc.Budget = nil
		}, callerRoleAnswer{Converges: true}},
		{"unmigrated roster", func(*localcfg.Config, *gcpfake.RTDB, *gcpfake.GCS) {}, callerRoleAnswer{Converges: true}},
		{"failed role read", func(_ *localcfg.Config, db *gcpfake.RTDB, _ *gcpfake.GCS) {
			db.DenyRead(accesslib.PathNode)
		}, callerRoleAnswer{Converges: true}},
		{"failed probe", func(_ *localcfg.Config, db *gcpfake.RTDB, g *gcpfake.GCS) {
			db.Set(accesslib.PathNode, accessNodeDoc(grant(accesslib.RoleOperator, "project")))
			g.RefuseTestPermissions(bucket)
		}, callerRoleAnswer{Converges: true}},
		{"a brief error on the probe", func(lc *localcfg.Config, db *gcpfake.RTDB, _ *gcpfake.GCS) {
			db.Set(accesslib.PathNode, accessNodeDoc(grant(accesslib.RoleOperator, "project")))
			to, err := url.Parse(lc.Endpoints.Storage)
			if err != nil {
				t.Fatal(err)
			}
			fake := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: to.Scheme, Host: to.Host})
			var seen atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if seen.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				fake.ServeHTTP(w, r)
			}))
			t.Cleanup(srv.Close)
			lc.Endpoints.Storage = srv.URL + to.Path
		}, callerRoleAnswer{Member: me, Role: "operator"}},
		{"no credential", func(_ *localcfg.Config, db *gcpfake.RTDB, _ *gcpfake.GCS) {
			db.Set(accesslib.PathNode, accessNodeDoc(grant(accesslib.RoleOperator, "project")))
			userCallerLookup = func(context.Context) (string, error) { return "", errors.New("no credential") }
		}, callerRoleAnswer{Converges: true}},
		{"deadline", func(_ *localcfg.Config, db *gcpfake.RTDB, _ *gcpfake.GCS) {
			db.Set(accesslib.PathNode, accessNodeDoc(grant(accesslib.RoleOperator, "project")))
			old := callerRoleTimeout
			callerRoleTimeout = 50 * time.Millisecond
			t.Cleanup(func() { callerRoleTimeout = old })
			userCallerLookup = func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }
		}, callerRoleAnswer{Converges: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			userPairAs(t, me)
			db, g := gcpfake.NewRTDB(t), gcpfake.NewGCS(t)
			lc := &localcfg.Config{Name: "acme", GCPProject: "proj-1234", Budget: &localcfg.Budget{RTDBURL: db.URL},
				Endpoints: localcfg.Endpoints{NoAuth: true, Storage: g.URL + "/storage/v1/"}}
			tc.setup(lc, db, g)
			if got := callerRole(context.Background(), lc); got != tc.want {
				t.Errorf("callerRole = %+v, want %+v", got, tc.want)
			}
		})
	}
}
