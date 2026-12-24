package verify

import (
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"
)

// TestCase is one test result from a JUnit report.
type TestCase struct {
	ID      string
	Failed  bool
	Skipped bool
	// Duration and File are zero when the report has no usable value.
	Duration time.Duration
	// File is as the reporter wrote it: untrusted, not necessarily in the checkout.
	File string
}

type junitSuite struct {
	Suites []junitSuite `xml:"testsuite"`
	Cases  []junitCase  `xml:"testcase"`
}

type junitCase struct {
	Classname string `xml:"classname,attr"`
	Name      string `xml:"name,attr"`
	File      string `xml:"file,attr"`
	// A string, so that a bad value does not fail the whole report.
	Time    string    `xml:"time,attr"`
	Failure *struct{} `xml:"failure"`
	Error   *struct{} `xml:"error"`
	Skipped *struct{} `xml:"skipped"`
}

// ParseJUnit reads a JUnit XML report whose root is <testsuites> or <testsuite>.
func ParseJUnit(r io.Reader) ([]TestCase, error) {
	var root junitSuite
	if err := xml.NewDecoder(r).Decode(&root); err != nil {
		return nil, fmt.Errorf("parsing JUnit XML: %w", err)
	}
	var out []TestCase
	var walk func(junitSuite)
	walk = func(s junitSuite) {
		for _, c := range s.Cases {
			id := c.Name
			if c.Classname != "" {
				id = c.Classname + "." + c.Name
			}
			out = append(out, TestCase{ID: id, Failed: c.Failure != nil || c.Error != nil, Skipped: c.Skipped != nil,
				Duration: seconds(c.Time), File: c.File})
		}
		for _, sub := range s.Suites {
			walk(sub)
		}
	}
	walk(root)
	return out, nil
}

func seconds(v string) time.Duration {
	f, err := strconv.ParseFloat(v, 64)
	// NaN fails both comparisons; the upper bound keeps the conversion from overflowing.
	if err != nil || !(f > 0 && f < float64(math.MaxInt64/time.Second)) {
		return 0
	}
	return time.Duration(f * float64(time.Second))
}
