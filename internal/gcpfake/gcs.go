package gcpfake

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/storage"
	"gocloud.dev/blob/gcsblob"
	"google.golang.org/api/option"

	"github.com/dimipaun/fugaro/internal/blobx"
)

// GCS is a stateful fake of the GCS JSON API subset that gcsblob and
// cloud.google.com/go/storage send for Fugaro's operations: multipart and
// resumable uploads (with ifGenerationMatch), metadata and media reads,
// conditional deletes, customTime patches and prefix listings.
//
// Only ifGenerationMatch is implemented as a precondition, and
// ifMetagenerationMatch on a multipart upload only. Any other if* parameter
// (ifGenerationNotMatch, ifMetagenerationNotMatch) is refused with a failed test, so a caller that
// starts sending one is noticed instead of passing unchecked.
//
// Buckets can also be created (insert, which gives the new bucket the
// project convenience bindings real GCS gives it), and a bucket's IAM
// policy replaced (setIamPolicy), matched on the etag its getIamPolicy
// served: a stale etag is refused with 412, as GCS does.
//
// Known differences from real GCS, none of which a current caller depends on:
//   - A resumable upload checks its precondition when it is finalized, not
//     when the session starts.
//   - Resumable chunks are appended without checking their Content-Range
//     offsets, so a retried chunk would be stored twice. A status query
//     ("bytes */N" with no body) is treated as the final chunk.
//   - Error bodies carry code, status and message, but no errors[].reason
//     (real GCS answers a failed precondition with reason "conditionNotMet").
//   - Listings honour prefix, delimiter, startOffset, endOffset, maxResults
//     and pageToken, but the page token is simply the next name to list
//     (real GCS's is opaque); matchGlob and every other filter is ignored.
//   - A bucket's get and getIamPolicy answer only for a bucket AddBucket
//     or an insert made; objects can be stored in any bucket without it.
//   - A bucket insert needs the project to have been added (AddProject),
//     and otherwise answers 403.
//   - DenyWrites answers 403 for a write under a prefix, as a conditional
//     grant would; reads and listings are never denied by it (FailListings
//     and FailObjectGetsAfter are what fail those).
//   - A noncurrent version is kept whatever the bucket's versioning reports,
//     and a delete leaves one too: the runs bucket is versioned, and a publish
//     reads the generation it recorded as its base (R1, R17).
type GCS struct {
	*Server
	mu      sync.Mutex
	gen     int64
	buckets map[string]map[string]*object
	meta    map[string]*bucketMeta
	uploads map[string]*upload
	nextID  int
	// projects are the project numbers bucket inserts may name, by ID.
	projects map[string]uint64
	// failDeletes makes the next object deletes answer 503.
	failDeletes int
	// failGets makes the next metadata-only object reads (Attributes, not
	// a content GET) answer 503, as a flaky network or an overloaded
	// backend would.
	failGets int
	// failStores makes the next object creates store the object and *then*
	// answer an error: the write landed but the caller was not told so
	// (FailObjectStoresAfterWrite), which is the one failure a caller that
	// removes what a failed create may have left cannot see any other way.
	failStores int
	// failWrites is how many more writes of an object ("<bucket>/<name>") are
	// refused without storing it (FailObjectWrites).
	failWrites map[string]int
	// writes counts the stores of each object (ObjectWrites).
	writes map[string]int
	// limitWrites is failWrites answering 429 (RateLimitObjectWrites).
	limitWrites map[string]int
	// failObject maps an object ("<bucket>/<name>") to the first read of it
	// that answers 403 (FailObjectGetsAfter); reads is how many reads of
	// each object the fake has served, successful or failed.
	failObject map[string]int
	reads      map[string]int
	// listCalls counts object listing requests (one per page).
	listCalls int
	// failList makes every object listing of a bucket answer 403
	// (FailListings), as GCS does for a principal without
	// storage.objects.list or for a bucket that is not there.
	failList map[string]bool
	// noList maps a bucket to the prefixes under which a read of a missing
	// object answers 403, not 404 (AnswerMissingAs403).
	noList map[string][]string
	// denied maps a bucket to the prefixes DenyWrites has closed.
	denied map[string][]string
	// refusedPolicy makes a bucket's getIamPolicy answer 403.
	refusedPolicy map[string]bool
	// failedPolicy makes a bucket's getIamPolicy answer 500, as a transient
	// backend failure would (distinct from a 403 refusal: a caller cannot
	// tell this apart from any other outage).
	failedPolicy map[string]bool
	// held is what testIamPermissions reports the caller holds, by bucket.
	held map[string][]string
	// refusedTest makes a bucket's testIamPermissions answer 403.
	refusedTest map[string]bool
	// versions holds an object's noncurrent versions, oldest first, keyed
	// "<bucket>/<name>": the runs bucket is versioned, so a publish reads the
	// generation it recorded as its base even after the object moved on.
	versions map[string][]*object
	// clock is the time every answer's Date header and every written object's
	// updated are stamped with (SetClock).
	clock func() time.Time
}

// bucketMeta is what a bucket's get and getIamPolicy report.
type bucketMeta struct {
	projectNumber uint64
	labels        map[string]string
	policy        []Binding
	// policyGen counts the policy's changes; the etag derives from it.
	policyGen int
	// inserted is the body of the insert that made the bucket, nil for
	// one AddBucket made.
	inserted map[string]any
	// versioning is whether the bucket keeps noncurrent versions.
	versioning bool
	// location is the bucket's own location, as its get reports it: the
	// one it was made with, empty for a bucket made without one (a real
	// bucket always has one; SetBucketLocation gives it).
	location string
}

func (m *bucketMeta) etag() string { return "etag-" + strconv.Itoa(m.policyGen) }

type object struct {
	data       []byte
	gen        int64
	metagen    int64
	ct         string
	customTime time.Time
	updated    time.Time
	metadata   map[string]string
}

// upload is a resumable upload in progress.
type upload struct {
	bucket, name, ct string
	cond             *int64
	data             []byte
	metadata         map[string]string
}

// NewGCS starts a GCS fake that lives until the test ends.
func NewGCS(t *testing.T) *GCS {
	t.Helper()
	g := &GCS{gen: 1_700_000_000_000_000, buckets: map[string]map[string]*object{}, meta: map[string]*bucketMeta{},
		uploads: map[string]*upload{}, projects: map[string]uint64{}, denied: map[string][]string{},
		refusedPolicy: map[string]bool{}, failedPolicy: map[string]bool{}, held: map[string][]string{}, refusedTest: map[string]bool{},
		failWrites: map[string]int{}, writes: map[string]int{}, limitWrites: map[string]int{}, failObject: map[string]int{}, reads: map[string]int{}, failList: map[string]bool{}, noList: map[string][]string{},
		versions: map[string][]*object{}, clock: time.Now}
	g.Server = newServer(t, g.handle)
	return g
}

// SetClock sets the time the fake answers in its Date header and stamps on the
// objects it writes, so a test can put the storage server's clock where it
// wants it: a lease's age is judged against it (R4).
func (g *GCS) SetClock(now func() time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.clock = now
}

// now is the fake's clock. Callers hold g.mu.
func (g *GCS) now() time.Time { return g.clock().UTC() }

// AddBucket makes bucket name exist, in the project numbered
// projectNumber, carrying labels. Its get reports no location until
// SetBucketLocation gives it one, as it always has.
func (g *GCS) AddBucket(name string, projectNumber uint64, labels map[string]string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.meta[name] = &bucketMeta{projectNumber: projectNumber, labels: maps.Clone(labels), policyGen: 1}
}

// RemoveBucket takes bucket name out of the world: its get answers the 404 a
// bucket that was never made does, and its objects go with it. What a world
// whose installation carries no runs bucket is built with — the bucket's
// absence is what a test about it asserts on, and AddBucket alone can only
// ever add one.
func (g *GCS) RemoveBucket(name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.meta, name)
	delete(g.buckets, name)
}

// SetBucketLocation makes bucket name's get report location, the one the
// bucket was made with. A bucket a test adds without one reports none, and
// the field is then absent from the get: that is how a caller with no
// location to compare a region against sees it.
func (g *GCS) SetBucketLocation(name, location string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.meta[name]
	if m == nil {
		g.t.Fatalf("gcpfake: SetBucketLocation(%q): no such bucket", name)
	}
	m.location = location
}

// SetVersioning turns bucket name's object versioning on or off, as its
// get reports it.
func (g *GCS) SetVersioning(name string, on bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if m := g.meta[name]; m != nil {
		m.versioning = on
	}
}

// FailObjectDeletes makes the next n object deletes answer 503, deleting
// nothing.
func (g *GCS) FailObjectDeletes(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failDeletes = n
}

// FailObjectGets makes the next n metadata-only object reads (gocloud's
// Attributes, a GET without alt=media) answer 404 even though the object
// exists, modeling a failure to read it that is not "the object does not
// exist" and not "this driver has no generation concept" (file://,
// mem://): a real GCS failure a caller must not paper over with an
// unconditional delete. A content read (alt=media) is unaffected.
func (g *GCS) FailObjectGets(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failGets = n
}

// FailObjectStoresAfterWrite makes the next n object creates store the object
// and then answer 403, storing it: a create whose write landed but whose
// response the caller never got as a success (a gateway error, a connection
// dropped on the response), so the object is there and the caller must treat
// the create as failed. 403 and not a 5xx: the storage client retries a 5xx on
// its own — and a conditional insert (ifGenerationMatch=0) is idempotent, so
// the retry would meet the object this only-just wrote and answer
// FAILED_PRECONDITION, hiding the state this knob exists to model. Unlike
// DenyWrites, deletes are unaffected, which is what lets a test observe a
// caller that removes what such a create left behind.
func (g *GCS) FailObjectStoresAfterWrite(n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failStores = n
}

// FailObjectWrites makes the next n writes of the object named name in bucket
// answer 403 without storing it: a write that landed nowhere, which a caller
// that removes what a failed write may have left behind must not read as "the
// object is as it was". 403 and not a 5xx, because the storage client retries
// a 5xx on its own; no store, unlike FailObjectStoresAfterWrite; and one object
// rather than a prefix and only n times, unlike DenyWrites, so a test can fail
// the second write of an object and let the third through.
func (g *GCS) FailObjectWrites(bucket, name string, n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failWrites[bucket+"/"+name] = n
}

// RateLimitObjectWrites makes the next n writes of the object answer 429 without
// storing it, GCS's per-object mutation limit.
func (g *GCS) RateLimitObjectWrites(bucket, name string, n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.limitWrites[bucket+"/"+name] = n
}

// ObjectWrites is how many times the object has been stored.
func (g *GCS) ObjectWrites(bucket, name string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.writes[bucket+"/"+name]
}

// FailListings makes every object listing of bucket answer 403
// PERMISSION_DENIED, so a test can fail a listing a caller must not read as
// an empty bucket.
func (g *GCS) FailListings(bucket string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failList[bucket] = true
}

// FailObjectGetsAfter makes reads of one object answer 403 PERMISSION_DENIED
// from the (skip+1)th on, so a test can fail the read a late step makes while
// the earlier steps that read the same object (a record read during the plan,
// say) answer normally. 403 and not 5xx: the storage client retries a 5xx on
// its own (idempotent GETs), so the caller would never see it. The object
// must exist for this to fire: an absent object still answers 404.
func (g *GCS) FailObjectGetsAfter(bucket, name string, skip int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failObject[bucket+"/"+name] = skip + 1
}

// AnswerMissingAs403 makes a read (content or metadata) of a missing object
// under prefix in bucket answer 403 PERMISSION_DENIED instead of 404, as GCS
// answers a caller that holds storage.objects.get on the name but not
// storage.objects.list — every job and build account, whose grants are
// conditioned on a prefix (docs/bucket-iam/spec.md §2.3, live check 7). A
// present object still answers as it would; FailObjectGetsAfter is what
// refuses a present one.
func (g *GCS) AnswerMissingAs403(bucket, prefix string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.noList[bucket] = append(g.noList[bucket], prefix)
}

// AddProject lets bucket inserts name project id, whose number new buckets
// then carry.
func (g *GCS) AddProject(id string, number uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.projects[id] = number
}

// ConvenienceBindings are the project convenience bindings GCS gives a new
// bucket of project: owners and editors own it, viewers read it.
func ConvenienceBindings(project string) []Binding {
	return []Binding{
		{Role: "roles/storage.legacyBucketOwner", Members: []string{"projectEditor:" + project, "projectOwner:" + project}},
		{Role: "roles/storage.legacyBucketReader", Members: []string{"projectViewer:" + project}},
		{Role: "roles/storage.legacyObjectOwner", Members: []string{"projectEditor:" + project, "projectOwner:" + project}},
		{Role: "roles/storage.legacyObjectReader", Members: []string{"projectViewer:" + project}},
	}
}

// BucketPolicy is the current IAM policy of bucket name.
func (g *GCS) BucketPolicy(name string) []Binding {
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.meta[name]
	if m == nil {
		g.t.Fatalf("gcpfake: BucketPolicy(%q): no such bucket", name)
	}
	return cloneBindings(m.policy)
}

// BucketPolicyEtag is the etag getIamPolicy serves for bucket name now.
func (g *GCS) BucketPolicyEtag(name string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.meta[name]
	if m == nil {
		g.t.Fatalf("gcpfake: BucketPolicyEtag(%q): no such bucket", name)
	}
	return m.etag()
}

// Inserted is the request body of the insert that created bucket name, or
// nil when no insert did.
func (g *GCS) Inserted(name string) map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	if m := g.meta[name]; m != nil {
		return maps.Clone(m.inserted)
	}
	return nil
}

// SetBucketPolicy replaces the IAM policy of a bucket AddBucket made.
func (g *GCS) SetBucketPolicy(name string, bindings []Binding) {
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.meta[name]
	if m == nil {
		g.t.Fatalf("gcpfake: SetBucketPolicy(%q): no such bucket", name)
	}
	m.policy = cloneBindings(bindings)
	m.policyGen++
}

// RefuseBucketPolicy makes bucket's getIamPolicy answer 403, as it does for
// a caller without storage.buckets.getIamPolicy (a launcher, or an operator).
func (g *GCS) RefuseBucketPolicy(bucket string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refusedPolicy[bucket] = true
}

// FailBucketPolicy makes bucket's getIamPolicy answer 500, as a transient
// backend error would (not a permission refusal: a caller must not treat
// the two the same way, and must still surface something rather than
// nothing).
func (g *GCS) FailBucketPolicy(bucket string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.failedPolicy[bucket] = true
}

// SetHeldPermissions sets what testIamPermissions on bucket reports the
// caller holds (by default nothing).
func (g *GCS) SetHeldPermissions(bucket string, perms ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.held[bucket] = perms
}

// RefuseTestPermissions makes bucket's testIamPermissions answer 403.
func (g *GCS) RefuseTestPermissions(bucket string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refusedTest[bucket] = true
}

func (g *GCS) testPermissions(w http.ResponseWriter, bucket string, asked []string) {
	if g.refusedTest[bucket] {
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "The caller does not have permission")
		return
	}
	var got []string
	for _, p := range asked {
		if slices.Contains(g.held[bucket], p) {
			got = append(got, p)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": "storage#testIamPermissionsResponse", "permissions": got})
}

// Client returns a storage client pointed at the fake. It reads through the
// JSON API, so every call the client makes reaches the handler below.
func (g *GCS) Client(t *testing.T) *storage.Client {
	t.Helper()
	client, err := storage.NewClient(context.Background(), option.WithEndpoint(g.URL+"/storage/v1/"),
		option.WithoutAuthentication(), option.WithHTTPClient(g.Server.Server.Client()), storage.WithJSONReads())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// Bucket returns a gcsblob bucket named name on this fake.
func (g *GCS) Bucket(t *testing.T, name string) *blobx.Bucket {
	t.Helper()
	b, err := gcsblob.OpenBucket(context.Background(), nil, name, &gcsblob.Options{Client: g.Client(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return &blobx.Bucket{Bucket: b, GCSName: name}
}

// Put stores data as bucket/name directly, without a request: for tests
// that seed many objects at once.
func (g *GCS) Put(bucket, name string, data []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	objs := g.buckets[bucket]
	if objs == nil {
		objs = map[string]*object{}
		g.buckets[bucket] = objs
	}
	g.gen++
	g.archive(bucket, name, objs[name])
	objs[name] = &object{data: append([]byte(nil), data...), gen: g.gen, metagen: 1, updated: g.now()}
}

// Remove deletes bucket/name directly, without a request: the pair of Put,
// for a test that takes a seeded object back out of the world rather than
// making the call a run would.
func (g *GCS) Remove(bucket, name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.buckets[bucket], name)
	delete(g.versions, bucket+"/"+name)
}

// DenyWrites makes every create, overwrite, delete and metadata patch of an
// object under prefix in bucket answer 403, as GCS does for a principal
// whose write grant is conditioned elsewhere (bucket-iam.md). Reads and
// listings are not affected.
func (g *GCS) DenyWrites(bucket, prefix string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.denied[bucket] = append(g.denied[bucket], prefix)
}

// deniedWrite answers 403 and reports true when name is under a denied prefix.
func (g *GCS) deniedWrite(w http.ResponseWriter, bucket, name string) bool {
	for _, p := range g.denied[bucket] {
		if strings.HasPrefix(name, p) {
			writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "caller does not have storage.objects.create access to the Google Cloud Storage object.")
			return true
		}
	}
	return false
}

// ListCalls is how many object listing requests (pages) the fake has
// answered.
func (g *GCS) ListCalls() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.listCalls
}

// HasCustomTime reports whether the object bucket/key has its customTime set.
func (g *GCS) HasCustomTime(bucket, key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	o := g.buckets[bucket][key]
	return o != nil && !o.customTime.IsZero()
}

const (
	objPrefix    = "/storage/v1/b/"
	uploadPrefix = "/upload/storage/v1/b/"
)

// multipartInsert is the one route that checks ifMetagenerationMatch.
func multipartInsert(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, uploadPrefix) && r.URL.Query().Get("uploadType") == "multipart"
}

func (g *GCS) handle(w http.ResponseWriter, r *http.Request, body []byte) {
	g.mu.Lock()
	defer g.mu.Unlock()
	// Every answer carries the fake's clock: a caller reads the server's time
	// from the Date header (R4), and an answer left to net/http would stamp it
	// with the machine's real clock where SetClock set the server's.
	w.Header().Set("Date", g.now().Format(http.TimeFormat))
	q := r.URL.Query()
	for k := range q {
		if strings.HasPrefix(k, "if") && k != "ifGenerationMatch" && !(k == "ifMetagenerationMatch" && multipartInsert(r)) {
			g.unhandled(w, r) // a precondition the fake would silently ignore
			return
		}
	}
	switch {
	case strings.HasPrefix(r.URL.Path, uploadPrefix):
		bucket, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, uploadPrefix), "/")
		if rest != "o" {
			break
		}
		// Chunks go to the session URL; the client sends them as POST, and
		// the API also accepts PUT.
		switch {
		case q.Get("upload_id") != "" && (r.Method == http.MethodPost || r.Method == http.MethodPut):
			g.putResumable(w, r, body)
			return
		case r.Method == http.MethodPost && q.Get("uploadType") == "multipart":
			g.multipart(w, r, bucket, body)
			return
		case r.Method == http.MethodPost && q.Get("uploadType") == "resumable":
			g.startResumable(w, r, bucket, body)
			return
		}
	case r.URL.Path == "/storage/v1/b" && r.Method == http.MethodPost:
		g.insertBucket(w, q.Get("project"), body)
		return
	case strings.HasPrefix(r.URL.Path, objPrefix):
		bucket, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, objPrefix), "/")
		if rest == "iam/testPermissions" && r.Method == http.MethodGet {
			g.testPermissions(w, bucket, q["permissions"])
			return
		}
		if rest == "" && r.Method == http.MethodDelete {
			g.bucketDelete(w, bucket)
			return
		}
		if (rest == "" || rest == "iam") && r.Method == http.MethodGet {
			g.bucketGet(w, r, bucket, rest == "iam")
			return
		}
		if rest == "iam" && r.Method == http.MethodPut {
			g.setBucketPolicy(w, bucket, body)
			return
		}
		if rest == "o" && r.Method == http.MethodGet {
			g.list(w, bucket, q)
			return
		}
		name, ok := strings.CutPrefix(rest, "o/")
		if !ok || name == "" {
			break
		}
		switch r.Method {
		case http.MethodGet:
			g.get(w, bucket, name, q.Get("alt") == "media", q.Get("generation"))
			return
		case http.MethodDelete:
			g.delete(w, r, bucket, name)
			return
		case http.MethodPatch:
			g.patch(w, r, bucket, name, body)
			return
		}
	}
	g.unhandled(w, r)
}

// bucketGet answers a bucket's get, or with iam its getIamPolicy.
func (g *GCS) bucketGet(w http.ResponseWriter, r *http.Request, bucket string, iam bool) {
	m := g.meta[bucket]
	if m == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "The specified bucket does not exist.")
		return
	}
	if iam {
		if g.refusedPolicy[bucket] {
			writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "The caller does not have permission")
			return
		}
		if g.failedPolicy[bucket] {
			writeError(w, http.StatusInternalServerError, "INTERNAL", "backend error")
			return
		}
		serveBucketPolicy(w, r.URL.Query(), m)
		return
	}
	out := map[string]any{
		"kind": "storage#bucket", "name": bucket, "id": bucket,
		"projectNumber": strconv.FormatUint(m.projectNumber, 10),
	}
	if len(m.labels) > 0 {
		out["labels"] = maps.Clone(m.labels)
	}
	if m.versioning {
		out["versioning"] = map[string]any{"enabled": true}
	}
	if m.location != "" {
		out["location"] = m.location
	}
	writeJSON(w, http.StatusOK, out)
}

// serveBucketPolicy is servePolicy with the bucket's own etag: it refuses
// a policy holding a condition unless version 3 was asked for.
func serveBucketPolicy(w http.ResponseWriter, q url.Values, m *bucketMeta) {
	version := 1
	for _, b := range m.policy {
		if b.Condition != nil {
			version = 3
		}
	}
	requested, _ := strconv.Atoi(q.Get("optionsRequestedPolicyVersion"))
	if version == 3 && requested < 3 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "the policy has conditions; request policy version 3")
		return
	}
	bindings := cloneBindings(m.policy)
	writeJSON(w, http.StatusOK, map[string]any{"kind": "storage#policy", "version": version, "etag": m.etag(), "bindings": bindings})
}

// insertBucket creates a bucket in project, with the convenience bindings
// GCS gives every new bucket.
func (g *GCS) insertBucket(w http.ResponseWriter, project string, body []byte) {
	num, ok := g.projects[project]
	if !ok {
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "The caller does not have permission")
		return
	}
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	name, _ := req["name"].(string)
	if name == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "a bucket needs a name")
		return
	}
	if g.meta[name] != nil {
		writeError(w, http.StatusConflict, "ALREADY_EXISTS", "Your previous request to create the named bucket succeeded and you already own it.")
		return
	}
	labels := map[string]string{}
	if l, ok := req["labels"].(map[string]any); ok {
		for k, v := range l {
			s, _ := v.(string)
			labels[k] = s
		}
	}
	versioning := false
	if v, ok := req["versioning"].(map[string]any); ok {
		versioning, _ = v["enabled"].(bool)
	}
	location, _ := req["location"].(string)
	g.meta[name] = &bucketMeta{projectNumber: num, labels: labels, policy: ConvenienceBindings(project), policyGen: 1, inserted: req, versioning: versioning, location: location}
	out := maps.Clone(req)
	out["kind"], out["id"], out["projectNumber"] = "storage#bucket", name, strconv.FormatUint(num, 10)
	writeJSON(w, http.StatusOK, out)
}

// setBucketPolicy replaces a bucket's policy when the request carries the
// etag of the current one, else answers 412 as GCS does.
func (g *GCS) setBucketPolicy(w http.ResponseWriter, bucket string, body []byte) {
	m := g.meta[bucket]
	if m == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "The specified bucket does not exist.")
		return
	}
	var req struct {
		Bindings []Binding `json:"bindings"`
		Etag     string    `json:"etag"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	if req.Etag != m.etag() {
		writeError(w, http.StatusPreconditionFailed, "FAILED_PRECONDITION", "At least one of the pre-conditions you specified did not hold.")
		return
	}
	m.policy = cloneBindings(req.Bindings)
	m.policyGen++
	serveBucketPolicy(w, url.Values{"optionsRequestedPolicyVersion": {"3"}}, m)
}

// ifGenerationMatch parses the precondition, nil when absent.
func ifGenerationMatch(r *http.Request) (*int64, error) {
	s := r.URL.Query().Get("ifGenerationMatch")
	if s == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// precondition reports whether cond holds for the current object o (nil if
// missing). A zero generation means "must not exist".
func precondition(cond *int64, o *object) bool {
	switch {
	case cond == nil:
		return true
	case *cond == 0:
		return o == nil
	default:
		return o != nil && o.gen == *cond
	}
}

func (g *GCS) multipart(w http.ResponseWriter, r *http.Request, bucket string, body []byte) {
	cond, err := ifGenerationMatch(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || params["boundary"] == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "multipart upload without a boundary")
		return
	}
	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var meta struct {
		Name        string            `json:"name"`
		ContentType string            `json:"contentType"`
		Metadata    map[string]string `json:"metadata"`
	}
	var media []byte
	for i := 0; ; i++ {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
			return
		}
		data, _ := io.ReadAll(p)
		switch i {
		case 0:
			if err := json.Unmarshal(data, &meta); err != nil {
				writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
				return
			}
		case 1:
			media = data
		}
	}
	if meta.Name == "" {
		meta.Name = r.URL.Query().Get("name")
	}
	if mg := r.URL.Query().Get("ifMetagenerationMatch"); mg != "" {
		n, err := strconv.ParseInt(mg, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
			return
		}
		if o := g.buckets[bucket][meta.Name]; o == nil || o.metagen != n {
			writeError(w, http.StatusPreconditionFailed, "FAILED_PRECONDITION", "At least one of the pre-conditions you specified did not hold.")
			return
		}
	}
	g.store(w, bucket, meta.Name, meta.ContentType, cond, media, meta.Metadata)
}

func (g *GCS) startResumable(w http.ResponseWriter, r *http.Request, bucket string, body []byte) {
	cond, err := ifGenerationMatch(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	var meta struct {
		Name        string            `json:"name"`
		ContentType string            `json:"contentType"`
		Metadata    map[string]string `json:"metadata"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &meta); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
			return
		}
	}
	if meta.Name == "" {
		meta.Name = r.URL.Query().Get("name")
	}
	g.nextID++
	id := strconv.Itoa(g.nextID)
	g.uploads[id] = &upload{bucket: bucket, name: meta.Name, ct: meta.ContentType, cond: cond, metadata: meta.Metadata}
	w.Header().Set("Location", fmt.Sprintf("%s%s%s/o?uploadType=resumable&upload_id=%s", g.URL, uploadPrefix, bucket, id))
	w.WriteHeader(http.StatusOK)
}

// putResumable takes one chunk (POST or PUT to the session URL). "Content-Range: bytes a-b/*" is an
// intermediate chunk; a known total ends the upload.
func (g *GCS) putResumable(w http.ResponseWriter, r *http.Request, body []byte) {
	id := r.URL.Query().Get("upload_id")
	u := g.uploads[id]
	if u == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "no such upload")
		return
	}
	u.data = append(u.data, body...)
	cr := r.Header.Get("Content-Range")
	if strings.HasSuffix(cr, "/*") {
		if len(u.data) > 0 {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(u.data)-1))
		}
		// "Resume incomplete" is a 308, which the client asks to receive
		// as a 200 with an override header instead (X-GUploader-No-308).
		if r.Header.Get("X-GUploader-No-308") == "yes" {
			w.Header().Set("X-Http-Status-Code-Override", "308")
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusPermanentRedirect)
		return
	}
	delete(g.uploads, id)
	g.store(w, u.bucket, u.name, u.ct, u.cond, u.data, u.metadata)
}

func (g *GCS) store(w http.ResponseWriter, bucket, name, ct string, cond *int64, data []byte, metadata map[string]string) {
	if name == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "upload without an object name")
		return
	}
	if g.deniedWrite(w, bucket, name) {
		return
	}
	if key := bucket + "/" + name; g.failWrites[key] > 0 {
		g.failWrites[key]--
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "the write of this object was refused and stored nothing")
		return
	}
	if key := bucket + "/" + name; g.limitWrites[key] > 0 {
		g.limitWrites[key]--
		writeError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "rateLimitExceeded")
		return
	}
	objs := g.buckets[bucket]
	if objs == nil {
		objs = map[string]*object{}
		g.buckets[bucket] = objs
	}
	if !precondition(cond, objs[name]) {
		writeError(w, http.StatusPreconditionFailed, "FAILED_PRECONDITION", "At least one of the pre-conditions you specified did not hold.")
		return
	}
	if g.writes == nil {
		g.writes = map[string]int{}
	}
	g.writes[bucket+"/"+name]++
	g.gen++
	o := &object{data: append([]byte(nil), data...), gen: g.gen, metagen: 1, ct: ct, updated: g.now(), metadata: metadata}
	g.archive(bucket, name, objs[name])
	objs[name] = o
	if g.failStores > 0 {
		g.failStores--
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "the object was stored but this response was not a success")
		return
	}
	writeJSON(w, http.StatusOK, meta(bucket, name, o))
}

func meta(bucket, name string, o *object) map[string]any {
	m := map[string]any{
		"kind":           "storage#object",
		"bucket":         bucket,
		"name":           name,
		"generation":     strconv.FormatInt(o.gen, 10),
		"metageneration": strconv.FormatInt(o.metagen, 10),
		"size":           strconv.Itoa(len(o.data)),
		"contentType":    o.ct,
		"updated":        o.updated.Format(time.RFC3339Nano),
		"timeCreated":    o.updated.Format(time.RFC3339Nano),
	}
	if !o.customTime.IsZero() {
		m["customTime"] = o.customTime.Format(time.RFC3339Nano)
	}
	if len(o.metadata) > 0 {
		m["metadata"] = maps.Clone(o.metadata)
	}
	return m
}

// archive keeps an object's current version as a noncurrent one, so a read by
// its generation still finds it after the object moves on.
func (g *GCS) archive(bucket, name string, o *object) {
	if o == nil {
		return
	}
	k := bucket + "/" + name
	g.versions[k] = append(g.versions[k], o)
}

// objectAt returns the object at name: the current one when gen is negative,
// else the version whose generation is gen, current or noncurrent.
func (g *GCS) objectAt(bucket, name string, gen int64) *object {
	if gen < 0 {
		return g.buckets[bucket][name]
	}
	if o := g.buckets[bucket][name]; o != nil && o.gen == gen {
		return o
	}
	for _, o := range g.versions[bucket+"/"+name] {
		if o.gen == gen {
			return o
		}
	}
	return nil
}

// allVersions returns every version of name in bucket, newest first: the
// current object and then the noncurrent ones the bucket keeps.
func (g *GCS) allVersions(bucket, name string) []*object {
	k := bucket + "/" + name
	out := make([]*object, 0, len(g.versions[k])+1)
	if cur := g.buckets[bucket][name]; cur != nil {
		out = append(out, cur)
	}
	for i := len(g.versions[k]) - 1; i >= 0; i-- {
		out = append(out, g.versions[k][i])
	}
	return out
}

func (g *GCS) notFound(w http.ResponseWriter, bucket, name string) {
	writeError(w, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("No such object: %s/%s", bucket, name))
}

func (g *GCS) get(w http.ResponseWriter, bucket, name string, media bool, genStr string) {
	gen := int64(-1)
	if genStr != "" {
		n, err := strconv.ParseInt(genStr, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
			return
		}
		gen = n
	}
	o := g.objectAt(bucket, name, gen)
	if o == nil {
		for _, p := range g.noList[bucket] {
			if strings.HasPrefix(name, p) {
				writeError(w, http.StatusForbidden, "PERMISSION_DENIED", fmt.Sprintf("caller does not have storage.objects.get access to the Google Cloud Storage object. Permission 'storage.objects.get' denied on resource (or it may not exist): %s/%s", bucket, name))
				return
			}
		}
		g.notFound(w, bucket, name)
		return
	}
	key := bucket + "/" + name
	g.reads[key]++
	if from := g.failObject[key]; from != 0 && g.reads[key] >= from {
		// Not 404: the caller must see a failure, not an absent object,
		// since this is the read no other knob can name.
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "injected failure")
		return
	}
	if !media {
		if g.failGets > 0 {
			g.failGets--
			// NOT_FOUND, not a 5xx: the storage client retries a 5xx on
			// its own (idempotent GETs), which would make this answer
			// transparently instead of ever reaching the caller; a 404
			// here is deterministic and fast, and models the same "the
			// object just is not readable as expected" failure (e.g. a
			// concurrent delete that already removed it).
			g.notFound(w, bucket, name)
			return
		}
		writeJSON(w, http.StatusOK, meta(bucket, name, o))
		return
	}
	h := w.Header()
	if o.ct != "" {
		h.Set("Content-Type", o.ct)
	}
	h.Set("Content-Length", strconv.Itoa(len(o.data)))
	h.Set("X-Goog-Generation", strconv.FormatInt(o.gen, 10))
	h.Set("X-Goog-Metageneration", strconv.FormatInt(o.metagen, 10))
	h.Set("X-Goog-Stored-Content-Length", strconv.Itoa(len(o.data)))
	h.Set("Last-Modified", o.updated.Format(http.TimeFormat))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(o.data)
}

func (g *GCS) delete(w http.ResponseWriter, r *http.Request, bucket, name string) {
	if g.failDeletes > 0 {
		g.failDeletes--
		writeError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "try again")
		return
	}
	if g.deniedWrite(w, bucket, name) {
		return
	}
	cond, err := ifGenerationMatch(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	// A delete that names a generation removes that version for good.
	if s := r.URL.Query().Get("generation"); s != "" {
		gen, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
			return
		}
		if g.objectAt(bucket, name, gen) == nil {
			g.notFound(w, bucket, name)
			return
		}
		if cur := g.buckets[bucket][name]; cur != nil && cur.gen == gen {
			delete(g.buckets[bucket], name)
		}
		k := bucket + "/" + name
		g.versions[k] = slices.DeleteFunc(g.versions[k], func(o *object) bool { return o.gen == gen })
		if len(g.versions[k]) == 0 {
			delete(g.versions, k)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	o := g.buckets[bucket][name]
	if o == nil {
		g.notFound(w, bucket, name)
		return
	}
	if !precondition(cond, o) {
		writeError(w, http.StatusPreconditionFailed, "FAILED_PRECONDITION", "At least one of the pre-conditions you specified did not hold.")
		return
	}
	g.archive(bucket, name, o)
	delete(g.buckets[bucket], name)
	w.WriteHeader(http.StatusNoContent)
}

// bucketDelete deletes an empty bucket; one holding any version is refused, as
// GCS refuses it.
func (g *GCS) bucketDelete(w http.ResponseWriter, bucket string) {
	if g.meta[bucket] == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "The specified bucket does not exist.")
		return
	}
	full := len(g.buckets[bucket]) > 0
	for k := range g.versions {
		full = full || strings.HasPrefix(k, bucket+"/")
	}
	if full {
		writeError(w, http.StatusConflict, "CONFLICT", "The bucket you tried to delete is not empty.")
		return
	}
	delete(g.meta, bucket)
	delete(g.buckets, bucket)
	w.WriteHeader(http.StatusNoContent)
}

func (g *GCS) patch(w http.ResponseWriter, r *http.Request, bucket, name string, body []byte) {
	if g.deniedWrite(w, bucket, name) {
		return
	}
	cond, err := ifGenerationMatch(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	o := g.buckets[bucket][name]
	if o == nil {
		g.notFound(w, bucket, name)
		return
	}
	if !precondition(cond, o) {
		writeError(w, http.StatusPreconditionFailed, "FAILED_PRECONDITION", "At least one of the pre-conditions you specified did not hold.")
		return
	}
	var req struct {
		CustomTime *time.Time        `json:"customTime"`
		Metadata   map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
		return
	}
	if req.CustomTime != nil {
		o.customTime = req.CustomTime.UTC()
	}
	// A patch's metadata replaces the object's own map, as GCS's does.
	if req.Metadata != nil {
		o.metadata = maps.Clone(req.Metadata)
	}
	// A metadata patch leaves the object's generation alone and moves its
	// metageneration, which is what GCS does: the generation is the content's
	// version and changes only when the object is written again. A reader
	// that watches a lease for life watches both — the generation for "another
	// run owns this now", the metageneration for "the holder is renewing"
	// (internal/infra/updatelease.go).
	o.metagen++
	o.updated = g.now()
	writeJSON(w, http.StatusOK, meta(bucket, name, o))
}

// list answers one page of a listing: items directly under prefix, and
// the delimiter-collapsed prefixes below it, from startOffset (inclusive)
// to endOffset (exclusive), at most maxResults entries (items and
// prefixes together, as GCS counts them) after pageToken.
func (g *GCS) list(w http.ResponseWriter, bucket string, q url.Values) {
	g.listCalls++
	if g.failList[bucket] {
		writeError(w, http.StatusForbidden, "PERMISSION_DENIED", "the caller does not have storage.objects.list access to the bucket")
		return
	}
	prefix, delim := q.Get("prefix"), q.Get("delimiter")
	from, end := q.Get("startOffset"), q.Get("endOffset")
	if t := q.Get("pageToken"); t > from {
		from = t
	}
	limit := 1000
	if m, err := strconv.Atoi(q.Get("maxResults")); err == nil && m > 0 && m < limit {
		limit = m
	}
	objs := g.buckets[bucket]
	versions := q.Get("versions") == "true"
	names := make([]string, 0, len(objs))
	seen := make(map[string]bool, len(objs))
	add := func(n string) {
		if seen[n] || !strings.HasPrefix(n, prefix) || n < from || (end != "" && n >= end) {
			return
		}
		seen[n] = true
		names = append(names, n)
	}
	for n := range objs {
		add(n)
	}
	if versions {
		// A key whose current version is gone still has noncurrent ones.
		for k := range g.versions {
			if b, n, ok := strings.Cut(k, "/"); ok && b == bucket {
				add(n)
			}
		}
	}
	sort.Strings(names)
	items := []map[string]any{}
	prefixes := []string{}
	next := ""
	for i := 0; i < len(names); i++ {
		if len(items)+len(prefixes) == limit {
			next = names[i]
			break
		}
		n := names[i]
		if delim != "" {
			if j := strings.Index(n[len(prefix):], delim); j >= 0 {
				p := n[:len(prefix)+j+len(delim)]
				prefixes = append(prefixes, p)
				for i+1 < len(names) && strings.HasPrefix(names[i+1], p) {
					i++
				}
				continue
			}
		}
		if !versions {
			items = append(items, meta(bucket, n, objs[n]))
			continue
		}
		// A key's versions are emitted together: the page token is a key
		// (startOffset), so a page cannot resume in the middle of one.
		for _, o := range g.allVersions(bucket, n) {
			items = append(items, meta(bucket, n, o))
		}
	}
	resp := map[string]any{"kind": "storage#objects", "items": items, "prefixes": prefixes}
	if next != "" {
		resp["nextPageToken"] = next
	}
	writeJSON(w, http.StatusOK, resp)
}
