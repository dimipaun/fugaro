package infra

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// WorkdirLockFile is the name of the lock file a converge holds while it works
// in a project's terraform workdirs. It is used twice, at two scopes:
//
//   - once for the whole project, in the directory they all live under
//     (<state>/fugaro/terraform/<project> — the parent of InstallationWorkdir,
//     and of FirebaseWorkdir, ManagedWorkdir and RepoWorkdir with them), which
//     is what LockWorkdirs takes and what a binary a release behind takes too;
//   - and once per named root, in that same directory and named for the root
//     (RootLockPath), which is what LockRoots takes so two runs can hold two
//     different roots at once. It is beside the root's workdir and not inside
//     it: locks are taken at the door, once, for every root the run MAY enter
//     (F37), and a lock file inside the workdir would take the workdir into
//     being for a root this run then skips — and for a run that refuses the
//     converge outright, which must change nothing on disk.
//
// The project-wide file is one file and not one per workdir because a single
// run uses several of them and rewrites them all: the installation's, the
// outputs workdir read from it, and the checkout's repository workdir. What
// two runs of fugaro update destroy is each other's TREE — PrepareWorkdir
// removes <workdir>/gcp and writes it again — so the exclusion has to be
// taken before the first of them is prepared and held to the end of the run.
const WorkdirLockFile = "workdir.lock"

// WorkdirLockPath is the project-wide lock file of project's terraform
// workdirs: the one LockWorkdirs takes exclusively, and the one LockRoots
// takes in shared mode so a binary a release behind is still fenced.
func WorkdirLockPath(getenv func(string) string, project string) (string, error) {
	dir, err := InstallationWorkdir(getenv, project)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), WorkdirLockFile), nil
}

// repoRootName is the repository root's name in its workdir. Ground-rules UO6
// took it out of the tree this binary ships (terraformRoots), and it is still
// locked and still entered: the retirement reads the tree the release behind
// left in that workdir, so a run that enters it holds its lock like any other.
const repoRootName = "repo"

// RootLockPath is the lock file of one named root of project: beside the tree
// that root's run rebuilds — or, for the repository root, beside the workdir
// the retirement enters — which is what makes two roots lock apart.
func RootLockPath(getenv func(string) string, project, root string) (string, error) {
	if !terraformRoots[root] && root != repoRootName {
		return "", fmt.Errorf("no Terraform root %q", root)
	}
	dir, err := InstallationWorkdir(getenv, project)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), root+"."+WorkdirLockFile), nil
}

// WorkdirBusyError is another run's lock: what the holder's own lock file
// says about it, which is all a refused run can know. Holder is the name the
// holder took the lock under ("fugaro update"), and PID its process, or 0
// when the file named none.
type WorkdirBusyError struct {
	Project string
	Holder  string
	PID     int
	// Waited is how long LockRoots waited for the holder before giving up.
	// Zero is the refusal at once — LockWorkdirs, and every caller that is
	// not a queue to join — and it is what tells the two sentences apart.
	Waited time.Duration
}

// who is the holder as the refusal and the liveness line name it: the command
// that holds the lock, or "another fugaro update" when the lock file named
// none. pid is its process, as the same sentences print it, or empty when the
// file named none.
func (e *WorkdirBusyError) who() string {
	if e.Holder != "" {
		return "another " + e.Holder
	}
	return "another fugaro update"
}

func (e *WorkdirBusyError) pid() string {
	if e.PID > 0 {
		return fmt.Sprintf(" (pid %d)", e.PID)
	}
	return ""
}

// Error is the refusal's one line. It names the command that is running and
// the project, because on a machine where somebody starts a second update
// that is the whole answer: what to wait for, and that waiting — not a
// deletion of the lock file — is what fixes it. A run that waited first says
// how long it waited, which is the difference between "wait for it" and
// "it is not finishing".
func (e *WorkdirBusyError) Error() string {
	if e.Waited > 0 {
		return fmt.Sprintf("waited %s for %s on project %s%s to finish; rerun when it does", e.Waited.Round(time.Second), e.who(), e.Project, e.pid())
	}
	return fmt.Sprintf("%s is running on this machine for project %s%s, wait for it to finish, then rerun", e.who(), e.Project, e.pid())
}

// errWorkdirLockHeld is what a platform's non-blocking lock reports when the
// lock is somebody else's. It is unexported: the caller's error is the
// *WorkdirBusyError it is turned into.
var errWorkdirLockHeld = errors.New("the workdir lock is held by another process")

// WorkdirLock is a held lock over one lock file — the project's, or one
// root's. It is released by Release, and by the kernel when the process ends
// however it ends — a crash, a SIGKILL, a closed terminal — because the lock
// is the kernel's own on the open file, not a record in the file that a later
// run would have to judge stale.
type WorkdirLock struct {
	f    *os.File
	path string
}

// LockWorkdirs takes project's workdir lock for holder, or reports the run
// that holds it as *WorkdirBusyError. It never waits: a second converge is
// not a queue to join, it is a run that would delete the first one's tree.
//
// It is the whole project's lock, taken exclusively, and it is what a binary
// a release behind takes. LockRoots takes the same file in shared mode and
// one lock per root beside it (D3465), so the two fence each other and two
// LockRoots runs can hold different roots at once.
//
// holder is written into the lock file, and is what a refused run prints; it
// is the command line as the user typed it, such as "fugaro update".
func LockWorkdirs(getenv func(string) string, project, holder string) (*WorkdirLock, error) {
	path, err := WorkdirLockPath(getenv, project)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("the workdir lock directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the workdir lock %s: %w", path, err)
	}
	if err := lockWorkdirFile(f, false); err != nil {
		defer f.Close()
		if errors.Is(err, errWorkdirLockHeld) {
			held, pid := readWorkdirLockHolder(f)
			return nil, &WorkdirBusyError{Project: project, Holder: held, PID: pid}
		}
		return nil, fmt.Errorf("the workdir lock %s: %w", path, err)
	}
	// What the refusal reads: the lock itself is the kernel's, and this line
	// is a courtesy for the person who is about to be told to wait.
	writeWorkdirLockHolder(f, holder)
	return &WorkdirLock{f: f, path: path}, nil
}

// writeWorkdirLockHolder writes what a later refusal reads out of the file:
// the holder's name and its pid, one line. A write that fails leaves the lock
// held and the file saying nothing, which is why it is not the run's failure —
// the alternative is a converge that refuses to run because it could not say
// who it was.
func writeWorkdirLockHolder(f *os.File, holder string) {
	body := holder + " " + strconv.Itoa(os.Getpid()) + "\n"
	_, _ = f.Seek(0, io.SeekStart)
	if _, err := f.WriteString(body); err == nil {
		_ = f.Truncate(int64(len(body)))
	}
}

// RootWaitFunc is called while LockRoots waits for a lock another process
// holds: once a minute, with the line to show, so a run that is waiting is
// visibly alive rather than a run that hung (D3436). It may be nil, and it is
// called with the lock not yet taken.
type RootWaitFunc func(line string)

// rootWaitInterval is how often a waiting run says so, and rootWaitCap is how
// long it waits before refusing. Both are variables rather than constants for
// the same reason internal/report's spinInterval is one: a test can put the
// wait out of its own way.
var (
	rootWaitInterval = time.Minute
	rootWaitCap      = 30 * time.Minute
)

// RootsLock is the set of workdir locks LockRoots holds: project's own lock
// file in shared mode, and one file per named root. It is released by
// Release, and by the kernel when the process ends however it ends.
type RootsLock struct {
	locks []*WorkdirLock
}

// Release gives every lock back, in the reverse of the order they were taken,
// and reports the first failure after trying all of them. It is safe to call
// on a lock that was never taken (nil), so a run can defer it beside the call
// that takes it.
func (l *RootsLock) Release() error {
	if l == nil {
		return nil
	}
	var errs []error
	for i := len(l.locks) - 1; i >= 0; i-- {
		if err := l.locks[i].Release(); err != nil {
			errs = append(errs, err)
		}
	}
	l.locks = nil
	return errors.Join(errs...)
}

// LockRoots takes the workdir locks of the named roots of project for holder,
// in sorted order, and holds them until Release. Unlike LockWorkdirs it
// WAITS: a second update is a queue to join here, not a run to refuse,
// because two runs that hold different roots do not touch each other's trees
// (D3465).
//
// It waits while another process holds one — the context ending, or
// rootWaitCap passing, ends the wait — and says so through waiting once a
// minute (D3436). A wait that ends with the cap is the *WorkdirBusyError of
// the lock that was held, with Waited set, which names the holder's pid.
//
// Two roots lock apart: the lock of each is RootLockPath(root), beside the
// tree that root's run rebuilds. The project's own lock file is taken first
// and in SHARED mode, so a binary a release behind — which takes it
// exclusively (LockWorkdirs) — is refused by this run and this run waits for
// it, and neither can rebuild the other's workdir.
//
// Every lock is taken in the one sorted order, and a run that cannot have a
// later one keeps the earlier ones while it waits: two runs that want
// overlapping sets therefore queue behind each other instead of each holding
// one of the pair the other waits for (F37).
func LockRoots(ctx context.Context, getenv func(string) string, project string, roots []string, holder string, waiting RootWaitFunc) (*RootsLock, error) {
	paths, err := rootLockPaths(getenv, project, roots)
	if err != nil {
		return nil, err
	}
	projectPath, err := WorkdirLockPath(getenv, project)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	held := &RootsLock{}
	projectLock, err := takeRootLock(ctx, projectPath, project, holder, true, start, waiting)
	if err != nil {
		return nil, err
	}
	held.locks = append(held.locks, projectLock)
	for _, path := range paths {
		l, err := takeRootLock(ctx, path, project, holder, false, start, waiting)
		if err != nil {
			_ = held.Release()
			return nil, err
		}
		held.locks = append(held.locks, l)
	}
	return held, nil
}

// rootLockPaths is the lock file of each named root, sorted and with
// duplicates dropped. The sort is the whole of the deadlock rule: every run
// takes the same order, so no two runs can each hold one of a pair the other
// waits for.
func rootLockPaths(getenv func(string) string, project string, roots []string) ([]string, error) {
	if len(roots) == 0 {
		return nil, errors.New("no Terraform root to lock")
	}
	seen := make(map[string]bool, len(roots))
	paths := make([]string, 0, len(roots))
	for _, root := range roots {
		if seen[root] {
			continue
		}
		seen[root] = true
		path, err := RootLockPath(getenv, project, root)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths, nil
}

// takeRootLock takes one lock file for holder, waiting while another process
// holds it. start is when the run reached its door, so the cap covers the
// whole wait rather than each file's.
func takeRootLock(ctx context.Context, path, project, holder string, shared bool, start time.Time, waiting RootWaitFunc) (*WorkdirLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("the workdir lock directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the workdir lock %s: %w", path, err)
	}
	if err := waitForRootFile(ctx, f, path, project, shared, start, waiting); err != nil {
		_ = f.Close()
		return nil, err
	}
	writeWorkdirLockHolder(f, holder)
	return &WorkdirLock{f: f, path: path}, nil
}

// waitForRootFile takes f's lock, waiting for whoever holds it. The lock is
// the kernel's on the open file, so the wait is a retry of the same
// non-blocking request: what is held is re-read each time, because the holder
// the refusal and the liveness line name may be a different process by then.
func waitForRootFile(ctx context.Context, f *os.File, path, project string, shared bool, start time.Time, waiting RootWaitFunc) error {
	for {
		err := lockWorkdirFile(f, shared)
		if err == nil {
			return nil
		}
		if !errors.Is(err, errWorkdirLockHeld) {
			return fmt.Errorf("the workdir lock %s: %w", path, err)
		}
		held, pid := readWorkdirLockHolder(f)
		busy := &WorkdirBusyError{Project: project, Holder: held, PID: pid}
		if err := waitForRoot(ctx, busy, start, waiting); err != nil {
			return err
		}
	}
}

// waitForRoot waits one interval for a lock another process holds, and then
// either says the run is still waiting (D3436) or gives up: the context, or
// the cap. Giving up on the cap is the holder's *WorkdirBusyError with the
// wait recorded, which is the one line the run ends on.
func waitForRoot(ctx context.Context, busy *WorkdirBusyError, start time.Time, waiting RootWaitFunc) error {
	t := time.NewTimer(rootWaitInterval)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
	}
	waited := time.Since(start)
	if waited >= rootWaitCap {
		busy.Waited = waited
		return busy
	}
	if waiting != nil {
		waiting(waitForRootLine(busy, waited))
	}
	return nil
}

// waitForRootLine is the liveness line: who holds the lock, for which
// project, and how long this run has been waiting (D3436).
func waitForRootLine(busy *WorkdirBusyError, waited time.Duration) string {
	return fmt.Sprintf("still waiting for %s%s on project %s (%s)", busy.who(), busy.pid(), busy.Project, waited.Round(time.Second))
}

// readWorkdirLockHolder is what the holder's lock file says: its name and its
// pid, either of which may be missing (an empty file, a file an older fugaro
// wrote, a foreign file). Neither is trusted for anything but the refusal's
// wording — the lock is held or it is not, and that is the kernel's answer.
func readWorkdirLockHolder(f *os.File) (string, int) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0
	}
	b, err := io.ReadAll(io.LimitReader(f, 200))
	if err != nil {
		return "", 0
	}
	fields := strings.Fields(string(b))
	// Every line this format writes ends in the holder's pid, so a body that
	// does not is not one of ours — a foreign file, a file from another tool,
	// a truncated write — and it says nothing rather than naming whatever
	// words happen to be in it.
	if len(fields) == 0 {
		return "", 0
	}
	pid, err := strconv.Atoi(fields[len(fields)-1])
	if err != nil || pid <= 0 {
		return "", 0
	}
	return strings.Join(fields[:len(fields)-1], " "), pid
}

// Release gives up the lock. It is safe to call on a lock that was never
// taken (nil), so a run can defer it beside the call that takes it.
func (l *WorkdirLock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	err := unlockWorkdirFile(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
