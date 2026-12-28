package factories

import (
	"runtime"
	"testing"
)

func TestMatchGlobCrossesDirectories(t *testing.T) {
	m := &globMatcher{}
	cases := []struct {
		path    string
		pattern string
		want    bool
	}{
		{"src/main.go", "src/**", true},
		{"src/deep/nested/main.go", "src/**", true},
		{"app/main.go", "src/**", false},
		{"src/README.md", "**/*.md", true},
		{"README.md", "**/*.md", true},
		{"src/generated/api.go", "**/generated/**", true},
		{"src/main.go", "**/generated/**", false},
		{"src/main.go", "src/*.go", true},
		{"src/deep/main.go", "src/*.go", false},
		{"a.go", "?.go", true},
		{"ab.go", "?.go", false},
		{"file1.go", "file[0-9].go", true},
	}
	for _, test := range cases {
		if got := m.MatchGlob(test.path, test.pattern); got != test.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", test.path, test.pattern, got, test.want)
		}
	}
}

func TestMatchGlobNormalizesTheSpellingOfAPath(t *testing.T) {
	m := &globMatcher{}
	if !m.MatchGlob("./src//main.go", "src/**") {
		t.Error("a leading ./ and a doubled separator are the same path")
	}
	if runtime.GOOS == "windows" && !m.MatchGlob("SRC/Main.go", "src/**") {
		t.Error("Windows compares a path without case")
	}
}

// TestMatchGlobCachesAndRefusesBrokenPatterns characterizes the compiled
// pattern cache of the matcher: a pattern answered
// twice gives the same answer, an uncompilable pattern matches nothing
// on every call, and a valid pattern still works after a broken one.
func TestMatchGlobCachesAndRefusesBrokenPatterns(t *testing.T) {
	m := &globMatcher{}
	for i := 0; i < 3; i++ {
		if !m.MatchGlob("src/main.go", "src/**") {
			t.Errorf("call %d: a cached pattern stopped matching", i)
		}
		if m.MatchGlob("src/main.go", "src/[z-a]") {
			t.Errorf("call %d: an uncompilable pattern matched", i)
		}
	}
	if !m.MatchGlob("src/main.go", "src/**") {
		t.Error("a valid pattern stopped matching after a broken one")
	}
}

func TestPathMatchesLetsTheExcludesWin(t *testing.T) {
	m := &globMatcher{}
	defaults := &PathSpec{Include: []string{"src/**"}, Exclude: []string{"**/*.md"}}

	if !m.PathMatches("src/main.go", nil, defaults) {
		t.Error("a file in the defaults is excluded")
	}
	if m.PathMatches("src/README.md", nil, defaults) {
		t.Error("the exclude of the defaults did not apply")
	}
	if m.PathMatches("docs/main.go", nil, defaults) {
		t.Error("a file outside the defaults is included")
	}

	spec := &PathSpec{Include: []string{"app/**"}}
	if !m.PathMatches("app/main.go", spec, defaults) {
		t.Error("the include of the spec does not win")
	}
	if m.PathMatches("app/README.md", spec, defaults) {
		t.Error("the exclude of the defaults does not apply to the spec")
	}
}
