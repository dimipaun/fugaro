package cli

//fugaro:labels sharedcfg

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
)

func newestMetadata(t *testing.T, b *blobx.Bucket, key string) map[string]string {
	t.Helper()
	vs, err := b.ListVersions(context.Background(), key)
	if err != nil || len(vs) == 0 {
		t.Fatalf("versions of %s: %v, %v", key, vs, err)
	}
	return vs[0].Metadata
}

func wantPublishMetadata(t *testing.T, md map[string]string, msg string) {
	t.Helper()
	for _, k := range []string{"fugaro-user", "fugaro-host", "fugaro-version"} {
		if md[k] == "" {
			t.Errorf("metadata %v has no %s", md, k)
		}
	}
	if md["fugaro-message"] != msg {
		t.Errorf("fugaro-message = %q, want %q", md["fugaro-message"], msg)
	}
}

func TestPublishWritesMetadata(t *testing.T) {
	t.Run("layer", func(t *testing.T) {
		r := newLayerMergeRig(t)
		r.lc.User = "alice"
		l, _ := config.ParseProjectLayer([]byte(layerWithRounds("4")), config.LayerAnchor{})
		if err := os.WriteFile(r.file, []byte(layerWithRounds("4")), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx := withPublishMessage(context.Background(), "raise rounds")
		if _, err := publishLayer(ctx, &strings.Builder{}, r.b, l, false, nil, layerRecord{lc: r.lc, file: r.file}, nil); err != nil {
			t.Fatal(err)
		}
		md := newestMetadata(t, r.b, config.LayerKey)
		wantPublishMetadata(t, md, "raise rounds")
		if md["fugaro-user"] != "alice" {
			t.Errorf("fugaro-user = %q, want alice", md["fugaro-user"])
		}
	})
	t.Run("project", func(t *testing.T) {
		r := newPubRig(t, projProjectKeys+projPersonalKeys)
		if _, err := publishProjectConfig(withPublishMessage(context.Background(), "first"), r.lc(), projectPublishOptions{}); err != nil {
			t.Fatal(err)
		}
		wantPublishMetadata(t, newestMetadata(t, r.bucket(), infra.ProjectConfigObject), "first")
		r.edit("max_parallel: 20", "max_parallel: 30")
		if _, err := publishProjectConfig(context.Background(), r.lc(), projectPublishOptions{}); err != nil {
			t.Fatal(err)
		}
		md := newestMetadata(t, r.bucket(), infra.ProjectConfigObject)
		if _, ok := md["fugaro-message"]; ok || md["fugaro-user"] == "" {
			t.Errorf("a publish with no message wrote %v, want user, host, version and no message", md)
		}
	})
}

func TestMessageFlagIsOneBoundedLine(t *testing.T) {
	for _, cmd := range []string{"apply", "config publish"} {
		c, _, err := NewRootCmd().Find(strings.Fields(cmd))
		if err != nil || c.Flags().Lookup("message") == nil || c.Flags().ShorthandLookup("m") == nil {
			t.Errorf("%s has no --message/-m (%v)", cmd, err)
		}
	}
	for _, bad := range []string{"two\nlines", strings.Repeat("x", 201), "bad\xffutf8", "esc\x1b[2J", "nul\x00", "sep\u2028x", "sep\u2029x"} {
		if _, err := cleanPublishMessage(bad); err == nil {
			t.Errorf("message %q accepted", bad)
		}
	}
	if got, err := cleanPublishMessage("  fine  "); err != nil || got != "fine" {
		t.Errorf("cleanPublishMessage = %q, %v", got, err)
	}
	if _, err := cleanPublishMessage(strings.Repeat("x", 200)); err != nil {
		t.Errorf("200 characters refused: %v", err)
	}
}

func TestOddUserOrHostNeverFailsAPublish(t *testing.T) {
	r := newLayerMergeRig(t)
	r.lc.User = "bad\xff\x1b"
	if _, err := r.b.Create(publishContext(context.Background(), r.lc), "odd", []byte("x"), "text/plain"); err != nil {
		t.Fatalf("a write with an odd user failed: %v", err)
	}
	got := newestMetadata(t, r.b, "odd")
	if _, ok := got["fugaro-user"]; ok {
		t.Errorf("an unprintable user was stored: %q", got["fugaro-user"])
	}
}

func TestMetadataReachesOnlyTheLayerAndProjectWrites(t *testing.T) {
	r := newPubRig(t, projProjectKeys+projPersonalKeys)
	ctx := withPublishMessage(context.Background(), "why")
	if _, _, err := publishSharedValue(ctx, r.lc(), "", func(string) {}); err != nil {
		t.Fatal(err)
	}
	vs, err := r.bucket().ListVersions(context.Background(), infra.SharedConfigObject)
	if err != nil || len(vs) == 0 {
		t.Fatalf("the legacy copy was not written: %v, %v", vs, err)
	}
	for k := range vs[0].Metadata {
		if strings.HasPrefix(k, "fugaro-") {
			t.Errorf("the legacy shared copy carries %s", k)
		}
	}
	if _, err := publishProjectConfig(ctx, r.lc(), projectPublishOptions{}); err != nil {
		t.Fatal(err)
	}
	if md := newestMetadata(t, r.bucket(), infra.ProjectConfigObject); md["fugaro-message"] != "why" {
		t.Errorf("the project document lost its metadata: %v", md)
	}
}
