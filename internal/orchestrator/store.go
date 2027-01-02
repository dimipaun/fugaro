// The state store: the compare-and-swap the single-writer rule rests on (O3,
// F5, G9).
//
// `orchestrator/<id>` carries the three siblings a daemon has always kept —
// `state`, `lease` and `audit` — and, since D2735, one node per imported plan
// (`plans/<plan>`) and one for the standing backlog (`backlog`). Every write in
// this package goes to one of them and never to the parent: a PUT of the parent
// wipes its children, and one shared ETag would make every heartbeat a write to
// the state node (TestHeartbeatDoesNotMoveTheStateETag). The id is escaped with
// budget.Key, the tree's one escaper, so the node a writer names and the node
// O2's rules grant are the same key.
//
// Nothing here reads a clock, and nothing here calls a model or a network of
// its own: a Node is an ETag, a path and a decision about whether a write may
// happen. That is what makes the fence — the write that must be refused — a
// unit test rather than a cloud experiment.

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The orchestrator subtree. SubtreeRoot is the prefix O2's rules grant and the
// name a reader looks up, so it is one constant rather than four string
// literals: which subtree a node belongs to is read from this and from nothing
// else. The name is deliberately not PathRoot — that is the coordinator's
// subtree's name (internal/coordpath, its one owner) — so the two subtrees
// cannot be confused by a reader of this package.
const (
	// SubtreeRoot is the orchestrator's top-level subtree.
	SubtreeRoot = "orchestrator"
	// StateNode, LeaseNode and AuditNode are the three siblings, one of each
	// per orchestrator id.
	StateNode = "state"
	LeaseNode = "lease"
	AuditNode = "audit"
	// PlansNode is the parent of one node per imported plan, and BacklogNode
	// is the standing backlog's own node: the two D2735 adds beside the three
	// above, so that a plan of a hundred tasks and every open issue do not have
	// to share the state node's caps (F34, shard.go).
	PlansNode   = "plans"
	BacklogNode = "backlog"
)

// The refusals this node's three siblings share. They wrap like the patch's
// own (patch.go), so a caller tells a lost race from a refusal from an outage.
var (
	// ErrStateMoved is a save refused because the node moved since the caller
	// read it, and a write with no ETag of its own. Nothing was written.
	ErrStateMoved = errors.New("orchestrator: the state moved and is not this writer's")
	// ErrLeaseLost is a write (or a beat) refused because this daemon no
	// longer holds the lease: something else owns the orchestrator id now, and
	// a daemon that lost the lease acts on nothing.
	ErrLeaseLost = errors.New("orchestrator: the lease is not this daemon's")
	// ErrLeaseContention is a lease claim refused because the ETag moved under
	// every bounded attempt.
	ErrLeaseContention = errors.New("orchestrator: the lease node moved under every attempt")
	// ErrNotThisNode is a load (or a save) of a document that belongs to
	// another orchestrator id or another loop. The paths are built from an id,
	// so a state read by the wrong loop would be acted on as if it were its
	// own.
	ErrNotThisNode = errors.New("orchestrator: the document belongs to another orchestrator")
	// ErrNoServerTime is a stamp asked for before any reading of the database
	// server's clock. Nothing is written with a laptop's clock instead
	// (D1230): an unavailable server time is a refusal, not a fallback.
	ErrNoServerTime = errors.New("orchestrator: no server time has been read")
)

// CAS is the compare-and-swap half of the Realtime Database client
// (internal/rtdb). It is an interface because the fence is what this package
// is about: a test holds a daemon to a store it controls, and nothing here
// reaches for a transport of its own.
type CAS interface {
	GetETag(ctx context.Context, path string, out any) (etag string, found bool, err error)
	PutIfMatch(ctx context.Context, path, etag string, v any) error
}

// Reader is the read half of the Realtime Database client (internal/rtdb): one
// node read and the server's own clock. It is narrower than CAS on purpose —
// nothing in it writes — so a surface that only reads is built over this one
// and cannot change a node even by mistake. The front door's reach into the
// node is one, and its account holds the database's read and nothing else
// (O16b, D2020).
type Reader interface {
	Get(ctx context.Context, path string, out any) (found bool, err error)
	ServerNow() (time.Time, bool)
}

// ETag identifies the version of the state node a caller read. It is the
// precondition of the next save, and an empty one is refused rather than
// turned into an unconditional write.
type ETag string

// Store is one node of the orchestrator subtree — the state node, a plan's or
// the backlog's (D2735) — as the CLI (O5), the planner (O6) and the daemon
// (O8) use it.
type Store interface {
	Load(ctx context.Context) (State, ETag, error)
	Save(ctx context.Context, s State, etag ETag) error
}

// ServerNow is the database server's clock (rtdb.Client.ServerNow): the only
// clock a stamp under this subtree may come from, because a laptop's own clock
// is exactly what the lease and the audit's order must not depend on (D1230).
// ok is false before any response has been read.
type ServerNow func() (time.Time, bool)

// LeaseGuard is the lease a writer holds (Lease). Save checks it before the one
// write it makes, because the lease and the state ETag are separate nodes: a
// daemon that lost its lease still holds a fresh state ETag, so nothing else in
// this write would stop it (G9).
type LeaseGuard interface {
	Held(ctx context.Context) (bool, error)
}

// NodeOptions is what a state node is built from. It is a struct rather than
// four arguments because the agent id and the role are both names of the same
// shape, and an argument swap between them would build a node that reads
// nothing and refuses everything.
type NodeOptions struct {
	// DB is the store the node is read and written through.
	DB CAS
	// AgentID is the orchestrator id: the `<id>` of `orchestrator/<id>`.
	AgentID string
	// Role is the loop that keeps this node (RoleOrchestrator or
	// RoleCoordinator). A state that says another one is refused
	// (ErrNotThisNode), because two loops sharing an id would read each
	// other's work as their own.
	Role string
	// Lease is the fence this writer holds, or nil for a writer that holds
	// none — a person's own patch (D1241), which is why the fence is checked
	// only when there is one: see Save.
	Lease LeaseGuard
	// Shard is which node of the subtree this store is for: the zero Shard is
	// the state node, PlanShard(plan) is one imported plan's and ShardBacklog
	// is the standing backlog's (D2735). Each holds a State with today's caps
	// and is read and saved by its own ETag under the one project lease, so
	// which node a store writes is the only thing a shard decides.
	Shard Shard
}

// Node is one orchestrator's state node, or — with a shard — one of the nodes
// beside it: a plan's or the backlog's.
type Node struct {
	db      CAS
	agentID string
	role    string
	lease   LeaseGuard
	shard   Shard
	path    string

	// audit, when set, is told what each Save changed against the last Load.
	audit     *Audit
	auditWarn func(error)
	seen      atomic.Pointer[loaded]
}

type loaded struct {
	etag  ETag
	items map[string]itemSeen
}

// SetAudit has every later Save log its phase changes and approvals as the
// daemon's. A line that cannot be written goes to warn and never fails the
// save, which has landed.
func (n *Node) SetAudit(log *Audit, warn func(error)) { n.audit, n.auditWarn = log, warn }

// The store the daemon is handed is this one, and the client it is handed is
// rtdb's: a narrowing of either interface would otherwise be found by the next
// task rather than here.
var (
	_ Store = (*Node)(nil)
	_ CAS   = (*rtdb.Client)(nil)
)

// NewNode builds one node of an orchestrator id: its state node, or the node
// of a shard. The id, the role, the shard and the lease's holder are checked
// here rather than at the first write, so a daemon is refused its own
// construction rather than a tick.
func NewNode(opts NodeOptions) (*Node, error) {
	if opts.DB == nil {
		return nil, errors.New("orchestrator: a state node needs a store to be read and written through")
	}
	opts.AgentID = shardOwner(opts.AgentID, opts.Shard)
	path, err := shardPath(opts.AgentID, opts.Shard)
	if err != nil {
		return nil, err
	}
	if !roleRE.MatchString(opts.Role) {
		return nil, fmt.Errorf("%w: the role %q is not a loop's name", ErrInvalid, safetext.OneLine(opts.Role))
	}
	return &Node{db: opts.DB, agentID: opts.AgentID, role: opts.Role, lease: opts.Lease, shard: opts.Shard, path: path}, nil
}

// Path returns the node's path: `orchestrator/<id>/state` for a state node,
// and the shard's own path for a plan's or the backlog's.
func (n *Node) Path() string { return n.path }

// Shard returns which node of the subtree this store is: the zero Shard for
// the state node, ShardBacklog for the standing backlog's and PlanShard(plan)
// for one imported plan's (D2735).
//
// A cycle names the node it is working from this: the audit line a compaction
// writes and the line the log keeps of a node it could not bring under its
// target both name the node they are about, and a node's own name is its shard
// and never its path (ShardName). A store built without a shard is the state
// node, which is what every caller of this package had before there were
// shards.
func (n *Node) Shard() Shard { return n.shard }

// Load reads the node and returns it with the ETag the next save must
// carry.
//
// A node that does not exist yet loads as this orchestrator's empty state, so a daemon's first tick creates the node
// with Save and there is no second, unconditional "create" path. A document
// this release cannot read is refused rather than repaired: the decode is
// strict, an older schema version is raised (which the next Save then writes) as
// far as `fugaro update` allows (RaisedPath), a newer one is refused (ErrSchemaVersion), and a document
// ValidState refuses is refused here too (D1241).
//
// A node another id or role wrote is refused (ErrNotThisNode) and comes back
// as no state at all: fail closed, on the one document a daemon would
// otherwise act on as if it were its own.
func (n *Node) Load(ctx context.Context) (State, ETag, error) {
	var raw json.RawMessage
	etag, found, err := n.db.GetETag(ctx, n.path, &raw)
	if err != nil {
		return State{}, "", err
	}
	s, err := stateAt(raw, found, n.agentID, n.role)
	if err != nil {
		return State{}, "", err
	}
	if s.SchemaVersion < SchemaVersion && n.raised(ctx) {
		s, _ = Migrate(s)
	}
	if n.audit != nil {
		n.seen.Store(&loaded{etag: ETag(etag), items: seenItems(s)})
	}
	return s, ETag(etag), nil
}

// RaisedPath is the node `fugaro update` writes the newest schema version every
// deployed reader of the project's state nodes accepts to: a bare number, never
// lowered. It is the project's and not a node's own, so a plan imported and a
// queue opened after the update start at it too. Only an admin's IAM writes it.
const RaisedPath = "config/policy/orchestrator_state_version"

// raised reports whether `fugaro update` allows SchemaVersion. One that cannot
// be read keeps the version every reader accepts; the next load asks again.
func (n *Node) raised(ctx context.Context) bool {
	var v int
	_, found, err := n.db.GetETag(ctx, RaisedPath, &v)
	return err == nil && found && v >= SchemaVersion
}

// ReadState reads one orchestrator's state node for a reader that holds
// nothing: no ETag to save under and no lease to keep. It is ReadShard at the
// state node, which is the node every caller of this package had before there
// were shards.
//
// The role is the caller's and not the document's, as it is for a Node: the
// front door reads the project's own orchestrator (RoleOrchestrator), which is
// the loop the CLI reads too, so it cannot come to read the coordinator's
// document as an orchestrator's.
func ReadState(ctx context.Context, db Reader, agentID, role string) (State, error) {
	return ReadShard(ctx, db, agentID, role, ShardState)
}

// ReadShard reads one node of the subtree for a reader that holds nothing: the
// state node (ReadState), one imported plan's node, or the standing backlog's
// (D2735). It is Node.Load's read without the node's own writer, for the
// surfaces that only display a state — the front door's get_state is one
// (O16b), and the CLI's brief reads a plan's node and the backlog's — so both
// ends of every node apply the same rule to what they read: an absent node is
// this orchestrator's empty state rather than an error, and a document another
// id or role wrote is refused (ErrNotThisNode).
func ReadShard(ctx context.Context, db Reader, agentID, role string, shard Shard) (State, error) {
	agentID = shardOwner(agentID, shard)
	path, err := shardPath(agentID, shard)
	if err != nil {
		return State{}, err
	}
	var raw json.RawMessage
	found, err := db.Get(ctx, path, &raw)
	if err != nil {
		return State{}, err
	}
	return stateAt(raw, found, agentID, role)
}

// stateAt is the one reading of a state node's document: what a writer's Load
// and a reader's ReadState both do with the bytes they found. The role is
// checked here rather than at the write, because two loops sharing an id would
// read each other's work as their own.
//
// The size target is not checked, and a node over it reads back as it stands:
// it is the corner the compaction exists for (compact.go), and a reader that
// refused the document would leave the node neither repairable by the daemon
// nor readable by a person.
func stateAt(raw json.RawMessage, found bool, agentID, role string) (State, error) {
	if !found {
		return State{SchemaVersion: HeldSchemaVersion, AgentID: agentID, Role: role}, nil
	}
	s, err := decodeStateForStore(raw)
	if err != nil {
		return State{}, err
	}
	if s.AgentID != agentID || s.Role != role {
		return State{}, notThisNode(s.AgentID, s.Role, agentID, role)
	}
	return s, nil
}

// notThisNode is the refusal both halves of this node's reading make: the
// document says it is another orchestrator's, or another loop's.
func notThisNode(agentID, role, wantAgentID, wantRole string) error {
	return fmt.Errorf("%w: the document is %q/%q, this node is %q/%q",
		ErrNotThisNode, safetext.OneLine(agentID), safetext.OneLine(role),
		safetext.OneLine(wantAgentID), safetext.OneLine(wantRole))
}

// Save writes s at the node, under etag.
//
// The write is conditional, always: an empty ETag is refused rather than turned
// into a PUT, so no path through this method forces a write past the node's
// current version (F5, G9). A 412 is a lost race and comes back as
// ErrStateMoved, **without a second attempt**: s was derived from the document
// the caller read at etag, so pushing it again under a fresher ETag would write
// over whatever landed in between — the lost update the compare-and-swap exists
// to prevent, and a revision that would stand for two different documents. The
// plan's bounded re-read is bounded by that, at one write, and the caller
// re-reads and derives the action again from the state as it now is, which is
// what level-triggered means (D1229).
//
// The lease is checked before the write, and that is where G9's re-check before
// a retry lands once there is no retry: the state write is what records the
// intent a daemon then acts on ("only the committed intent stops the second
// spawn", D1231), so a daemon whose lease went to another machine must not
// write one, however fresh its ETag is (the two are separate nodes and the
// lease moving does not move the state). A writer that holds no lease — the
// person's own patch (O5) — is not fenced here and gets the one conditional
// write its ETag already bounds.
func (n *Node) Save(ctx context.Context, s State, etag ETag) error {
	if err := n.owns(s.AgentID, s.Role); err != nil {
		return err
	}
	raw, err := encodeStateForStore(s)
	if err != nil {
		return err
	}
	if etag == "" {
		return fmt.Errorf("%w: a write with no ETag is a forced write, and this store never forces one", ErrStateMoved)
	}
	if err := n.checkLease(ctx); err != nil {
		return err
	}
	err = n.db.PutIfMatch(ctx, n.path, string(etag), json.RawMessage(raw))
	if err == nil {
		n.logChanges(ctx, s, etag)
		return nil
	}
	if !errors.Is(err, rtdb.ErrPrecondition) {
		return err
	}
	return fmt.Errorf("%w: the node moved since it was read: %w", ErrStateMoved, err)
}

func (n *Node) logChanges(ctx context.Context, s State, etag ETag) {
	was := n.seen.Load()
	if n.audit == nil || was == nil || was.etag != etag {
		return
	}
	if _, err := n.audit.AppendAll(ctx, changeEntries(n.path, was.items, s, ActorDaemon)); err != nil && n.auditWarn != nil {
		n.auditWarn(err)
	}
}

// checkLease is the fence on the one write. An unreadable lease is a refusal
// too, not a reason to write: a daemon that cannot say whether it still holds
// the orchestrator id is a daemon that does not write the state.
func (n *Node) checkLease(ctx context.Context) error {
	if n.lease == nil {
		return nil
	}
	held, err := n.lease.Held(ctx)
	if err != nil {
		return fmt.Errorf("checking the lease before writing the state: %w", err)
	}
	if !held {
		return fmt.Errorf("%w: the lease is not this daemon's, so the state is not written", ErrLeaseLost)
	}
	return nil
}

func (n *Node) owns(agentID, role string) error {
	if agentID != n.agentID || role != n.role {
		return notThisNode(agentID, role, n.agentID, n.role)
	}
	return nil
}

// PathNode is the parent of the three siblings, `orchestrator/<id>`: the node
// the rules grant and the one a writer must never PUT.
func PathNode(agentID string) (string, error) {
	if err := checkAgentID(agentID); err != nil {
		return "", err
	}
	return SubtreeRoot + "/" + budget.Key(agentID), nil
}

// PathState, PathLease and PathAudit are the three siblings of one
// orchestrator id. They are separate nodes, so a heartbeat moves the lease's
// ETag and nothing else (G9).
func PathState(agentID string) (string, error) { return pathOf(agentID, StateNode) }
func PathLease(agentID string) (string, error) { return pathOf(agentID, LeaseNode) }
func PathAudit(agentID string) (string, error) { return pathOf(agentID, AuditNode) }

func pathOf(agentID, node string) (string, error) {
	parent, err := PathNode(agentID)
	if err != nil {
		return "", err
	}
	return parent + "/" + node, nil
}

// checkAgentID refuses an id a path could not carry. The escaped key is what
// the rules grant and what a reader looks up, so an id the rule refuses is
// refused here rather than escaped into a node nobody grants.
//
// The rule is the orchestrator id's own (naming.go, D3207): a project's name
// for its default orchestrator, and `<project>~<name>` for a named one. It is
// deliberately not idRE widened (F36) — an orchestrator id and a work item's
// id share one keyspace, and an id carrying `~` must never be an item's.
func checkAgentID(agentID string) error {
	if !ValidOrchestratorID(agentID) {
		return fmt.Errorf("%w: the agent id %q is not an orchestrator id: an id is a project's name, or a project's name, a %s and a slug (naming.go)",
			ErrInvalid, safetext.OneLine(agentID), NameSeparator)
	}
	return nil
}
