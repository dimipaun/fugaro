package cli

//fugaro:labels catalog

import "testing"

func TestCatalogBuildSourceLine(t *testing.T) {
	s := catalogBuildSource{Entry: "go", Repo: "acme/app", Branch: "main", Commit: "0123456789abcdef", Why: catalogWhyBranchHead}
	want := "go: building acme/app@main at 0123456 (branch head)"
	if got := s.Line(); got != want {
		t.Fatalf("Line() = %q, want %q", got, want)
	}
	s.Why = catalogWhyCheckoutHead
	if got, want := s.Line(), "go: building acme/app@main at 0123456 (checkout HEAD)"; got != want {
		t.Fatalf("Line() = %q, want %q", got, want)
	}
	s.Why = catalogWhyLastBuild
	if got, want := s.Line(), "go: building acme/app@main at 0123456 (last build's commit)"; got != want {
		t.Fatalf("Line() = %q, want %q", got, want)
	}
}

func TestCatalogBuildSourceLineNoBranch(t *testing.T) {
	s := catalogBuildSource{Entry: "go", Repo: "acme/app", Commit: "0123456789abcdef", Why: catalogWhyBranchHead}
	want := "go: building acme/app at 0123456 (branch head)"
	if got := s.Line(); got != want {
		t.Fatalf("Line() = %q, want %q", got, want)
	}
}

func TestCatalogBuildSourceLineShortSha(t *testing.T) {
	s := catalogBuildSource{Entry: "go", Repo: "acme/app", Branch: "main", Commit: "abc", Why: catalogWhyBranchHead}
	want := "go: building acme/app@main at abc (branch head)"
	if got := s.Line(); got != want {
		t.Fatalf("Line() = %q, want %q", got, want)
	}
	s.Repo, s.Branch = "acme/app\x1b[31m", "m\u202eain"
	if got, want := s.Line(), "go: building acme/app\\u001b[31m@m\\u202eain at abc (branch head)"; got != want {
		t.Fatalf("Line() = %q, want %q", got, want)
	}
}
