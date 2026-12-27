//go:build windows

package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// isReparsePoint reports whether a path is a Windows reparse point. A
// junction is a reparse point but is not always reported as an
// os.ModeSymlink by os.Lstat, so the file attributes are the reliable check.
func isReparsePoint(path string) (bool, error) {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := syscall.GetFileAttributes(ptr)
	if err != nil {
		return false, err
	}
	return attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

// ExpandShortPath returns path with a mapped drive/UNC namespace prefix
// rewritten to the plain form and its deepest existing ancestor expanded
// from Windows 8.3 short names to the long spelling; a missing tail is
// rejoined lexically. Generic extended-length, device and root-local prefixes
// (GLOBALROOT, Volume, PhysicalDrive, pipe) are left intact so the
// fail-closed check still sees them.
//
// Windows accepts either spelling of the same directory, and
// filepath.EvalSymlinks yields the long form. The resolver keeps the spelling
// it was given, so callers that compare two paths for the same location
// (sensitive paths, protected paths, trust) expand them here; none of those
// callers use the result as a path to open. A path without "~" is returned as
// the mapped form immediately with no syscall, and any error returns the
// mapped form unchanged: expansion is cosmetic and must never make a check
// fail.
func ExpandShortPath(path string) string {
	if path == "" {
		return ""
	}
	plain := path
	if mapped, ok := stripMappedNamespace(path); ok {
		plain = mapped
	}
	if !strings.Contains(plain, "~") {
		return plain
	}
	existing := plain
	var tail []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return plain
		}
		tail = append([]string{filepath.Base(existing)}, tail...)
		existing = parent
	}
	long, ok := longPathName(existing)
	if !ok {
		return plain
	}
	if len(tail) == 0 {
		return long
	}
	parts := make([]string, 0, len(tail)+1)
	parts = append(parts, long)
	parts = append(parts, tail...)
	return filepath.Join(parts...)
}

// StripWindowsAliases strips the Windows-only path aliases from path for a
// comparison, position by position.
//
// Verbatim prefixes (extended-length and root-local namespace paths) keep
// their components verbatim except for the final alternate data stream cut
// (a root-only drive designator keeps its colon). Device paths are treated by
// the plain-path rules below. For a non-verbatim path an intermediate
// component keeps exact "." and "..", otherwise drops exactly one trailing dot
// (a component ending in two dots, an all-dot component such as "...", and a
// trailing space stay literal; a component before a trailing separator uses
// these intermediate rules); the final component has its alternate data
// stream removed, its space-trimmed "." mapped to ".", a ".." with trailing
// spaces mapped to "." (Win32 resolves it to the directory itself), an exact
// ".." kept, an all-dot/space component mapped to ".", and other trailing
// dots and spaces trimmed. The drive-relative first component of a non-rooted
// path is left untouched, a drive-like final component elsewhere is cut at
// its colon, and a UNC server segment is never trimmed or cut.
//
// The resolver keeps the spelling it was given, so callers that compare two
// paths for the same location apply this in the comparison layer. On any
// other platform it would be a no-op and is compiled as such.
func StripWindowsAliases(path string) string {
	if path == "" {
		return ""
	}
	verbatim := isVerbatimWindowsPath(path)
	parts := strings.Split(path, string(filepath.Separator))
	serverIdx := uncServerIndex(path)
	rooted := strings.HasPrefix(path, `\`) || strings.HasPrefix(path, `/`)
	for i, part := range parts {
		if part == "" || i == serverIdx {
			continue
		}
		final := i == len(parts)-1
		if verbatim {
			if final && !isVerbatimDriveRoot(path) {
				if cut := strings.IndexByte(part, ':'); cut >= 0 {
					part = part[:cut]
					if part == "" {
						continue
					}
				}
			}
			parts[i] = part
			continue
		}
		if i == 0 && !rooted && isDriveLikeComponent(part) {
			// A drive-relative first component ("C:foo", "C:.."): its
			// colon is a volume separator, and trailing dots or spaces
			// are part of the component.
			parts[i] = part
			continue
		}
		if !final {
			if part == "." || part == ".." {
				parts[i] = part
				continue
			}
			if strings.HasSuffix(part, ".") && !strings.HasSuffix(part, "..") {
				// Win32 trims exactly one trailing dot on an intermediate
				// component; two or more trailing dots stay literal (probed).
				parts[i] = part[:len(part)-1]
			} else {
				parts[i] = part
			}
			continue
		}
		if cut := strings.IndexByte(part, ':'); cut >= 0 {
			part = part[:cut]
			if part == "" {
				continue
			}
		}
		spaceTrimmed := strings.TrimRight(part, " ")
		if spaceTrimmed == ".." {
			if part == ".." {
				parts[i] = ".."
			} else {
				// A final ".. " (dot-dot with trailing spaces) names the
				// directory itself on Win32, not its parent.
				parts[i] = "."
			}
			continue
		}
		if spaceTrimmed == "." {
			parts[i] = "."
			continue
		}
		if strings.TrimRight(part, ". ") == "" {
			parts[i] = "."
			continue
		}
		trimmed := strings.TrimRight(part, ". ")
		if trimmed != "" {
			parts[i] = trimmed
		} else {
			parts[i] = part
		}
	}
	return strings.Join(parts, string(filepath.Separator))
}

// isVerbatimWindowsPath reports whether path starts with one of the verbatim
// Windows namespace prefixes: extended-length (\\?\) or root-local (\??\).
func isVerbatimWindowsPath(path string) bool {
	return strings.HasPrefix(path, extendedNamespacePrefix) ||
		strings.HasPrefix(path, rootLocalNamespacePrefix)
}

// isDeviceWindowsPath reports whether path starts with the Windows device
// namespace prefix.
func isDeviceWindowsPath(path string) bool {
	return strings.HasPrefix(path, deviceNamespacePrefix)
}

// isNamespacePath reports whether path starts with any Windows namespace
// prefix.
func isNamespacePath(path string) bool {
	return isVerbatimWindowsPath(path) || isDeviceWindowsPath(path)
}

// isVerbatimDriveRoot reports whether path is a verbatim namespace path whose
// only component after the prefix is a drive designator ("X:"); its colon is
// a volume separator, not an alternate data stream.
func isVerbatimDriveRoot(path string) bool {
	for _, prefix := range []string{extendedNamespacePrefix, rootLocalNamespacePrefix} {
		if len(path) != len(prefix)+2 || !strings.EqualFold(path[:len(prefix)], prefix) {
			continue
		}
		c := path[len(prefix)]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		if isLetter && path[len(prefix)+1] == ':' {
			return true
		}
	}
	return false
}

// uncServerIndex returns the index of the UNC server component in the split
// path, or -1 when the path is not a UNC path.
func uncServerIndex(path string) int {
	switch {
	case stripUNCAfterNamespaceOK(path, extendedNamespacePrefix),
		stripUNCAfterNamespaceOK(path, deviceNamespacePrefix):
		return 4
	case stripUNCAfterNamespaceOK(path, rootLocalNamespacePrefix):
		return 3
	case !isNamespacePath(path) && strings.HasPrefix(path, `\\`):
		return 2
	}
	return -1
}

// stripUNCAfterNamespaceOK reports whether path has the namespace prefix
// followed by a UNC marker.
func stripUNCAfterNamespaceOK(path, prefix string) bool {
	_, ok := stripUNCAfterNamespace(path, prefix)
	return ok
}

// isDriveLikeComponent reports whether a component is a drive-relative prefix
// such as "C:foo", whose colon is a volume separator rather than an alternate
// data stream.
func isDriveLikeComponent(part string) bool {
	if len(part) < 2 || part[1] != ':' {
		return false
	}
	c := part[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// longPathName asks Windows for the long spelling of an existing path. It
// reports false on any error.
func longPathName(existing string) (string, bool) {
	from, err := windows.UTF16PtrFromString(existing)
	if err != nil {
		return "", false
	}
	const maxPath = 1 << 16
	size := uint32(len(existing) + 32)
	for size < maxPath {
		buf := make([]uint16, size)
		n, err := windows.GetLongPathName(from, &buf[0], size)
		if err != nil {
			return "", false
		}
		if n == 0 {
			return "", false
		}
		if n < size {
			return windows.UTF16ToString(buf[:n]), true
		}
		// The buffer was too small: the call returns the required size
		// including the terminating null.
		size = n + 1
	}
	return "", false
}
