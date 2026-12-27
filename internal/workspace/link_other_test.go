//go:build !windows

package workspace

import "os"

// createDirectoryLink creates a directory symbolic link.
func createDirectoryLink(link, target string) error {
	return os.Symlink(target, link)
}
