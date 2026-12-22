package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func capFile(n int) string {
	head := "version: 2\n# "
	return head + strings.Repeat("x", n-len(head)-1) + "\n"
}

func TestFugaroYAMLCapReadFile(t *testing.T) {
	if MaxFugaroYAML != 262144 {
		t.Fatalf("the cap is %d, the owner decided 262144", MaxFugaroYAML)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "fugaro.yaml")
	if err := os.WriteFile(p, []byte(capFile(MaxFugaroYAML)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFugaroYAML(p); err != nil {
		t.Fatalf("a file at the cap: %v", err)
	}
	if err := os.WriteFile(p, []byte(capFile(MaxFugaroYAML+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFugaroYAML(p); !errors.Is(err, ErrFugaroYAMLTooLarge) {
		t.Fatalf("a file over the cap: %v", err)
	}
	if len(ErrFugaroYAMLTooLarge.Error()) > 140 {
		t.Fatal("the refusal is longer than 140 characters")
	}
}

func TestFugaroYAMLCapParse(t *testing.T) {
	has := func(ps []Problem) bool {
		for _, p := range ps {
			if p.Message == ErrFugaroYAMLTooLarge.Error() {
				return true
			}
		}
		return false
	}
	if _, ps := Parse([]byte(capFile(MaxFugaroYAML))); has(ps) {
		t.Fatal("a file at the cap was refused for its size")
	}
	if _, ps := Parse([]byte(capFile(MaxFugaroYAML + 1))); !has(ps) {
		t.Fatalf("a file over the cap was not refused: %v", ps)
	}
	if _, _, ps := Resolve([]byte(capFile(MaxFugaroYAML+1)), nil); !has(ps) {
		t.Fatal("Resolve did not refuse a file over the cap")
	}
}
