package patchparse

import "testing"

func TestPathsReadsTheHeadersBetweenTheFences(t *testing.T) {
	patch := "*** Begin Patch\n" +
		"*** Update File: src/main.go\n" +
		"@@ -1,1 +1,1 @@\n" +
		"-old\n" +
		"+new\n" +
		"*** Add File: src/new.go\n" +
		"*** End Patch\n"

	got := Paths(patch)
	want := []string{"src/main.go", "src/new.go"}
	if len(got) != len(want) {
		t.Fatalf("Paths = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Paths[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestPathsIgnoresHeaderShapedTextOutsideTheFence(t *testing.T) {
	patch := "*** Update File: outside.go\n" +
		"*** Begin Patch\n" +
		"*** Update File: inside.go\n" +
		"@@ -1,1 +1,1 @@\n" +
		" *** Delete File: content.go\n" +
		"*** End Patch\n" +
		"*** Add File: after.go\n"

	got := Paths(patch)
	// The indented header is operation content with a leading space:
	// TrimSpace makes it a header line, the same as every other
	// consumer read it. Outside the fence nothing counts.
	want := []string{"inside.go", "content.go"}
	if len(got) != len(want) {
		t.Fatalf("Paths = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Paths[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestPathsRefusesAnUnfencedPatch(t *testing.T) {
	for name, patch := range map[string]string{
		"empty":       "",
		"no fences":   "*** Update File: a.go\n",
		"begin only":  "*** Begin Patch\n*** Update File: a.go\n",
		"end only":    "*** Update File: a.go\n*** End Patch\n",
		"end first":   "*** End Patch\n*** Begin Patch\n*** Update File: a.go\n*** End Patch\n",
		"crlf no end": "*** Begin Patch\r\n*** Update File: a.go\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got := Paths(patch); got != nil {
				t.Errorf("Paths = %v, want nil", got)
			}
		})
	}
}

func TestPathsNormalizesCRLF(t *testing.T) {
	patch := "*** Begin Patch\r\n*** Delete File: old.go\r\n*** End Patch\r\n"
	got := Paths(patch)
	if len(got) != 1 || got[0] != "old.go" {
		t.Errorf("Paths = %v, want [old.go]", got)
	}
}
