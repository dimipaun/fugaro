package cli

//fugaro:labels creds

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoClientReadsTheReadConsumerAnswer holds the precondition for the
// service dropping the read consumer (G22a): once its route and wire code go,
// a client that still matches the code would turn every outage into a wrong
// "set a read consumer" line. Any client source naming the code, or a sentinel
// or line built on it, fails here.
func TestNoClientReadsTheReadConsumerAnswer(t *testing.T) {
	banned := []string{"no_read_consumer", "NoReadConsumer", "noReadConsumer"}
	for _, dir := range []string{"../creds", "."} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range banned {
				if strings.Contains(string(data), b) {
					t.Errorf("%s names %q: no client may read the read consumer's answer", f, b)
				}
			}
		}
	}
}
