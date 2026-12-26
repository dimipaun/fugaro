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
	// NoDocker is whether a failure's text says Docker could not be reached.
	NoDocker bool `json:"-"`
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
	Time    string        `xml:"time,attr"`
	Failure *junitFailure `xml:"failure"`
	Error   *junitFailure `xml:"error"`
	Skipped *struct{}     `xml:"skipped"`
}

// junitFailure matches a failure's text while it is decoded and keeps none
// of it: a report can be large.
type junitFailure struct{ noDocker bool }

// UnmarshalXML is called once per element: a case with several failures reaches
// the same value each time, so a match is only ever added.
func (f *junitFailure) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	var message, body dockerMatcher
	for _, a := range start.Attr {
		if a.Name.Local == "message" {
			_, _ = message.Write([]byte(a.Value))
		}
	}
	for depth := 1; depth > 0; {
		tok, err := d.Token()
		if err != nil {
			return err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			_, _ = body.Write(t)
		}
	}
	f.noDocker = f.noDocker || message.found.Load() || body.found.Load()
	return nil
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
				Duration: seconds(c.Time), File: c.File,
				NoDocker: c.Failure != nil && c.Failure.noDocker || c.Error != nil && c.Error.noDocker})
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
