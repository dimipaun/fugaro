package verify

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseJUnitSuites(t *testing.T) {
	xml := `<?xml version="1.0"?>
<testsuites>
  <testsuite name="a">
    <testcase classname="pkg.A" name="ok"/>
    <testcase classname="pkg.A" name="bad"><failure message="x"/></testcase>
    <testcase classname="pkg.A" name="err"><error message="y"/></testcase>
    <testsuite name="nested">
      <testcase classname="pkg.B" name="skip"><skipped/></testcase>
    </testsuite>
  </testsuite>
</testsuites>`
	cases, err := ParseJUnit(strings.NewReader(xml))
	if err != nil {
		t.Fatal(err)
	}
	want := []TestCase{
		{ID: "pkg.A.ok"},
		{ID: "pkg.A.bad", Failed: true},
		{ID: "pkg.A.err", Failed: true},
		{ID: "pkg.B.skip", Skipped: true},
	}
	if len(cases) != len(want) {
		t.Fatalf("got %d cases: %+v", len(cases), cases)
	}
	for i := range want {
		if cases[i] != want[i] {
			t.Errorf("case %d = %+v, want %+v", i, cases[i], want[i])
		}
	}
}

func TestParseJUnitSingleSuiteNoClassname(t *testing.T) {
	cases, err := ParseJUnit(strings.NewReader(`<testsuite><testcase name="renders"/></testsuite>`))
	if err != nil || len(cases) != 1 || cases[0].ID != "renders" {
		t.Fatalf("cases=%+v err=%v", cases, err)
	}
}

func TestParseJUnitMalformed(t *testing.T) {
	if _, err := ParseJUnit(strings.NewReader("<testsuite><testcase")); err == nil {
		t.Fatal("want an error for malformed XML")
	}
}

func TestParseJUnitTimeAndFile(t *testing.T) {
	cases, err := ParseJUnit(strings.NewReader(`<testsuite>
  <testcase name="timed" time="1.5" file="a/b_test.py"/>
  <testcase name="bare"/>
  <testcase name="junk" time="soon"/>
  <testcase name="negative" time="-1"/>
  <testcase name="inf" time="Inf"/>
  <testcase name="huge" time="1e30"/>
  <testcase name="nan" time="NaN"/>
</testsuite>`))
	if err != nil {
		t.Fatal(err)
	}
	want := []TestCase{
		{ID: "timed", Duration: 1500 * time.Millisecond, File: "a/b_test.py"},
		{ID: "bare"},
		{ID: "junk"},
		{ID: "negative"},
		{ID: "inf"},
		{ID: "huge"},
		{ID: "nan"},
	}
	if !slices.Equal(cases, want) {
		t.Fatalf("cases = %+v, want %+v", cases, want)
	}
}
