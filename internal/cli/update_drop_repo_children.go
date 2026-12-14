package cli

import (
	"context"
	"fmt"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// dropChildrenStage is the policy stage with one more act in `fugaro update`:
// the per-repository admission children (config/policy/repos/$slug) are
// deleted, in one patch, once. No reader of this release asks them, and no run
// holds one, so a run in flight is untouched (docs/design/update-in-flight.md).
// It deletes data: only that path, and only through update's door.
type dropChildrenStage struct {
	*gitCopyPolicyStage
	dropped bool
}

func newDropChildrenStage(inner *gitCopyPolicyStage) *dropChildrenStage {
	return &dropChildrenStage{gitCopyPolicyStage: inner}
}

// childrenOwed lists the children, or the reason the read is skipped. Any
// other door leaves them where they are.
func (s *dropChildrenStage) childrenOwed(ctx context.Context) (db *rtdb.Client, keys []string, skip string, err error) {
	e := s.eng
	if e.r.o.doorName() != updateDoor.name || policyNodeUnreachable(e.lc) {
		return nil, nil, "", nil
	}
	lc, db, err := budgetDBFor(ctx, e.lc)
	if err != nil {
		return nil, nil, "", err
	}
	if why := budgetDBUnadopted(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "this stage deletes nothing there", selfCommand()+" update"); why != "" {
		return nil, nil, why, nil
	}
	keys, err = policyRepoChildren(ctx, db, lc)
	return db, keys, "", err
}

func dropChildrenDetail(n int) string {
	return fmt.Sprintf("deleted %d per-repository admission record(s) at %s", n, projectpolicy.PathRepos())
}

func (s *dropChildrenStage) Check(ctx context.Context) (initflow.Status, error) {
	st, err := s.gitCopyPolicyStage.Check(ctx)
	if err != nil {
		return st, err
	}
	_, keys, _, err := s.childrenOwed(ctx)
	if err != nil || len(keys) == 0 {
		return st, err
	}
	owed := fmt.Sprintf("%d per-repository admission record(s) at %s are deleted", len(keys), projectpolicy.PathRepos())
	if st.State == initflow.Done {
		return initflow.Status{State: initflow.Todo, Detail: owed}, nil
	}
	st.Detail += "; " + owed
	return st, nil
}

func (s *dropChildrenStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	pl, err := s.gitCopyPolicyStage.Plan(ctx, env)
	if err != nil {
		return pl, err
	}
	_, keys, _, err := s.childrenOwed(ctx)
	if err != nil || len(keys) == 0 {
		return pl, err
	}
	owed := fmt.Sprintf("delete %d per-repository admission record(s) at %s", len(keys), projectpolicy.PathRepos())
	if pl.NothingToDo {
		return initflow.Plan{Detail: owed}, nil
	}
	pl.Detail += "; " + owed
	return pl, nil
}

func (s *dropChildrenStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	out, err := s.gitCopyPolicyStage.Apply(ctx, env)
	if err != nil {
		return out, err
	}
	db, keys, skip, err := s.childrenOwed(ctx)
	if err != nil {
		return out, err
	}
	if skip != "" {
		out.Detail += "; " + skip
		return out, nil
	}
	if len(keys) == 0 {
		return out, nil
	}
	updates := make(map[string]any, len(keys))
	for _, k := range keys {
		updates[k] = nil
	}
	if err := db.Patch(ctx, projectpolicy.PathRepos(), updates); err != nil {
		return out, dbErr(s.eng.lc, err, true)
	}
	s.dropped = true
	fmt.Fprintln(s.eng.r.w, dropChildrenDetail(len(keys)))
	out.Changed = true
	if out.Detail == "" || out.Detail == "No changes" {
		out.Detail = dropChildrenDetail(len(keys))
	} else {
		out.Detail += "; " + dropChildrenDetail(len(keys))
	}
	return out, nil
}

func (s *dropChildrenStage) Verify(ctx context.Context) error {
	if err := s.gitCopyPolicyStage.Verify(ctx); err != nil || !s.dropped {
		return err
	}
	_, keys, _, err := s.childrenOwed(ctx)
	if err != nil {
		return err
	}
	if len(keys) > 0 {
		return fmt.Errorf("%d per-repository admission record(s) are still at %s", len(keys), projectpolicy.PathRepos())
	}
	return nil
}
