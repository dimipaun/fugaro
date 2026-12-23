package infra

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"

	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/firestore"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/workspace"
)

// emptyBuckets deletes every object and version of the installation's
// buckets: the roots' destroy is refused on a bucket that holds any. Every
// bucket is proved to be Fugaro's in this project before the first delete.
func emptyBuckets(ctx context.Context, c *Clients, gcpProject string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	num, err := ProjectNumber(ctx, c, gcpProject)
	if err != nil {
		return err
	}
	var there []string
	want := map[string]string{gcp.LabelManaged: gcp.ManagedValue}
	for _, name := range names {
		b, err := c.Storage.Buckets.Get(name).Context(ctx).Do()
		switch {
		case notFound(err):
			continue
		case err != nil:
			return fmt.Errorf("reading gs://%s: %w", name, err)
		case b.ProjectNumber != num || !hasMarks(b.Labels, want):
			return userErr("gs://%s is not marked as Fugaro's in project %s, so nothing in it is deleted", name, gcpProject)
		}
		there = append(there, name)
	}
	for _, name := range there {
		if err := deleteObjects(ctx, c, name, ""); err != nil {
			return err
		}
	}
	return nil
}

// deleteObjects deletes every version of every object under prefix.
func deleteObjects(ctx context.Context, c *Clients, bucket, prefix string) error {
	var all []*storage.Object
	err := c.Storage.Objects.List(bucket).Versions(true).Prefix(prefix).Pages(ctx, func(o *storage.Objects) error {
		all = append(all, o.Items...)
		return nil
	})
	if notFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("listing gs://%s: %w", bucket, err)
	}
	for _, o := range all {
		err := c.Storage.Objects.Delete(bucket, o.Name).Generation(o.Generation).Context(ctx).Do()
		if err != nil && !notFound(err) {
			return fmt.Errorf("deleting gs://%s/%s#%s: %w", bucket, o.Name, strconv.FormatInt(o.Generation, 10), err)
		}
	}
	return nil
}

// deleteStateBuckets deletes the state buckets, each one only after
// CheckStateBucket says it is this project's and Fugaro's. Only Fugaro's own
// objects are deleted, so a bucket holding anything else stays and fails.
func deleteStateBuckets(ctx context.Context, c *Clients, gcpProject string, names []string) error {
	var there []string
	for _, name := range names {
		exists, err := CheckStateBucket(ctx, c, gcpProject, name)
		if err != nil {
			return err
		}
		if exists {
			there = append(there, name)
		}
	}
	for _, name := range there {
		if err := deleteObjects(ctx, c, name, "fugaro/"); err != nil {
			return err
		}
		if err := c.Storage.Buckets.Delete(name).Context(ctx).Do(); err != nil && !notFound(err) {
			return fmt.Errorf("deleting the state bucket gs://%s: %w", name, err)
		}
	}
	return nil
}

// fugaroNodes are the Realtime Database's root nodes Fugaro writes, but for
// "fugaro", which holds the mark and goes last.
var fugaroNodes = []string{
	"config", "runs", "spend", "agents", "outcomes", "mailbox", "mcpauth", rules.PathBuildLeases,
	rules.PathOrchestrator, "creds", "coordinator", "pairing", runstore.PauseNodeRoot, "runIndex",
	rules.WorkspaceRecordPath, rules.WorkspaceTokenPath, rules.WorkspaceMeterPath, rules.WorkspaceRollupPath,
}

// fugaroCollections are Firestore's, but for the mark's, which goes last.
var fugaroCollections = []string{
	runindex.EntriesCollection, runindex.SummaryCollection, runindex.PlanSummaryCollection,
	budget.SpendCollection, workspace.AuditCollection,
}

// fugaroData is the two databases destroy leaves; a nil client is none.
type fugaroData struct {
	db                                   *rtdb.Client
	fs                                   *firestore.Client
	project, gcpProject, firebaseProject string
}

// deleteFugaroData deletes what Fugaro wrote in the databases, never a
// database or another path. A database without this installation's mark is
// left untouched, which is also what a finished earlier run looks like.
func deleteFugaroData(ctx context.Context, d fugaroData, w io.Writer) error {
	if err := d.deleteRTDB(ctx, w); err != nil {
		return err
	}
	return d.deleteFirestore(ctx, w)
}

func (d fugaroData) deleteRTDB(ctx context.Context, w io.Writer) error {
	if d.db == nil {
		return nil
	}
	var m dbMark
	found, err := d.db.Get(ctx, budget.PathMark, &m)
	switch {
	case err != nil:
		return dbErr("reading "+budget.PathMark, err)
	case !found:
		fmt.Fprintln(w, "The Realtime Database has no Fugaro mark; nothing in it is deleted")
		return nil
	case m.By != markBy || m.Project != d.project || m.GCPProject != d.gcpProject:
		return userErr("the Realtime Database is marked for project %q in %q, not this one; nothing in it is deleted", m.Project, m.GCPProject)
	}
	nodes := map[string]any{}
	for _, n := range fugaroNodes {
		nodes[n] = nil
	}
	for _, update := range []map[string]any{nodes, {"fugaro": nil}} {
		if err := d.db.Patch(ctx, "", update); err != nil {
			return dbErr("deleting Fugaro's data", err)
		}
	}
	return nil
}

func (d fugaroData) deleteFirestore(ctx context.Context, w io.Writer) error {
	if d.fs == nil {
		return nil
	}
	marked, err := d.firestoreMarked(ctx)
	if err != nil {
		return err
	}
	if !marked {
		fmt.Fprintln(w, "Firestore has no Fugaro mark; nothing in it is deleted")
		return nil
	}
	for _, coll := range fugaroCollections {
		for {
			docs, err := d.fs.RunQuery(ctx, firestore.Query{Collection: coll})
			if err != nil {
				return fsErr("listing "+coll, err)
			}
			if len(docs) == 0 {
				break
			}
			// A delete that succeeds removes the document, so this ends.
			for _, doc := range docs {
				if err := d.fs.Delete(ctx, coll, doc.ID); err != nil {
					return fsErr("deleting "+coll+"/"+doc.ID, err)
				}
			}
		}
	}
	if err := d.fs.Delete(ctx, FirestoreMetaCollection, FirestoreMarkDoc); err != nil {
		return fsErr("deleting the Firestore mark", err)
	}
	return nil
}

// firestoreMarked reports this installation's mark in Firestore; another
// installation's is an error.
func (d fugaroData) firestoreMarked(ctx context.Context) (bool, error) {
	mark, err := d.fs.Get(ctx, FirestoreMetaCollection, FirestoreMarkDoc)
	switch {
	case errors.Is(err, firestore.ErrNotFound), errors.Is(err, firestore.ErrNoDatabase):
		return false, nil
	case err != nil:
		return false, fsErr("reading the Firestore mark", err)
	}
	s := FirestoreStep{FP: d.firebaseProject, Project: d.project, GCPProject: d.gcpProject}
	if why := s.mark().mismatch(mark.Fields); why != "" {
		return false, userErr("Firestore is marked for another installation (%s); nothing in it is deleted", why)
	}
	return true, nil
}
