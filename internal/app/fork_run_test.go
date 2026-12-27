package app

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunRejectsForkWithResume(t *testing.T) {
	_, work := appTestEnv(t)
	resume := "20261122-153000-a3f1"
	fork := "20261122-153001-b2c2"

	var stdout, stderr bytes.Buffer
	err := Run(&stdout, &stderr, Options{WorkDir: work, Resume: &resume, Fork: &fork})
	if err == nil {
		t.Fatal("Run returned no error for --fork together with --resume")
	}
	for _, want := range []string{"--fork", "--resume"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to mention %s", err, want)
		}
	}

	if _, err := Build(Options{WorkDir: work, Resume: &resume, Fork: &fork}); err == nil {
		t.Fatal("Build returned no error for Fork together with Resume")
	}
}
