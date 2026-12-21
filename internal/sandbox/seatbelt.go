package sandbox

import (
	"fmt"
	"strings"
)

// seatbeltProfile builds the Seatbelt profile of macOS for a level, network
// switch and writable set.
//
// The profile starts from allow-default so reads, process execution and the
// system calls of ordinary build tools keep working, then denies every file
// write and re-allows the writable subpaths. The writable set already holds
// the temp directory, the workspace and GOCACHE; the read-only level holds
// only the temp directory. Network is denied when the switch is off.
func seatbeltProfile(level Level, network bool, writable []string) string {
	var b strings.Builder
	b.WriteString("(version 1)\n")
	b.WriteString("(allow default)\n")
	b.WriteString("(deny file-write*)\n")
	for _, dir := range writable {
		if dir == "" {
			continue
		}
		fmt.Fprintf(&b, "(allow file-write* (subpath %s))\n", seatbeltString(dir))
	}
	if !network {
		b.WriteString("(deny network*)\n")
	}
	return b.String()
}

// seatbeltString quotes a path as a Seatbelt string literal. Backslashes and
// double quotes are escaped; control characters are refused earlier, when the
// writable set is resolved.
func seatbeltString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		if r == '"' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}
