package cli

//fugaro:labels sharedcfg

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func legacyRig(t *testing.T, file string) *pubRig {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	r := newPubRig(t, file)
	marker := `{"version":1,"name":"belong","gcp_project":"fugaro-belong"}`
	if err := r.bucket().Put(context.Background(), infra.ProjectMarkerObject, []byte(marker), "application/json"); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *pubRig) legacy() []byte {
	r.t.Helper()
	data, _, err := r.bucket().Read(context.Background(), infra.SharedConfigObject)
	if err != nil {
		r.t.Fatalf("the legacy copy is not there: %v", err)
	}
	return data
}

func (r *pubRig) publishLegacy() {
	r.t.Helper()
	if _, _, err := publishSharedWarn(context.Background(), r.lc(), func(m string) { r.t.Log(m) }); err != nil {
		r.t.Fatal(err)
	}
}

func (r *pubRig) fetch() (*localcfg.Config, error) {
	c, _, err := fetchSharedConfig(context.Background(), func(k string) string {
		if k == "XDG_CACHE_HOME" {
			return r.t.TempDir()
		}
		return ""
	}, time.Now(), "belong", "fugaro-belong")
	return c, err
}

func TestLegacyCopyIsTheSharedProjection(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	r.publishLegacy()
	// A teammate's key lands in the document; the legacy copy follows the
	// document, not this machine's file, and a key it drops goes too.
	data, _ := r.object()
	r.put(strings.Replace(string(data), "max_parallel: 20", "max_parallel: 33", 1))
	r.edit("scheduler_region: us-east5", "scheduler_region: us-east5\nlog_view: "+testLogView)
	r.publishLegacy()
	if m := docKeys(t, r.legacy()); m["max_parallel"] != 33 || m["log_view"] != testLogView {
		t.Errorf("the legacy copy is not the document's projection: %v", m)
	}
	if _, err := ParseShared(r.legacy(), SharedAnchor{Name: "belong", GCPProject: "fugaro-belong", Bucket: projRunsBucket}); err != nil {
		t.Errorf("the legacy copy is refused: %v", err)
	}
}

func TestBootstrapReadsTheProjectDocument(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	r.publishLegacy()
	data, _ := r.object()
	r.put(strings.Replace(string(data), "max_parallel: 20", "max_parallel: 55", 1))
	c, err := r.fetch()
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxParallel != 55 {
		t.Errorf("max_parallel = %d, want the document's 55", c.MaxParallel)
	}
}

func TestBootstrapFallsBackToTheLegacyCopy(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	legacyShared(t, r, func(c *localcfg.Config) { c.MaxParallel = 44 })
	c, err := r.fetch()
	if err != nil {
		t.Fatal(err)
	}
	if c.MaxParallel != 44 {
		t.Errorf("max_parallel = %d, want the legacy copy's 44", c.MaxParallel)
	}
}

func TestBootstrapRefusesARefusedDocument(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projPersonalKeys)
	r.publishLegacy()
	r.put(strings.Replace(projProjectKeys, "gcp_project: fugaro-belong", "gcp_project: fugaro-other", 1))
	if _, err := r.fetch(); err == nil {
		t.Error("a refused project document fell back to the legacy copy")
	}
}

func TestOlderReaderAcceptsTheLegacyCopy(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projBatch+projPersonalKeys)
	r.publishLegacy()
	data := r.legacy()
	if _, err := ParseShared(data, SharedAnchor{Name: "belong", GCPProject: "fugaro-belong", Bucket: projRunsBucket}); err != nil {
		t.Fatal(err)
	}
	if m := docKeys(t, data); m["version"] != localcfg.SharedVersion {
		t.Errorf("version = %v, want %d, the one every release reads", m["version"], localcfg.SharedVersion)
	}
}

func TestLegacyWithdrawalSurvivesANewPublish(t *testing.T) {
	r := legacyRig(t, projProjectKeys+projBatch+projPersonalKeys)
	r.publishLegacy()
	// A teammate one release behind withdraws in the legacy copy only.
	legacyShared(t, r, func(c *localcfg.Config) { c.Batch.OptIn = localcfg.BatchOptInWithdrawn })
	r.edit("max_parallel: 20", "max_parallel: 21")
	r.publishLegacy()
	if got := docKeys(t, r.legacy())["batch"].(map[string]any)["opt_in"]; got != localcfg.BatchOptInWithdrawn {
		t.Errorf("batch.opt_in = %v, want the withdrawal kept", got)
	}
}
