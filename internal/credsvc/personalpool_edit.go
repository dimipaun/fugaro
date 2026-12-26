package credsvc

// The edit route (D5130, docs/pool-management/contract-personal-edit.md): one
// change to the caller's own pools, applied by the service to what it reads
// itself, so two writers never drop each other's change (#6832).
//
// Every edit is one conditional write of the person's whole node, and a record
// it does not edit keeps the bytes that were read. A rename of a designated
// pool is three writes (D4768): the new name beside the old, the designation,
// the old name's removal.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// editRefusal is an edit the caller's own records do not allow.
type editRefusal string

func (e editRefusal) Error() string { return string(e) }

const (
	editTaken       editRefusal = "you already have a pool of that name: remove it with `fugaro accounts pool rm`, or choose another"
	editNoTarget    editRefusal = "there is no pool to move into: add it first"
	editNotListed   editRefusal = "the pool does not list one of the members"
	editNoNewMember editRefusal = "a new pool needs at least one member"
	editChanged     editRefusal = "a pool changed during the rename, so both names are kept: compare them with `fugaro accounts pool ls`"
)

// checkPersonalPoolEdit is what the wire reader leaves to the handler: the
// fields an op takes, and their values. An empty pool name must never reach a
// path (personalSeg panics).
func checkPersonalPoolEdit(req PersonalPoolEditRequest) error {
	takesTo := req.Op == "rename" || req.Op == "move"
	switch {
	case !takesTo && req.To != "":
		return errors.New(req.Op + " takes no `to`")
	case req.Op != "add" && req.Rule != "":
		return errors.New(req.Op + " takes no `rule`")
	case req.Op == "rename" && req.Members != nil:
		return errors.New("rename takes no `members`")
	case config.ValidCredentialRef(req.Pool) != "":
		return errors.New("the call names no pool")
	case takesTo && config.ValidCredentialRef(req.To) != "":
		return errors.New("the call names no pool to rename or move to")
	case takesTo && req.To == req.Pool:
		return errors.New("both names are the same pool")
	case (req.Op == "remove" || req.Op == "move") && len(req.Members) == 0:
		return errors.New("the call names no member")
	case !routing.Rule(req.Rule).Valid():
		return errors.New("the call names no rule this release serves pools by: " + strings.Join(ruleWords(), ", "))
	}
	seen := make(map[string]bool, len(req.Members))
	for _, m := range req.Members {
		if seen[m] {
			return errors.New("a member is listed twice: a pool walks each member once")
		}
		seen[m] = true
	}
	return nil
}

// poolPersonalEdit is the edit route's handler.
func (s *Server) poolPersonalEdit(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	caller, ok := s.personalPoolCaller(ctx, w, r)
	if !ok {
		return
	}
	refused := func(msg string) {
		s.refusePersonal(ctx, w, caller.account, StatusRequestRefused, ErrorRequestRefused, requestRefused+msg)
	}
	cl, err := readCall(r, []string{caller.token})
	var req PersonalPoolEditRequest
	if err == nil {
		req, err = readPersonalPoolEditRequest(cl.body)
	}
	if err == nil {
		err = checkPersonalPoolEdit(req)
	}
	if err != nil {
		refused(err.Error())
		return
	}
	if !s.personalPoolReady(ctx, w, caller.account) {
		return
	}
	unavailable := func(msg string) {
		s.refusePersonal(ctx, w, caller.account, StatusUnavailable, ErrorStateUnavailable, msg)
	}
	project, ok := installationProject(s)
	db, isDB := s.cfg.DB.(creds.DB)
	if !ok || !isDB {
		unavailable(personalPoolStoreUnwritt)
		return
	}
	shared, _, err := sharedPolicy(ctx, s)
	if err != nil {
		unavailable("the project's policy could not be read")
		return
	}
	joined := req.To
	if req.Op == "add" {
		joined = req.Pool
		for _, m := range req.Members {
			if _, err := secretname.User(caller.principal.ID, m); err != nil {
				refused(personalPoolMemberForeign)
				return
			}
		}
	}
	if req.Op != "remove" && poolHeldByNode(joined, shared) {
		refused(personalPoolPublishedName)
		return
	}
	e := poolEditor{db: db, principal: caller.principal, project: project}
	var pools []PersonalPoolRecord
	if req.Op == "rename" {
		hidden := poolHeldByNode(req.Pool, shared)
		if !hidden {
			live, paused, err := creds.PoolUsers(ctx, db, req.Pool, &caller.principal, s.now())
			if err != nil {
				s.log.Error("credsvc: a pool's runs could not be read", "error", err)
				unavailable("the runs that may use the pool could not be read")
				return
			}
			if len(live)+len(paused) > 0 {
				refused(poolInUse(live, paused))
				return
			}
		}
		pools, err = e.rename(ctx, req.Pool, req.To, hidden)
	} else {
		pools, err = e.edit(ctx, func(node personalNode) ([]PersonalPoolRecord, error) {
			return node.apply(e, req)
		})
	}
	var no editRefusal
	switch {
	case errors.As(err, &no):
		refused(string(no))
		return
	case err != nil:
		s.log.Error("credsvc: a personal pool could not be edited", "error", err)
		unavailable(personalPoolStoreUnwritt)
		return
	}
	for i := range pools {
		if pools[i].Members == nil {
			pools[i].Members = []string{}
		}
	}
	s.auditPersonalPool(ctx, caller.account, StatusOK)
	writePersonalJSON(w, PersonalPoolEditAnswer{Pools: pools})
}

// poolInUse lists the runs a refused rename is waiting on.
func poolInUse(live, paused []creds.PoolUser) string {
	var parts []string
	for _, group := range []struct {
		word string
		runs []creds.PoolUser
	}{{"live", live}, {"paused", paused}} {
		for _, u := range group.runs {
			parts = append(parts, group.word+" "+u.Slug+" "+u.ID)
		}
	}
	return "runs may use this pool, so end or cancel them first: " + strings.Join(parts, ", ")
}

// poolEditor edits one person's node.
type poolEditor struct {
	db        creds.DB
	principal routing.Principal
	project   string
}

// personalNode is the person's node: the records by key, each as read.
type personalNode map[string]json.RawMessage

// get reads one record of the node; found false is no such pool.
func (n personalNode) get(e poolEditor, pool string) (PersonalPoolRecord, bool, error) {
	raw := n[budget.Key(pool)]
	if len(raw) == 0 || projectpolicy.IsNull(raw) {
		return PersonalPoolRecord{}, false, nil
	}
	var rec PersonalPoolRecord
	err := decodeStrict(raw, &rec)
	if err == nil {
		err = checkPersonalPool(rec, e.principal, pool)
	}
	if err == nil && rec.Project != e.project {
		err = fmt.Errorf("%w: it names another project", errPersonalPool)
	}
	return rec, err == nil, err
}

func (n personalNode) put(rec PersonalPoolRecord) error {
	if rec.Members == nil {
		rec.Members = []string{}
	}
	raw, err := json.Marshal(rec)
	n[budget.Key(rec.Pool)] = raw
	return err
}

// edit hands f the node as read and writes what f left under the ETag read, so
// a writer in between makes f run again on what it wrote.
func (e poolEditor) edit(ctx context.Context, f func(personalNode) ([]PersonalPoolRecord, error)) ([]PersonalPoolRecord, error) {
	path := pathPersonalPools + "/" + personalSeg("principal id", e.principal.ID)
	for range personalPoolAttempts {
		var node personalNode
		etag, _, err := e.db.GetETag(ctx, path, &node)
		if err != nil {
			return nil, fmt.Errorf("credsvc: reading %s: %w", path, err)
		}
		if node == nil {
			node = personalNode{}
		}
		out, err := f(node)
		if err != nil {
			return nil, err
		}
		err = e.db.PutIfMatch(ctx, path, etag, node)
		if errors.Is(err, rtdb.ErrPrecondition) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("credsvc: writing %s: %w", path, err)
		}
		return out, nil
	}
	return nil, fmt.Errorf("credsvc: writing %s: another writer kept changing the node", path)
}

// apply is add, remove and move.
func (n personalNode) apply(e poolEditor, req PersonalPoolEditRequest) ([]PersonalPoolRecord, error) {
	rec, found, err := n.get(e, req.Pool)
	if err != nil {
		return nil, err
	}
	if !found {
		switch {
		case req.Op != "add":
			return nil, editRefusal(personalPoolNoSuchPool)
		case len(req.Members) == 0:
			return nil, editNoNewMember
		}
		rec = PersonalPoolRecord{Principal: e.principal, Project: e.project, Pool: req.Pool, Rule: routing.Rule(req.Rule).RuleOrDefault("")}
	}
	join := func(to *PersonalPoolRecord) {
		for _, m := range req.Members {
			if !slices.Contains(to.Members, m) {
				to.Members = append(to.Members, m)
			}
		}
	}
	if req.Op == "add" {
		if req.Rule != "" {
			rec.Rule = routing.Rule(req.Rule)
		}
		join(&rec)
		return []PersonalPoolRecord{rec}, n.put(rec)
	}
	for _, m := range req.Members {
		if !slices.Contains(rec.Members, m) {
			return nil, editNotListed
		}
	}
	rec.Members = slices.DeleteFunc(rec.Members, func(m string) bool { return slices.Contains(req.Members, m) })
	if req.Op == "remove" {
		return []PersonalPoolRecord{rec}, n.put(rec)
	}
	dst, found, err := n.get(e, req.To)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, editNoTarget
	}
	join(&dst)
	if err := n.put(rec); err != nil {
		return nil, err
	}
	return []PersonalPoolRecord{rec, dst}, n.put(dst)
}

func samePool(a, b PersonalPoolRecord) bool {
	return a.Rule == b.Rule && slices.Equal(a.Members, b.Members)
}

// rename gives the caller's pool a new name. A repeat of a stopped call
// finishes it. A hidden pool (its name is published) leaves the designation,
// which means the published pool.
func (e poolEditor) rename(ctx context.Context, from, to string, hidden bool) ([]PersonalPoolRecord, error) {
	// named is the pool of this project the caller's designation names.
	named := ""
	if !hidden {
		d, found, err := creds.ReadDesignation(ctx, e.db, e.principal)
		if err != nil {
			return nil, err
		}
		if found && d.Project == e.project {
			named = d.Pool
		}
	}
	var written PersonalPoolRecord
	designated := false
	out, err := e.edit(ctx, func(n personalNode) ([]PersonalPoolRecord, error) {
		old, found, err := n.get(e, from)
		if err != nil {
			return nil, err
		}
		cur, taken, err := n.get(e, to)
		if err != nil {
			return nil, err
		}
		if !found {
			// Only this rename leaves a designation of a pool that is gone.
			if !taken || named != from {
				return nil, editRefusal(personalPoolNoSuchPool)
			}
			written, designated = cur, true
			return []PersonalPoolRecord{cur}, nil
		}
		leftover := taken && (named == from || named == to) && samePool(old, cur)
		if taken && !leftover {
			return nil, editTaken
		}
		designated = !hidden && (named == from || leftover)
		written = old
		written.Pool = to
		if !designated {
			delete(n, budget.Key(from))
		}
		return []PersonalPoolRecord{written}, n.put(written)
	})
	if err != nil || hidden {
		return out, err
	}
	if designated {
		if _, err := creds.MoveDesignation(ctx, e.db, e.principal, e.project, from, to); err != nil {
			return nil, err
		}
		out, err = e.edit(ctx, func(n personalNode) ([]PersonalPoolRecord, error) {
			return n.dropRenamed(e, from, written)
		})
		if err != nil {
			return nil, err
		}
	}
	// Read again: a designation written meanwhile may still name the old pool.
	_, err = creds.MoveDesignation(ctx, e.db, e.principal, e.project, from, to)
	return out, err
}

// dropRenamed removes the old name, carrying over a change made to it since the
// new one was written, and refuses where neither name holds every account.
func (n personalNode) dropRenamed(e poolEditor, from string, written PersonalPoolRecord) ([]PersonalPoolRecord, error) {
	old, found, err := n.get(e, from)
	if err != nil {
		return nil, err
	}
	cur, taken, err := n.get(e, written.Pool)
	if err != nil {
		return nil, err
	}
	if !found {
		if !taken {
			return []PersonalPoolRecord{}, nil
		}
		return []PersonalPoolRecord{cur}, nil
	}
	kept := cur
	if !taken || samePool(cur, written) {
		kept = old
	}
	// Never guess: a member either name holds or was given must be in the one
	// kept, or a change made meanwhile would drop an account.
	if taken {
		for _, m := range slices.Concat(written.Members, old.Members) {
			if !slices.Contains(kept.Members, m) {
				return nil, editChanged
			}
		}
	}
	kept.Pool = written.Pool
	delete(n, budget.Key(from))
	return []PersonalPoolRecord{kept}, n.put(kept)
}
