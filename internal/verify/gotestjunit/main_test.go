package main

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/verify"
)

// stream is a `go test -json` stream as the go tool writes one: a package that
// passes, skips and fails, a package that failed to build, a package with no
// test files, and a package whose test binary died partway -- its `-timeout`
// panicked, so TestHang has a `run` event and no outcome at all and the package
// carries the failure. It is the shape internal/verify's reader has to end up
// seeing.
const stream = `{"Time":"2026-11-17T05:22:09.454Z","Action":"start","Package":"probe/a"}
{"Time":"2026-11-17T05:22:09.455Z","Action":"start","Package":"probe/b"}
{"ImportPath":"probe/b","Action":"build-output","Output":"# probe/b\n"}
{"ImportPath":"probe/b","Action":"build-output","Output":"b/b.go:3:23: undefined: undefinedThing\n"}
{"ImportPath":"probe/b","Action":"build-fail"}
{"Time":"2026-11-17T05:22:09.455Z","Action":"output","Package":"probe/b","Output":"FAIL\tprobe/b [build failed]\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.455Z","Action":"fail","Package":"probe/b","Elapsed":0,"FailedBuild":"probe/b"}
{"Time":"2026-11-17T05:22:09.455Z","Action":"start","Package":"probe/c"}
{"Time":"2026-11-17T05:22:09.455Z","Action":"output","Package":"probe/c","Output":"?   \tprobe/c\t[no test files]\n"}
{"Time":"2026-11-17T05:22:09.455Z","Action":"skip","Package":"probe/c","Elapsed":0}
{"Time":"2026-11-17T05:22:09.456Z","Action":"start","Package":"probe/d"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"run","Package":"probe/d","Test":"TestHang"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/d","Test":"TestHang","Output":"=== RUN   TestHang\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/d","Test":"TestHang","Output":"    d_test.go:5: waiting\n","OutputType":"error"}
{"Time":"2026-11-17T05:22:12.460Z","Action":"output","Package":"probe/d","Output":"panic: test timed out after 3s\n\trunning tests:\n\t\tTestHang (3s)\n","OutputType":"error"}
{"Time":"2026-11-17T05:22:12.460Z","Action":"output","Package":"probe/d","Output":"FAIL\tprobe/d\t3.005s\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:12.460Z","Action":"fail","Package":"probe/d","Elapsed":3.005}
{"Time":"2026-11-17T05:22:09.457Z","Action":"run","Package":"probe/a","Test":"TestPass"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Test":"TestPass","Output":"=== RUN   TestPass\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Test":"TestPass","Output":"--- PASS: TestPass (0.00s)\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"pass","Package":"probe/a","Test":"TestPass","Elapsed":0}
{"Time":"2026-11-17T05:22:09.457Z","Action":"run","Package":"probe/a","Test":"TestSkip"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Test":"TestSkip","Output":"=== RUN   TestSkip\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Test":"TestSkip","Output":"    a_test.go:6: nope\n"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Test":"TestSkip","Output":"--- SKIP: TestSkip (0.00s)\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"skip","Package":"probe/a","Test":"TestSkip","Elapsed":0}
{"Time":"2026-11-17T05:22:09.457Z","Action":"run","Package":"probe/a","Test":"TestFail"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Test":"TestFail","Output":"=== RUN   TestFail\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Test":"TestFail","Output":"    a_test.go:7: boom\n","OutputType":"error"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Test":"TestFail","Output":"--- FAIL: TestFail (0.00s)\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"fail","Package":"probe/a","Test":"TestFail","Elapsed":0}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Output":"FAIL\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/a","Output":"FAIL\tprobe/a\t0.002s\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"fail","Package":"probe/a","Elapsed":0.003}
`

// TestReportReadsTheStream: the report internal/verify reads back holds the
// tests the stream described, with their outcomes and their package, whichever
// order the packages arrived in -- and, where a package's own failure left a
// test without an outcome, the failure that failure implies: TestHang's binary
// died partway, so nothing else in the stream says it failed, and probe/b never
// built, so it has no test to name at all.
func TestReportReadsTheStream(t *testing.T) {
	var echoed strings.Builder
	rep, err := read(strings.NewReader(stream), &echoed)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "reports", "tree.xml")
	if err := rep.write(path); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cases, err := verify.ParseJUnit(f)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range cases {
		state := "passed"
		switch {
		case c.Failed:
			state = "failed"
		case c.Skipped:
			state = "skipped"
		}
		got[c.ID] = state
	}
	want := map[string]string{
		"probe/a.TestPass":       "passed",
		"probe/a.TestSkip":       "skipped",
		"probe/a.TestFail":       "failed",
		"probe/b.[build failed]": "failed",
		"probe/d.TestHang":       "failed",
		"probe/d.[incomplete]":   "failed",
	}
	if len(got) != len(want) {
		t.Fatalf("report holds %v, want %v", got, want)
	}
	for id, state := range want {
		if got[id] != state {
			t.Errorf("%s is %q in the report, want %q (report: %v)", id, got[id], state, got)
		}
	}
}

// TestReportFailsATestTheStreamLeftRunning: a test that reaches `run` and no
// pass, fail or skip was running when the test binary died -- a `-timeout`
// panic, a panic in a goroutine, os.Exit -- and the testing package prints no
// `--- FAIL:` line for it. Written as it stands the report would carry it as a
// passing case, so the run would record a failure with no test named and
// `commands.rerun_failed` would have nothing to rerun; gotestsum fails an
// unfinished test for the same reason. Both ways the stream can end are here:
// with the package's own fail event, and -- a verify timeout killing the
// command's process group -- with nothing after the test at all.
func TestReportFailsATestTheStreamLeftRunning(t *testing.T) {
	const running = `{"Time":"2026-11-17T05:22:09.457Z","Action":"run","Package":"probe/hang","Test":"TestHang"}
{"Time":"2026-11-17T05:22:09.457Z","Action":"output","Package":"probe/hang","Test":"TestHang","Output":"    hang_test.go:9: waiting\n","OutputType":"error"}
`
	for _, tc := range []struct {
		what   string
		stream string
	}{
		{
			"the package's own fail event",
			running + `{"Time":"2026-11-17T05:22:12.460Z","Action":"output","Package":"probe/hang","Output":"FAIL\tprobe/hang\t3.005s\n","OutputType":"frame"}
{"Time":"2026-11-17T05:22:12.460Z","Action":"fail","Package":"probe/hang","Elapsed":3.005}
`,
		},
		{
			"a stream that ends with the test still running",
			running,
		},
	} {
		t.Run(tc.what, func(t *testing.T) {
			var echoed strings.Builder
			rep, err := read(strings.NewReader(tc.stream), &echoed)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "reports", "tree.xml")
			if err := rep.write(path); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			cases, err := verify.ParseJUnit(f)
			if err != nil {
				t.Fatal(err)
			}
			if len(cases) != 2 || cases[0].ID != "probe/hang.TestHang" || cases[1].ID != "probe/hang.[incomplete]" {
				t.Fatalf("report holds %+v, want probe/hang.TestHang and the package's [incomplete]", cases)
			}
			if !cases[0].Failed {
				t.Errorf("TestHang is not failed in the report: %+v", cases[0])
			}
			// The output collected while it ran is the failure's body: it is
			// all a reader has to say why the test was still running.
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(body), "hang_test.go:9: waiting") {
				t.Errorf("the failure body lacks the output the test printed:\n%s", body)
			}
		})
	}
}

// TestEchoKeepsWhatPlainGoTestPrints: the log tail is 40 lines read to explain a
// failed run, so the frames `-json` carries for every test are dropped and the
// lines a plain `go test` prints are kept.
func TestEchoKeepsWhatPlainGoTestPrints(t *testing.T) {
	var echoed strings.Builder
	if _, err := read(strings.NewReader(stream), &echoed); err != nil {
		t.Fatal(err)
	}
	out := echoed.String()
	for _, keep := range []string{
		"FAIL\tprobe/b [build failed]\n",
		"b/b.go:3:23: undefined: undefinedThing\n",
		"    a_test.go:7: boom\n",
		"--- FAIL: TestFail (0.00s)\n",
		"panic: test timed out after 3s\n",
		"FAIL\tprobe/d\t3.005s\n",
		"FAIL\tprobe/a\t0.002s\n",
	} {
		if !strings.Contains(out, keep) {
			t.Errorf("the log lacks %q; it is:\n%s", keep, out)
		}
	}
	for _, drop := range []string{"=== RUN", "--- PASS:", "--- SKIP:"} {
		if strings.Contains(out, drop) {
			t.Errorf("the log carries %q, which a plain `go test` does not print:\n%s", drop, out)
		}
	}
}

// TestReadRefusesAStreamOfNothing: a command that printed no events is a
// missing `-json`, not a run of zero tests -- recording it as one would leave a
// green verify whose record carries nothing, which is the fault the workflow
// wraps these calls to fix.
func TestReadRefusesAStreamOfNothing(t *testing.T) {
	var echoed strings.Builder
	_, err := read(strings.NewReader("ok  	probe/a	0.002s\n"), &echoed)
	if err == nil || !strings.Contains(err.Error(), "-json") {
		t.Fatalf("err = %v, want a refusal naming -json", err)
	}
	if !strings.Contains(echoed.String(), "ok  \tprobe/a") {
		t.Errorf("the line the command printed was not echoed: %q", echoed.String())
	}
}

// TestExecuteAnswersTheCommandsExitCode: `commands.test`'s exit code is the test
// command's (fugaro.yaml), so the wrapper has to give the child's back -- for a
// failing run and for a passing one -- and still write the report either way.
func TestExecuteAnswersTheCommandsExitCode(t *testing.T) {
	fixture := writeFixture(t)
	for _, tc := range []struct {
		name string
		code int
	}{
		{"a failing command", 3},
		{"a passing command", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "reports", "tree.xml")
			var stdout, stderr strings.Builder
			code, err := execute(path, []string{"sh", "-c", "cat " + fixture + "; exit " + strconv.Itoa(tc.code)}, &stdout, &stderr)
			if err != nil {
				t.Fatal(err)
			}
			if code != tc.code {
				t.Errorf("code = %d, want %d (stderr %q)", code, tc.code, stderr.String())
			}
			if _, err := os.Stat(path); err != nil {
				t.Errorf("no report at %s: %v", path, err)
			}
		})
	}
}

// TestExecuteReportsACommandThatWasKilled: between two packages the stream looks
// finished, so the signal alone says the rest never started.
func TestExecuteReportsACommandThatWasKilled(t *testing.T) {
	stream := `{"Action":"run","Package":"p","Test":"TestA"}
{"Action":"fail","Package":"p","Test":"TestA"}
{"Action":"output","Package":"p","Output":"FAIL\n"}
{"Action":"fail","Package":"p"}
{"Action":"skip","Package":"none"}
`
	fixture := filepath.Join(t.TempDir(), "stream.json")
	if err := os.WriteFile(fixture, []byte(stream), 0o644); err != nil {
		t.Fatal(err)
	}
	for end, want := range map[string][]string{"exit 1": {"p.TestA"}, "kill -9 $$": {"p.TestA", "p.[incomplete]"}} {
		path := filepath.Join(t.TempDir(), "tree.xml")
		code, err := execute(path, []string{"sh", "-c", "cat " + fixture + "; " + end}, io.Discard, io.Discard)
		if err != nil || code != 1 {
			t.Fatalf("%s: code %d, %v", end, code, err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		cases, err := verify.ParseJUnit(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		var failed []string
		for _, c := range cases {
			if c.Failed {
				failed = append(failed, c.ID)
			}
		}
		if !slices.Equal(failed, want) {
			t.Errorf("%s: failed = %v, want %v", end, failed, want)
		}
	}
}

// TestExecuteReportsACommandWithNoEvent: it ended before it named a package, so
// the case stands for the command.
func TestExecuteReportsACommandWithNoEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tree.xml")
	if code, err := execute(path, []string{"sh", "-c", "exit 2"}, io.Discard, io.Discard); err == nil || code != 1 {
		t.Fatalf("code %d, %v", code, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cases, err := verify.ParseJUnit(f)
	if err != nil || len(cases) != 1 || cases[0].ID != verify.CommandIncomplete || !cases[0].Failed {
		t.Fatalf("cases = %+v, %v", cases, err)
	}
}

// TestExecuteFailsWhenItCannotWriteTheReport: a report that could not be written
// would leave the record with no counts at all, so the wrapper says so and exits
// non-zero even though the tests passed.
func TestExecuteFailsWhenItCannotWriteTheReport(t *testing.T) {
	fixture := writeFixture(t)
	blocked := filepath.Join(t.TempDir(), "reports")
	if err := os.WriteFile(blocked, []byte("not a directory\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	code, err := execute(filepath.Join(blocked, "tree.xml"),
		[]string{"sh", "-c", "cat " + fixture + "; exit 0"}, &stdout, &stderr)
	if err == nil {
		t.Fatal("want an error for a report that could not be written")
	}
	if code == 0 {
		t.Errorf("code = %d, want non-zero", code)
	}
}

// writeFixture stores the stream where a wrapped command can print it back, and
// answers its path.
func writeFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stream.json")
	if err := os.WriteFile(path, []byte(stream), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestConvertStream: CI saves the stream to a file and converts it afterwards,
// so the report must come out of the file alone, failures included.
func TestConvertStream(t *testing.T) {
	dir := t.TempDir()
	saved, out := filepath.Join(dir, "test.json"), filepath.Join(dir, "junit.xml")
	if err := os.WriteFile(saved, []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := convert(saved, out); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cases, err := verify.ParseJUnit(f)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range cases {
		names = append(names, c.ID)
	}
	got := strings.Join(names, " ")
	for _, want := range []string{"TestPass", "TestFail", "TestHang", "[build failed]"} {
		if !strings.Contains(got, want) {
			t.Errorf("the report holds %s, without %s", got, want)
		}
	}
	if err := convert(filepath.Join(dir, "absent.json"), out); err == nil {
		t.Error("a stream that is not there converted")
	}
}

// TestReportNamesAPackageThatEndedEarly: a test binary that ran to its end
// prints a bare PASS or FAIL after its last test, and a package without that
// line gets an [incomplete] case beside its tests.
func TestReportNamesAPackageThatEndedEarly(t *testing.T) {
	const (
		start    = `{"Action":"start","Package":"p"}` + "\n"
		passA    = `{"Action":"run","Package":"p","Test":"TestA"}` + "\n" + `{"Action":"pass","Package":"p","Test":"TestA"}` + "\n"
		failB    = `{"Action":"run","Package":"p","Test":"TestB"}` + "\n" + `{"Action":"fail","Package":"p","Test":"TestB"}` + "\n"
		bareFail = `{"Action":"output","Package":"p","Output":"FAIL\n","OutputType":"frame"}` + "\n"
		barePass = `{"Action":"output","Package":"p","Output":"PASS\n","OutputType":"frame"}` + "\n"
		summary  = `{"Action":"output","Package":"p","Output":"FAIL\tp\t0.1s\n","OutputType":"frame"}` + "\n"
		fail     = `{"Action":"fail","Package":"p"}` + "\n"
	)
	text := func(test, out string) string {
		line, err := json.Marshal(event{Action: "output", Package: "p", Test: test, Output: out})
		if err != nil {
			t.Fatal(err)
		}
		return string(line) + "\n"
	}
	for _, tc := range []struct{ what, stream, want string }{
		{"a test failed", start + passA + failB + bareFail + summary + fail, "TestA TestB"},
		{"a test panicked", start + passA + failB + summary + fail, "TestA TestB [incomplete]"},
		{"the binary exited between tests", start + passA + summary + fail, "TestA [no test results]"},
		{"a test printed both words", start + failB + text("TestB", "FAIL\n") + text("TestB", "PASS\n") + summary + fail, "TestB [incomplete]"},
		{"the package printed the word before its tests", start + text("", "FAIL\n") + failB + summary + fail, "TestB [incomplete]"},
		{"the package printed the word with no newline", start + failB + text("", "FAIL") + summary + fail, "TestB [incomplete]"},
		{"TestMain printed with no newline around the tests", start + text("", "setup") + failB + bareFail + text("", "bye\n") + summary + fail, "TestB"},
		{"TestMain failed after the tests passed", start + passA + barePass + summary + fail, "TestA [no test results]"},
		{"the package passed", start + passA + `{"Action":"pass","Package":"p"}` + "\n", "TestA"},
		{"no test files", start + text("", "?   \tp\t[no test files]\n") + `{"Action":"skip","Package":"p"}` + "\n", ""},
		{"no test ran", start + summary + fail, "[no test results]"},
		{"the build failed", start + `{"Action":"fail","Package":"p","FailedBuild":"p"}` + "\n", "[build failed]"},
		{"the build failed, cut", start + `{"ImportPath":"p","Action":"build-fail"}` + "\n", ""},
		{"a build of the package, cut", `{"ImportPath":"p [p.test]","Action":"build-output","Output":"# p\n"}` + "\n", ""},
		{"cut after a test", start + passA, "TestA [incomplete]"},
		{"cut inside an event", start + passA + `{"Action":"output","Package":"p","Outp`, "TestA [incomplete]"},
		{"cut before any test", start, "[incomplete]"},
		{"cut after the last test", start + failB + bareFail, "TestB"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			rep, err := read(strings.NewReader(tc.stream), &strings.Builder{})
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, s := range rep.suites {
				for _, c := range s.results() {
					names = append(names, c.name)
					if strings.HasPrefix(c.name, "[") && !c.failed {
						t.Errorf("%s is not failed", c.name)
					}
				}
			}
			if got := strings.Join(names, " "); got != tc.want {
				t.Errorf("the report holds %q, want %q", got, tc.want)
			}
		})
	}
}

// packageOutput is the `go test -json` line for text a package printed outside
// any test, as a TestMain does.
func packageOutput(t *testing.T, text string) string {
	t.Helper()
	line, err := json.Marshal(event{Action: "output", Package: "probe/dead", Output: text})
	if err != nil {
		t.Fatal(err)
	}
	return string(line) + "\n"
}

const packageFailed = `{"Action":"fail","Package":"probe/dead","Elapsed":0.01}` + "\n"

// onlyFailure converts the stream and answers the name and the failure body of
// the one case its report holds.
func onlyFailure(t *testing.T, stream string) (name, body string) {
	t.Helper()
	var echoed strings.Builder
	rep, err := read(strings.NewReader(stream), &echoed)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "junit.xml")
	if err := rep.write(path); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc xmlTestsuites
	if err := xml.Unmarshal(written, &doc); err != nil {
		t.Fatalf("the report is not valid XML: %v", err)
	}
	if len(doc.Suites) != 1 || len(doc.Suites[0].Cases) != 1 || doc.Suites[0].Cases[0].Failure == nil {
		t.Fatalf("the report holds %+v, want one failed case", doc.Suites)
	}
	c := doc.Suites[0].Cases[0]
	return c.Name, c.Failure.Body
}

// TestNoTestResultsKeepsThePackageOutput: a TestMain that prints and exits
// leaves no test to carry the reason, so the package's own output does, with
// what XML cannot hold replaced.
func TestNoTestResultsKeepsThePackageOutput(t *testing.T) {
	name, body := onlyFailure(t, packageOutput(t, "no <database> & no \x1b[31mtests\x00\n")+
		`{"Action":"output","Package":"probe/dead","Output":"raw `+"\xff"+` byte\n"}`+"\n"+
		packageOutput(t, "FAIL\tprobe/dead\t0.010s\n")+packageFailed)
	if name != "[no test results]" {
		t.Errorf("the case is %q, want [no test results]", name)
	}
	want := "no <database> & no \uFFFD[31mtests\uFFFD\nraw \uFFFD byte\nFAIL\tprobe/dead\t0.010s\n"
	if body != want {
		t.Errorf("the failure body is %q, want %q", body, want)
	}
}

// TestNoTestResultsBodyIsBounded: the body is the end of the output, cut on a
// whole character, and no more than a few times the limit is held while the
// package prints, nor anything once its output cannot be needed.
func TestNoTestResultsBodyIsBounded(t *testing.T) {
	line := strings.Repeat("é", 500) + "\n"
	full := strings.Repeat(line, 1000) + "x"
	for _, tc := range []struct{ what, stream string }{
		{"many lines", strings.Repeat(packageOutput(t, line), 1000) + packageOutput(t, "x")},
		{"one long line", packageOutput(t, full)},
	} {
		t.Run(tc.what, func(t *testing.T) {
			_, body := onlyFailure(t, tc.stream+packageFailed)
			if len(body) > maxPackageOutput || len(body) < maxPackageOutput-utf8.UTFMax {
				t.Errorf("the body is %d bytes, want the last %d", len(body), maxPackageOutput)
			}
			if !strings.HasSuffix(full, body) || strings.ContainsRune(body, utf8.RuneError) {
				t.Error("the body is not the end of the output, cut on a whole character")
			}
		})
	}

	rep := newReport()
	s := rep.suite("probe/dead")
	var echoed strings.Builder
	for range 1000 {
		rep.add(event{Action: "output", Package: "probe/dead", Output: line}, &echoed)
		if cap(s.output) > 4*maxPackageOutput {
			t.Fatalf("the package holds %d bytes while it prints", cap(s.output))
		}
	}
	rep.add(event{Action: "run", Package: "probe/dead", Test: "TestA"}, &echoed)
	rep.add(event{Action: "output", Package: "probe/dead", Output: line}, &echoed)
	if s.output != nil {
		t.Error("a package with a test still holds its own output")
	}
	rep.add(event{Action: "output", Package: "probe/quiet", Output: line}, &echoed)
	rep.add(event{Action: "pass", Package: "probe/quiet"}, &echoed)
	if rep.suite("probe/quiet").output != nil {
		t.Error("a package that passed still holds its output")
	}
}

// TestBuildFailedBodyStaysEmpty: a compile error is not a package that died, so
// its text must not be read as a test failure's.
func TestBuildFailedBodyStaysEmpty(t *testing.T) {
	name, body := onlyFailure(t, packageOutput(t, "FAIL\tprobe/dead [build failed]\n")+
		`{"Action":"fail","Package":"probe/dead","Elapsed":0,"FailedBuild":"probe/dead"}`+"\n")
	if name != "[build failed]" || body != "" {
		t.Errorf("the case is %q with the body %q, want [build failed] and none", name, body)
	}
}

// TestPackageFailingAfterItsTestsPassIsReported: a TestMain that exits non-zero
// after every test passed leaves no failing case, so the package gets one.
func TestPackageFailingAfterItsTestsPassIsReported(t *testing.T) {
	rep, err := read(strings.NewReader(`{"Action":"run","Package":"probe/dead","Test":"TestA"}`+"\n"+
		`{"Action":"pass","Package":"probe/dead","Test":"TestA"}`+"\n"+packageFailed), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	got := rep.suites[0].results()
	if len(got) != 2 || got[0].failed || got[1].name != "[no test results]" || !got[1].failed {
		t.Fatalf("cases = %+v", got)
	}
}
