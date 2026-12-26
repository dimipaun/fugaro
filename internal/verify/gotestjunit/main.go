// Command gotestjunit runs one test command and writes what it did as a JUnit
// XML report.
//
// `fugaro verify test` reads a run's counts, its failures and its flakes out of
// JUnit reports (internal/verify/junit.go), and a stock `go test` writes none:
// this repository's `commands.test` therefore runs each of its `go test`
// invocations through this command (fugaro.yaml), which reads `go test -json`'s
// event stream and converts it to the format the reader knows.
//
// It is this repository's stand-in for gotestsum, whose command line it copies
// -- `--junitfile FILE <the test command>`. The job's image carries no
// gotestsum: images/catalog/go/Dockerfile installs this repository's mise.toml
// tools and the base image installs no toolchain of its own, so relying on one
// would mean an image change, and a job image is the catalog's to rebuild.
//
// Usage:
//
//	gotestjunit --junitfile reports/tree.xml go test -json -timeout 15m ./...
//	gotestjunit --junitfile junit.xml --from test.json
//
// The second form runs nothing: it converts a stream already saved to a file,
// which is what CI has.
//
// The command runs with its stdout read as `go test -json` events and every
// line of test output written through unchanged, so the verify log holds what
// the tests printed. The one exception is the framing `-json` implies and a
// plain `go test` does not print -- `=== RUN`, `--- PASS`, `--- SKIP` and their
// indented subtest forms -- which is dropped: the verify log tail is 40 lines
// (logtail.DefaultLines) read to explain a failed run, and a frame per passing
// test would leave the failure itself outside it. A failing test's own
// `--- FAIL:` line is kept, exactly as a plain `go test` prints it.
//
// The exit status is the command's own, so `commands.test`'s exit code stays
// the test command's. The two ways this command fails on its own -- a report it
// could not write, and a command that printed no events at all (which is what a
// missing `-json` looks like, and would otherwise leave a green record holding
// zero tests) -- exit 1 in its place and say why on stderr. A command that failed
// before its first event still leaves a report: one [incomplete] case.
package main

import (
	"bufio"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

func main() {
	junitfile := flag.String("junitfile", "", "the JUnit XML report to write")
	from := flag.String("from", "", "a saved `go test -json` stream to convert, instead of running a command")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: gotestjunit --junitfile FILE (--from STREAM | <command> [args...])\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	args := flag.Args()
	if *junitfile == "" || (*from == "") == (len(args) == 0) {
		flag.Usage()
		os.Exit(2)
	}
	if *from != "" {
		if err := convert(*from, *junitfile); err != nil {
			fmt.Fprintf(os.Stderr, "gotestjunit: %v\n", err)
			os.Exit(1)
		}
		return
	}
	code, err := execute(*junitfile, args, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gotestjunit: %v\n", err)
	}
	os.Exit(code)
}

// convert writes the report of the saved stream at path. It echoes nothing and
// succeeds whatever the tests did: the run that saved the stream already did both.
func convert(path, junitfile string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	rep, err := read(f, io.Discard)
	if err != nil {
		return err
	}
	return rep.write(junitfile)
}

// execute runs args with its stdout read as `go test -json` events, echoes the
// test output to stdout, forwards the command's stderr to stderr, writes the
// JUnit report to junitfile and answers the command's exit code. The command's
// non-zero exit wins over a report that could not be written, so a failing test
// run is never reported as this tool's own failure.
func execute(junitfile string, args []string, stdout, stderr io.Writer) (int, error) {
	cmd := exec.Command(args[0], args[1:]...)
	childOut, err := cmd.StdoutPipe()
	if err != nil {
		return 1, err
	}
	childErr, err := cmd.StderrPipe()
	if err != nil {
		return 1, err
	}
	if err := cmd.Start(); err != nil {
		return 1, err
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		io.Copy(stderr, childErr)
	}()
	rep, readErr := read(childOut, stdout)
	wg.Wait()
	runErr := cmd.Wait()

	if readErr != nil {
		if runErr != nil {
			rep = newReport()
			rep.suite("command").running = true // verify.CommandIncomplete
			readErr = errors.Join(readErr, rep.write(junitfile))
		}
		return 1, readErr
	}
	if cmd.ProcessState.ExitCode() < 0 {
		rep.cut()
	}
	code := exitCode(runErr)
	if err := rep.write(junitfile); err != nil {
		if code != 0 {
			return code, err
		}
		return 1, err
	}
	return code, nil
}

// exitCode is what the command exited with: its own code, 1 for a signal that
// killed it (procgroup records a code of -1, which this tool cannot exit with),
// and 0 when it exited cleanly.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if code := ee.ExitCode(); code > 0 {
			return code
		}
		return 1
	}
	return 1
}

// event is one line of `go test -json`'s stream. Build failures carry
// ImportPath rather than Package, and a build-output line is the compiler's
// message for one (`go test -json` since Go 1.24 puts them in the stream).
// FailedBuild is on the package's own fail event and names the package that did
// not build; the `build-fail` action beside it carries ImportPath alone.
type event struct {
	Action      string  `json:"Action"`
	Package     string  `json:"Package"`
	ImportPath  string  `json:"ImportPath"`
	Test        string  `json:"Test"`
	Output      string  `json:"Output"`
	Elapsed     float64 `json:"Elapsed"`
	FailedBuild string  `json:"FailedBuild"`
}

// read consumes the command's stdout as `go test -json` events, echoes the test
// output to echo, and answers the report they describe. A line that is not an
// event is echoed as it came: it is output this tool does not know the shape of,
// and dropping it would hide it from the log.
func read(r io.Reader, echo io.Writer) (*report, error) {
	rep := newReport()
	br := bufio.NewReader(r)
	var events int
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			var ev event
			if json.Unmarshal([]byte(line), &ev) != nil {
				fmt.Fprint(echo, line)
			} else {
				events++
				rep.add(ev, echo)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("reading the command's output: %w", err)
		}
	}
	if events == 0 {
		return nil, errors.New("the command printed no `go test -json` events: run `go test -json`")
	}
	rep.finish()
	return rep, nil
}

// finish marks the tests the stream left running as failures. A test whose
// binary died partway -- a `-timeout` panic, a panic in a goroutine, os.Exit --
// reaches no pass, fail or skip, and no event after it names it: written as it
// stands, the report would carry it as a passing case, which is what a run
// whose tests hung would record, with the exit code as the only sign of the
// failure. gotestsum treats an unfinished test the same way. The stream can
// also end before the package's own fail event, when a verify timeout kills the
// command's process group mid-run, so this is the end of the stream rather than
// the package's outcome that decides.
func (r *report) finish() {
	for _, s := range r.suites {
		for _, c := range s.cases {
			if !c.done {
				c.failed = true
			}
		}
	}
}

// cut marks a package [incomplete] when a signal ended the command, whose stream
// can stop between two packages and look finished. It is the last one with a
// test, so that a whole test clears it.
func (r *report) cut() {
	var last *suite
	for _, s := range r.suites {
		if last == nil || len(s.cases) > 0 {
			last = s
		}
	}
	if last != nil {
		last.running, last.complete = true, false
	}
}

// report is the test result one run of the command described, keyed the way
// JUnit and internal/verify read it: one suite per package, one case per test.
type report struct {
	suites []*suite
	byName map[string]*suite
}

type suite struct {
	name        string
	cases       []*caseResult
	byName      map[string]*caseResult
	elapsed     float64
	failed      bool
	buildFailed bool
	// running is whether the stream has not reached the package's own outcome.
	running bool
	// complete is whether the test binary printed its bare PASS or FAIL line,
	// which it does only after its last test.
	complete bool
	// output is the end of what the package printed outside any test, held only
	// while it could still be the one account of a package that died.
	output []byte
}

// maxPackageOutput bounds the output kept for a package with no test result.
const maxPackageOutput = 64 << 10

type caseResult struct {
	name string
	// done is whether the test reached pass, fail or skip. A test whose binary
	// died partway -- a `-timeout` panic, a panic in a goroutine, os.Exit --
	// never does, and no event names it afterwards (report.finish).
	done    bool
	failed  bool
	skipped bool
	elapsed float64
	output  strings.Builder
}

func newReport() *report { return &report{byName: map[string]*suite{}} }

func (r *report) suite(name string) *suite {
	if s, ok := r.byName[name]; ok {
		return s
	}
	s := &suite{name: name, byName: map[string]*caseResult{}}
	r.byName[name] = s
	r.suites = append(r.suites, s)
	return s
}

func (s *suite) test(name string) *caseResult {
	if c, ok := s.byName[name]; ok {
		return c
	}
	c := &caseResult{name: name}
	s.byName[name] = c
	s.cases = append(s.cases, c)
	s.output = nil
	return c
}

// keep adds text the package printed outside any test. It trims at twice the
// limit rather than at each line, so a package that prints a lot is not copied
// over and over.
func (s *suite) keep(text string) {
	if len(s.cases) > 0 {
		return
	}
	s.output = append(s.output, lastOutput(text)...)
	if len(s.output) > 2*maxPackageOutput {
		s.output = []byte(lastOutput(string(s.output)))
	}
}

// lastOutput is the last maxPackageOutput bytes of text, less the rest of a
// character the cut fell inside.
func lastOutput(text string) string {
	if len(text) <= maxPackageOutput {
		return text
	}
	text = text[len(text)-maxPackageOutput:]
	for text != "" && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	return text
}

// keepOutput reports whether a line of the command's output is one a plain
// `go test` would have printed. The `=== RUN`, `--- PASS` and `--- SKIP` frames
// `-json` carries for every test are not: a failing test's own `--- FAIL:` line
// is, and so is every line of test output.
func keepOutput(text string) bool {
	trimmed := strings.TrimLeft(text, " \t")
	switch {
	case strings.HasPrefix(trimmed, "=== "):
		return false
	case strings.HasPrefix(trimmed, "--- "):
		return strings.HasPrefix(trimmed, "--- FAIL")
	}
	return true
}

// add folds one event into the report and echoes its output. One rule decides
// what text is kept, in the log and in a failed test's JUnit body alike: what a
// plain `go test` would have printed (keepOutput).
func (r *report) add(ev event, echo io.Writer) {
	name := ev.Package
	if name == "" {
		name = ev.ImportPath
	}
	kept := ""
	if ev.Output != "" && keepOutput(ev.Output) {
		kept = ev.Output
		fmt.Fprint(echo, kept)
	}
	if name == "" {
		return
	}
	s := r.suite(name)
	if ev.Package != "" {
		s.running = true
	}
	if ev.Test != "" {
		// A bare line before a test's event was the package's own print.
		s.complete = false
	} else if ev.Output == "PASS\n" || ev.Output == "FAIL\n" {
		s.complete = true
	}
	switch ev.Action {
	case "output":
		switch {
		case kept == "":
		case ev.Test != "":
			s.test(ev.Test).output.WriteString(kept)
		default:
			s.keep(kept)
		}
	case "run":
		if ev.Test != "" {
			s.test(ev.Test)
		}
	case "build-fail":
		s.buildFailed = true
	case "pass", "fail", "skip":
		if ev.Test == "" {
			s.running = false
			s.elapsed = ev.Elapsed
			s.failed = ev.Action == "fail"
			if ev.FailedBuild != "" {
				s.buildFailed = true
			}
			if !s.failed {
				s.output = nil
			}
			return
		}
		c := s.test(ev.Test)
		c.elapsed = ev.Elapsed
		c.failed = ev.Action == "fail"
		c.skipped = ev.Action == "skip"
		c.done = true
	}
}

// results is the suite's cases as the report writes them, which is what the
// stream described plus what a package's own failure implies. A package that
// failed with no failing case -- it never built, or its TestMain died before or
// after its tests -- gets one, so the failure is in the report rather than only in the
// exit code; the tests it left running are failed already (finish). A package
// that died carries the end of its own output, the only account of why; one that
// never built carries none, so a compile error is not read as a test's failure.
// A package with a failing test, or cut while it ran, whose binary ended early
// gets an [incomplete] case beside its tests, because the ones after that point
// never started.
func (s *suite) results() []*caseResult {
	failing := slices.ContainsFunc(s.cases, func(c *caseResult) bool { return c.failed })
	if !s.complete && !s.buildFailed && (s.running || s.failed && failing) {
		c := &caseResult{name: "[incomplete]", failed: true}
		c.output.WriteString("the test binary ended early: some tests may not have started\n")
		return append(slices.Clip(s.cases), c)
	}
	if !s.failed || failing {
		return s.cases
	}
	c := &caseResult{name: "[no test results]", failed: true}
	if s.buildFailed {
		c.name = "[build failed]"
	} else {
		c.output.WriteString(lastOutput(string(s.output)))
	}
	return append(slices.Clip(s.cases), c)
}

// write stores the report as JUnit XML at path, creating its directory.
func (r *report) write(path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("creating %s: %w", dir, err)
		}
	}
	doc := xmlTestsuites{}
	for _, s := range r.suites {
		cases := s.results()
		if len(cases) == 0 {
			continue
		}
		xs := xmlSuite{Name: s.name, Tests: len(cases), Time: seconds(s.elapsed)}
		for _, c := range cases {
			xc := xmlCase{Classname: s.name, Name: c.name, Time: seconds(c.elapsed)}
			switch {
			case c.failed:
				xs.Failures++
				xc.Failure = &xmlFailure{Body: c.output.String()}
			case c.skipped:
				xs.Skipped++
				xc.Skipped = &struct{}{}
			}
			xs.Cases = append(xs.Cases, xc)
		}
		doc.Suites = append(doc.Suites, xs)
	}
	body, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding the JUnit report: %w", err)
	}
	if err := os.WriteFile(path, append([]byte(xml.Header), append(body, '\n')...), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

func seconds(d float64) string { return strconv.FormatFloat(d, 'f', 3, 64) }

type xmlTestsuites struct {
	XMLName xml.Name   `xml:"testsuites"`
	Suites  []xmlSuite `xml:"testsuite"`
}

type xmlSuite struct {
	Name     string    `xml:"name,attr"`
	Tests    int       `xml:"tests,attr"`
	Failures int       `xml:"failures,attr"`
	Errors   int       `xml:"errors,attr"`
	Skipped  int       `xml:"skipped,attr"`
	Time     string    `xml:"time,attr"`
	Cases    []xmlCase `xml:"testcase"`
}

type xmlCase struct {
	Classname string      `xml:"classname,attr"`
	Name      string      `xml:"name,attr"`
	Time      string      `xml:"time,attr"`
	Failure   *xmlFailure `xml:"failure,omitempty"`
	Skipped   *struct{}   `xml:"skipped,omitempty"`
}

// xmlFailure carries the failed test's own output, or that of a package that
// died with no test, as the element's text. encoding/xml escapes it and replaces
// what XML cannot hold.
type xmlFailure struct {
	Body string `xml:",chardata"`
}
