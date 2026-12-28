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

func TestParseReadsTheOperations(t *testing.T) {
	patch := "*** Begin Patch\n" +
		"*** Add File: new.go\n" +
		"+one\n" +
		"+two\n" +
		"*** Update File: old.go\n" +
		"@@ -1,1 +1,1 @@\n" +
		"-before\n" +
		"+after\n" +
		"*** Delete File: gone.go\n" +
		"*** End Patch\n"

	ops, err := Parse(patch)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(ops) != 3 {
		t.Fatalf("Parse returned %d ops, want 3: %+v", len(ops), ops)
	}
	if ops[0].Kind != OpAdd || ops[0].Path != "new.go" || len(ops[0].Lines) != 2 || ops[0].Lines[1] != "+two" {
		t.Errorf("add op = %+v", ops[0])
	}
	if ops[1].Kind != OpUpdate || ops[1].Path != "old.go" || len(ops[1].Lines) != 3 {
		t.Errorf("update op = %+v", ops[1])
	}
	if ops[2].Kind != OpDelete || ops[2].Path != "gone.go" || len(ops[2].Lines) != 0 {
		t.Errorf("delete op = %+v", ops[2])
	}
	// Paths and Parse read the same patch the same way.
	if got := Paths(patch); len(got) != 3 || got[2] != "gone.go" {
		t.Errorf("Paths = %v", got)
	}
}

// TestParseNormalizesLoneCR pins the deliberate delta: a patch whose
// lines end in a lone carriage return parses (the applying parser
// once normalized only CRLF, so such a patch failed to fence).
func TestParseNormalizesLoneCR(t *testing.T) {
	patch := "*** Begin Patch\r*** Add File: new.go\r+content\r*** End Patch\r"
	ops, err := Parse(patch)
	if err != nil {
		t.Fatalf("Parse lone-CR patch: %v", err)
	}
	if len(ops) != 1 || ops[0].Kind != OpAdd || ops[0].Path != "new.go" ||
		len(ops[0].Lines) != 1 || ops[0].Lines[0] != "+content" {
		t.Errorf("Parse lone-CR = %+v", ops)
	}
	if got := Paths(patch); len(got) != 1 || got[0] != "new.go" {
		t.Errorf("Paths lone-CR = %v", got)
	}
}

func TestParseErrors(t *testing.T) {
	for name, patch := range map[string]string{
		"no begin":  "*** Add File: a.go\n*** End Patch\n",
		"no end":    "*** Begin Patch\n*** Add File: a.go\n",
		"no ops":    "*** Begin Patch\n*** End Patch\n",
		"empty":     "",
		"end first": "*** End Patch\n*** Begin Patch\n*** Add File: a.go\n*** End Patch\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(patch); err == nil {
				t.Errorf("Parse(%q) succeeded, want error", name)
			}
		})
	}
}
