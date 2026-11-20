package app

import (
	"os/exec"
	"strings"
)

// gitBranch returns the checked-out branch of a directory.
//
// It returns an empty string when the directory is not a git repository, or
// when git is not installed. The branch is shown in the status bar; it is
// never worth failing a session over.
func gitBranch(dir string) string {
	cmd := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD")
	cmd.Dir = dir

	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
