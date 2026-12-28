package main

import "testing"

func TestVersionLineFrom(t *testing.T) {
	cases := []struct {
		name               string
		version, rev, when string
		want               string
	}{
		{"release stamp wins", "v0.1.0", "abc", "2026-01-01", "owl version v0.1.0"},
		{"source build falls back to vcs", "devel", "0123456789abcdef", "2026-12-28T00:00:00Z",
			"owl devel (commit 0123456789abcdef, built 2026-12-28T00:00:00Z)"},
		{"vcs without time", "devel", "abc", "", "owl devel (commit abc)"},
		{"bare devel", "devel", "", "", "owl devel"},
	}
	for _, c := range cases {
		if got := versionLineFrom(c.version, c.rev, c.when); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestVersionLineFromBuild(t *testing.T) {
	// The real binary path: the test binary is built inside the repository, so
	// build info carries the VCS revision and the line identifies the commit.
	line := versionLine()
	if line == "owl devel" && version == "devel" {
		t.Skip("build info without VCS stamping (-buildvcs=off)")
	}
	if len(line) <= len("owl devel (commit ") {
		t.Fatalf("unexpected version line %q", line)
	}
}
