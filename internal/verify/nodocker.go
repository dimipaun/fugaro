package verify

import (
	"bytes"
	"sync/atomic"
)

// dockerSignatures are the tools' own words, in lower case, for a Docker
// daemon they could not reach.
var dockerSignatures = [][]byte{
	// testcontainers-java
	[]byte("could not find a valid docker environment"),
	[]byte("previous attempts to find a docker environment failed"),
	// testcontainers-node
	[]byte("could not find a working container runtime strategy"),
	// testcontainers-go
	[]byte("rootless docker not found"),
	// docker-py
	[]byte("error while fetching server api version"),
	// testcontainers-dotnet
	[]byte("docker is either not running or misconfigured"),
	// the Docker client, then its newer wording
	[]byte("cannot connect to the docker daemon"),
	[]byte("failed to connect to the docker api"),
}

// dockerMatcher looks for a signature in what is written to it and keeps none
// of it but a tail shorter than the longest signature.
type dockerMatcher struct {
	tail []byte
	// Atomic: procgroup.Run can return while a copy still writes here.
	found atomic.Bool
}

func (m *dockerMatcher) Write(p []byte) (int, error) {
	if m.found.Load() {
		return len(p), nil
	}
	text := append(m.tail, bytes.ToLower(p)...)
	keep := 0
	for _, s := range dockerSignatures {
		if bytes.Contains(text, s) {
			m.found.Store(true)
			m.tail = nil
			return len(p), nil
		}
		keep = max(keep, len(s)-1)
	}
	m.tail = bytes.Clone(text[max(0, len(text)-keep):])
	return len(p), nil
}

// missingDocker is one command's answer for Record.NoDocker. A failed test is
// judged by its own text alone, and the output counts only when the command
// wrote no test result: a skipped test prints the same words. A timed-out
// command's output never counts, as its failure is the timeout.
func missingDocker(code int, timedOut bool, cases []TestCase, stdout, stderr *dockerMatcher) *string {
	for _, c := range cases {
		if c.Failed && c.NoDocker {
			return &c.ID
		}
	}
	if len(cases) > 0 || timedOut || code == 0 || !(stdout.found.Load() || stderr.found.Load()) {
		return nil
	}
	return new(string)
}
