package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/verify"
)

const (
	verifySocketName  = "verify.sock"
	verifyMaxOutput   = 1 << 20
	verifyRequestRead = 5 * time.Second
)

// verifyServer runs the agent's `fugaro verify` for the runner, so the record
// is one the runner made in its own process and readiness may count it (F9,
// D4181). It lives for one fenced agent stage.
type verifyServer struct {
	r      *run
	ln     net.Listener
	path   string
	freeze func(pid int) (func() error, error)
	pid    atomic.Int64
	busy   sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// serveVerify serves the stage's verify socket and names it in req.Env; stop
// cancels a verify still running and waits for it, so nothing the stage left
// behind runs on into the commit, the gate or the final verify. An unfenced
// stage gets no socket: its agent could not be frozen, and its records count
// for nothing.
func (r *run) serveVerify(ctx context.Context, name string, req *agent.Request) (stop func()) {
	if r.agentFence(name) == nil {
		return func() {}
	}
	return r.startVerifyServer(ctx, req)
}

func (r *run) startVerifyServer(ctx context.Context, req *agent.Request) (stop func()) {
	s := &verifyServer{r: r, path: filepath.Join(r.d.StateDir, verifySocketName), freeze: r.freezeFn}
	if s.freeze == nil {
		s.freeze = freezeFence
	}
	_ = os.Remove(s.path)
	ln, err := net.Listen("unix", s.path)
	if err != nil {
		r.d.Log.Warn("the agent's verify runs in its own process: no verify socket", "err", r.redactErr(err))
		return func() {}
	}
	_ = os.Chmod(s.path, 0o600)
	s.ln = ln
	s.ctx, s.cancel = context.WithCancel(ctx)
	req.Env = append(slices.Clone(req.Env), verify.SocketEnv+"="+s.path)
	prev := req.OnStart
	req.OnStart = func(pid int) {
		s.pid.Store(int64(pid))
		if prev != nil {
			prev(pid)
		}
	}
	s.wg.Add(1)
	go s.accept()
	return sync.OnceFunc(func() {
		s.cancel()
		_ = s.ln.Close()
		s.wg.Wait()
		_ = os.Remove(s.path)
	})
}

func (s *verifyServer) accept() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handle(conn)
		}()
	}
}

func (s *verifyServer) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(verifyRequestRead))
	var q verify.Request
	// An unknown field is skipped: the client is the agent's own binary, and
	// only the four fields below are ever read.
	if err := json.NewDecoder(io.LimitReader(conn, 4096)).Decode(&q); err != nil {
		_ = json.NewEncoder(conn).Encode(verifyRefusal("the verify request could not be read"))
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	_ = json.NewEncoder(conn).Encode(s.serve(q))
}

func verifyRefusal(msg string) verify.Response { return verify.Response{Error: msg} }

// verifyState is what a served verify must find unchanged around its command.
type verifyState struct {
	head  string
	clean bool
}

func (s *verifyServer) state() (verifyState, bool) { return s.r.treeState(s.ctx) }

// treeState reads HEAD on both sides of the tree: the agent may not be frozen, and a
// commit that moved in between is not the one the tree was compared with.
func (r *run) treeState(ctx context.Context) (verifyState, bool) {
	head, err := r.repo.HeadSHA(ctx)
	if err != nil {
		return verifyState{}, false
	}
	clean, err := r.repo.IsClean(ctx)
	if err != nil {
		return verifyState{}, false
	}
	again, err := r.repo.HeadSHA(ctx)
	return verifyState{head, clean}, err == nil && again == head
}

func (s *verifyServer) serve(q verify.Request) verify.Response {
	r := s.r
	if !s.busy.TryLock() {
		return verifyRefusal("another verify is running; wait for it to end")
	}
	defer s.busy.Unlock()
	if s.ctx.Err() != nil {
		return verifyRefusal("the stage has ended; no verify can run")
	}
	if r.verifySettings == nil {
		return verifyRefusal("the run holds no verify settings")
	}
	// The agent's own copy of the variable is never the served command's: a
	// verify that asked the runner for another would find the first one busy.
	var env []string
	if r.env != nil {
		env = slices.DeleteFunc(slices.Clone(r.env), func(e string) bool { return strings.HasPrefix(e, verify.SocketEnv+"=") })
		env = r.stageVars(env, "", verifyScope(q.Final))
	}
	// A failed test in the agent's own process ends an inherited pass here too,
	// not only before the run's last verify.
	r.dropContradicted()
	out := &cappedBuffer{max: verifyMaxOutput}
	o := verify.Options{
		StateDir: r.d.StateDir, Kind: q.Kind, Rerun: q.Rerun, Final: q.Final, Pick: q.Shard,
		Fence: r.childFence(), Env: env, Settings: r.verifySettings, Held: r.heldVerifyRecords(), Runner: true,
		Stdout: out, Stderr: out, BeforeShards: r.lazyRestore,
	}
	if err := verify.Validate(o); err != nil {
		return verifyRefusal(err.Error())
	}
	if q.Kind == verify.KindTest && !q.Rerun && len(q.Shard) == 0 {
		if at, ok := s.state(); ok && at.clean {
			if chain := verifiedChainOn(o.Held, at.head, r.frozenBase()); chain != nil {
				return verify.Response{Summary: r.passedAlready(chain), Passed: true}
			}
		}
	}
	// Before the deadline is set: a selector call is not the command's time.
	if q.Kind == verify.KindTest && !q.Rerun {
		if o.Tests = r.selectTests(s.ctx, r.frozenBase(), false); o.Tests != nil {
			left, covering := r.leaveOutPassed(s.ctx, o.Tests)
			if covering != nil {
				return verify.Response{Summary: r.passedAlready([]verify.Record{*covering}), Passed: true}
			}
			o.Tests = left
		}
	}
	deadline, _ := r.budget.StepDeadline(r.wf.Timeouts.Verify.Duration)
	if !r.budget.Now().Before(deadline) {
		return verifyRefusal("no time is left for a verify")
	}
	vctx, cancel := context.WithDeadline(s.ctx, r.widenForLazy(deadline))
	defer cancel()

	pid := int(s.pid.Load())
	if pid == 0 {
		return verifyRefusal("the agent has not started; no verify can run")
	}
	resume, err := s.freeze(pid)
	if err != nil {
		r.d.Log.Warn("a served verify ran nothing: the agent's fence did not freeze", "err", r.redactErr(err))
		return verifyRefusal("the agent could not be paused, so no verify ran here")
	}
	var resumeErr error
	resumed := false
	doResume := func() {
		if !resumed {
			resumed = true
			resumeErr = resume()
		}
	}
	defer doResume()

	before, okBefore := s.state()
	memory := r.watchMemory()
	rec, err := verify.Run(vctx, o)
	after, okAfter := s.state()
	doResume()
	if err != nil {
		if q.Kind == verify.KindTest && !(q.Rerun && okBefore) {
			// No record says whether the command failed. A rerun follows a
			// failure this run already saw, or ran nothing.
			r.dropInherited()
		}
		return verifyRefusal(r.redact(err.Error()))
	}
	// A record is clean only if the head and the tree held still for the
	// whole command and the freeze held: otherwise the agent may have changed
	// what the command measured, so it stands for nothing.
	rec.CleanTree = rec.CleanTree && okBefore && okAfter && before == after &&
		rec.HeadSHA == before.head && resumeErr == nil
	// final stays false even for --final: only the runner's own last verify
	// is the run's final one (F9).
	r.noteRunnerVerify(rec, false)
	if q.Kind == verify.KindTest && !rec.Good() && (before.clean || !okBefore) {
		// It started on the commit, and one that left the tree dirty is in no
		// record readiness reads.
		r.dropInherited()
	}
	r.stopForDocker(rec)
	summary := rec.Summary()
	if counted, _ := memory(s.ctx, rec, false); counted {
		summary += "\nthe tests ran out of memory"
	}
	return verify.Response{Output: r.redact(out.String()), Summary: r.redact(summary), Passed: rec.Good()}
}

// passedAlready is the answer to a repeated test of a commit chain verifies.
func (r *run) passedAlready(chain []verify.Record) string {
	how := "already passed"
	if slices.ContainsFunc(chain, func(r verify.Record) bool { return r.Excused }) {
		how = "already run, only known failures,"
	}
	from := fmt.Sprintf("verify #%d", chain[0].N)
	if chain[0].FromRun != "" {
		// An inherited number is the other run's, so the run is named instead.
		from = "from run " + task.ShortRun(r.redact(chain[0].FromRun))
	}
	return fmt.Sprintf("fugaro verify test: %s on %s (%s); not run again", how, shortSHA(chain[0].HeadSHA), from)
}

// cappedBuffer keeps the first max bytes of what two pipes write at once.
type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}
