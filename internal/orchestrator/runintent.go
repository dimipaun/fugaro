package orchestrator

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/task"
)

// TaskMismatch is what a stored task and the intent of its run disagree about,
// and "" where they agree. The words are a closed set.
type TaskMismatch string

const (
	MismatchNoTask TaskMismatch = "no-task"
	MismatchTask   TaskMismatch = "task"
	MismatchTitle  TaskMismatch = "title"
	MismatchKind   TaskMismatch = "kind"
	MismatchRecipe TaskMismatch = "recipe"
	MismatchEngine TaskMismatch = "engine"
	MismatchBase   TaskMismatch = "base"
)

// TaskMismatches is the whole vocabulary.
var TaskMismatches = []TaskMismatch{MismatchNoTask, MismatchTask, MismatchTitle, MismatchKind, MismatchRecipe, MismatchEngine, MismatchBase}

// StatesTask reports whether the attempt's intent says what its task has to be.
// One from before schema 10 states no kind and no digest.
func (s Spec) StatesTask() bool { return s.Kind != "" || s.TaskDigest != "" }

// Mismatch holds a stored task to what the attempt's intent states: its digest
// first, and then, in the task's own fields, the kind, the pull request, the
// recipe, the engine and the base. digest is of the exact bytes ts was read
// from. It is the one comparison, the resident launcher's and the credentials
// service's.
func (s Spec) Mismatch(ts *task.Spec, digest string) TaskMismatch {
	follows := ts.Branch != "" || ts.PR != 0 || ts.PreviousRun != ""
	reads := !follows && len(ts.ReviewPRs) == 1 && ts.ReviewPRs[0] == s.PR
	kind := false
	switch s.Kind {
	case IntentReview:
		kind = ts.Mode == recipe.ModeReview && reads
	case IntentJudge:
		kind = ts.Mode == recipe.ModeEvaluate && reads
	case "", IntentRun, IntentFollowUp, IntentRebase:
		kind = follows == (s.PR != 0) && ts.PR == s.PR && (s.Kind == "" || follows == (s.Kind != IntentRun)) &&
			len(ts.ReviewPRs) == 0 && ts.Mode != recipe.ModeReview
	}
	switch {
	case s.TaskDigest == "":
		return MismatchNoTask
	case digest != string(s.TaskDigest):
		return MismatchTask
	case ts.TitleLine() == "":
		return MismatchTitle
	case !kind:
		return MismatchKind
	case !s.runsRecipe(StoredRecipe(ts)):
		return MismatchRecipe
	case ts.Engine != s.Engine:
		return MismatchEngine
	case s.Base != TaskBase(ts):
		return MismatchBase
	}
	return ""
}

// runsRecipe reports whether name is what the intent's recipe resolves to: the
// name itself, or the repository's own copy of it. An item that names none runs
// what its repository's agent.recipe says, which no intent states.
func (s Spec) runsRecipe(name string) bool {
	return s.Recipe == "" || name == s.Recipe || slices.ContainsFunc(config.Providers, func(kind string) bool {
		return name == recipe.CopyName(s.Recipe, kind, s.Repo)
	})
}

// StoredRecipe is the name of a task's recipe: a task that carries none runs the
// catalog's default.
func StoredRecipe(ts *task.Spec) string {
	if ts.Recipe == nil {
		return recipe.DefaultName
	}
	return ts.Recipe.Name
}

// TaskBase is the base branch a task is launched on. Its own field is empty for
// the default one, which the ref then names.
func TaskBase(ts *task.Spec) string {
	return cmp.Or(ts.BaseBranch, ts.Ref, config.DefaultBaseBranch)
}

// OpenAttempt is the attempt of s that names runID and has not reported: its id
// and its spec, with what its intent pinned.
func OpenAttempt(s State, runID string) (string, Spec, bool) {
	for _, it := range s.Intents {
		if it.RunID == runID && it.Outcome == "" {
			w, _ := s.Item(IntentItem(it.ID))
			return it.ID, intentSpec(w, it), true
		}
	}
	return "", Spec{}, false
}

// runStateLimit bounds the whole of ReadRunState. A launch may look up twice,
// and the client that waits for its ticket gives up at 30 s.
const runStateLimit = 8 * time.Second

// ReadRunState reads the node of one project whose open intent names runID: the
// state node and each imported plan of every orchestrator, and the backlog. It
// is the zero State where no node does, and an error where none does and a node
// could not be read within runStateLimit. That is a list of the orchestrators,
// and for each of them a list of its plans and one read a node.
//
// No read waits for one it does not follow from, so a node that hangs hides no
// other.
// shortcut: 8 reads at a time, so 8 that hang hide the rest; raise it when a
// project has that many nodes that can hang apart.
func ReadRunState(ctx context.Context, db ShardDB, project, role, runID string) (State, error) {
	ctx, cancel := context.WithTimeout(ctx, runStateLimit)
	defer cancel()
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		unread []error
	)
	found, slots := map[string]State{}, make(chan struct{}, 8)
	read := func(do func() error) {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := do(); err != nil {
				mu.Lock()
				defer mu.Unlock()
				unread = append(unread, err)
			}
		})
	}
	node := func(id string, shard Shard) {
		read(func() error {
			s, err := ReadShard(ctx, db, id, role, shard)
			if _, _, ok := OpenAttempt(s, runID); err == nil && ok {
				mu.Lock()
				defer mu.Unlock()
				found[id+"/"+string(shard)] = s
			}
			return err
		})
	}
	nodes := func(id string) {
		node(id, ShardState)
		read(func() error {
			plans, err := PlanNames(ctx, db, id)
			for _, name := range plans {
				node(id, PlanShard(name))
			}
			return err
		})
	}
	node(project, ShardBacklog)
	nodes(project)
	read(func() error {
		ids, err := NodeIDs(ctx, db)
		for _, id := range ids {
			if id != project && projectOf(id) == project {
				nodes(id)
			}
		}
		return err
	})
	wg.Wait()
	if len(found) > 0 {
		// The same one every time, should two nodes name the run.
		return found[slices.Min(slices.Collect(maps.Keys(found)))], nil
	}
	return State{}, errors.Join(unread...)
}
