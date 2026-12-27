//go:build windows

package permission

import "os/exec"

// createDirectoryLink creates a Windows directory junction, which needs no
// symbolic-link privilege.
func createDirectoryLink(link, target string) error {
	return exec.Command("cmd", "/c", "mklink", "/J", link, target).Run()
}
