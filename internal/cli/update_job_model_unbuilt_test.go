package cli

//fugaro:labels update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"cloud.google.com/go/storage"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"gocloud.dev/blob/gcsblob"
	"google.golang.org/api/option"
)

func unbuiltCat(entries ...config.Entry) *config.Catalog { return &config.Catalog{Entries: entries} }

func builtEntry(name string) config.Entry {
	return config.Entry{Name: name, Source: config.Source{Kind: config.SourceInline}}
}

func memRecords(t *testing.T) {
	t.Helper()
	prev := openRecordBucket
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "mem://") }
	t.Cleanup(func() { openRecordBucket = prev })
}

func TestUnbuiltEntriesPublishedPrebuiltIsNotRead(t *testing.T) {
	memRecords(t)
	lc := &localcfg.Config{Bucket: "mem://"}
	pub := unbuiltCat(
		config.Entry{Name: "pre", Source: config.Source{Kind: config.SourceImage}},
		builtEntry("mine"),
	)
	got, err := unbuiltCatalogEntries(t.Context(), lc, pub, []string{"pre", "mine"})
	if err != nil || !slices.Equal(got, []string{"mine"}) {
		t.Fatalf("got %v, %v; want only the built-from-source entry", got, err)
	}
}

func TestUnbuiltEntriesPublishedDefinesDefault(t *testing.T) {
	memRecords(t)
	lc := &localcfg.Config{Bucket: "mem://"}
	got, err := unbuiltCatalogEntries(t.Context(), lc, nil, []string{config.DefaultCatalogEntry})
	if err != nil || len(got) != 0 {
		t.Fatalf("undefined default: got %v, %v; want prebuilt", got, err)
	}
	pub := unbuiltCat(builtEntry(config.DefaultCatalogEntry))
	got, err = unbuiltCatalogEntries(t.Context(), lc, pub, []string{config.DefaultCatalogEntry})
	if err != nil || !slices.Equal(got, []string{config.DefaultCatalogEntry}) {
		t.Fatalf("published defines the default: got %v, %v; want it unbuilt", got, err)
	}
	local := &localcfg.Config{Bucket: "mem://", ImageCatalog: unbuiltCat(config.Entry{Name: "x", Source: config.Source{Kind: config.SourceImage}})}
	got, err = unbuiltCatalogEntries(t.Context(), local, pub, []string{config.DefaultCatalogEntry})
	if err != nil || len(got) != 0 {
		t.Fatalf("local catalog wins over published: got %v, %v", got, err)
	}
}

func TestUnbuiltEntriesNoRunsBucket(t *testing.T) {
	_, err := unbuiltCatalogEntries(t.Context(), &localcfg.Config{}, nil, []string{"a"})
	if !errors.Is(err, errNoRecords) {
		t.Fatalf("err = %v, want errNoRecords", err)
	}
}

func TestUnbuiltEntriesForbiddenIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"error":{"code":403,"message":"denied"}}`)
	}))
	t.Cleanup(srv.Close)
	client, err := storage.NewClient(t.Context(), option.WithEndpoint(srv.URL+"/storage/v1/"), option.WithoutAuthentication(), storage.WithJSONReads())
	if err != nil {
		t.Fatal(err)
	}
	client.SetRetry(storage.WithPolicy(storage.RetryNever))
	gb, err := gcsblob.OpenBucket(t.Context(), nil, "b", &gcsblob.Options{Client: client})
	if err != nil {
		t.Fatal(err)
	}
	prev := openRecordBucket
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) {
		return &blobx.Bucket{Bucket: gb, GCSName: "b"}, nil
	}
	t.Cleanup(func() { openRecordBucket = prev })
	lc := &localcfg.Config{Bucket: "mem://", ImageCatalog: unbuiltCat(builtEntry("mine"))}
	got, err := unbuiltCatalogEntries(t.Context(), lc, nil, []string{"mine"})
	if err == nil || errors.Is(err, errNoRecords) || len(got) != 0 {
		t.Fatalf("got %v, %v; want an error, not unbuilt", got, err)
	}
}
