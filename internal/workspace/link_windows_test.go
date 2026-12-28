//go:build windows

package workspace

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// TestResolveForWriteRejectsJunctions checks the Windows path alias that does
// not require the symlink privilege: a directory junction.
func TestResolveForWriteRejectsJunctions(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	inside := filepath.Join(root, "inside")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}

	outsideLink := filepath.Join(root, "outside-link")
	if err := junction(outsideLink, outside); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	insideLink := filepath.Join(root, "inside-link")
	if err := junction(insideLink, inside); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}

	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if _, err := r.ResolveForWrite(filepath.Join("outside-link", "file.txt")); err == nil {
		t.Fatal("ResolveForWrite accepted a write through an outside junction")
	}
	if _, err := r.ResolveForWrite("inside-link"); err == nil {
		t.Fatal("ResolveForWrite accepted a junction as the final path")
	}
	if _, err := r.ResolveForWrite(filepath.Join("inside-link", "file.txt")); err != nil {
		t.Fatalf("ResolveForWrite through a junction that resolves inside: %v", err)
	}
}

// TestResolveLinksFollowsAJunction checks the exported resolution the
// discovery guards confine by: a junction component resolves to its
// target, where filepath.EvalSymlinks leaves it in place.
func TestResolveLinksFollowsAJunction(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := junction(link, outside); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}

	resolved, err := ResolveLinks(filepath.Join(link, "file.txt"))
	if err != nil {
		t.Fatalf("ResolveLinks: %v", err)
	}
	want := filepath.Join(outside, "file.txt")
	if !SamePath(ExpandShortPath(resolved), ExpandShortPath(want)) {
		t.Errorf("ResolveLinks through a junction = %q, want %q", resolved, want)
	}
}

// TestResolveLinksExpandsShortNames checks that the result carries the
// long spelling: Within is lexical, so a file named through an 8.3
// alias must still compare inside its long-named root (the GitHub
// runner's TempDir is the short form).
func TestResolveLinksExpandsShortNames(t *testing.T) {
	base := t.TempDir()
	longDir := filepath.Join(base, "long-directory-name-for-short-alias")
	if err := os.Mkdir(longDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shortDir, err := shortPathName(longDir)
	if err != nil {
		t.Skipf("cannot compute the short path: %v", err)
	}
	if shortDir == filepath.Clean(longDir) {
		t.Skipf("the volume has no 8.3 alias for %s", longDir)
	}

	resolved, err := ResolveLinks(filepath.Join(shortDir, "file.txt"))
	if err != nil {
		t.Fatalf("ResolveLinks: %v", err)
	}
	// The ancestors above longDir may themselves carry a short
	// spelling (the runner's TempDir does), so the expected form is
	// the expanded one too.
	want := ExpandShortPath(filepath.Join(longDir, "file.txt"))
	if resolved != want {
		t.Errorf("ResolveLinks(%q) = %q, want the long form %q", shortDir, resolved, want)
	}
	if !Within(ExpandShortPath(longDir), resolved) {
		t.Errorf("the resolved %q is not within its long-named root %q", resolved, longDir)
	}
}

// TestResolveLinksAnchorsARootRelativeTargetAtTheVolume checks the
// shape filepath.IsAbs cannot see: a symlink whose target is
// root-relative (\outside\dir) is anchored at the volume of the link,
// not joined under the directory holding it. Joining it there would
// resolve a file outside the root to a lexical path inside it.
func TestResolveLinksAnchorsARootRelativeTargetAtTheVolume(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := strings.TrimPrefix(outside, filepath.VolumeName(outside))
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}

	resolved, err := ResolveLinks(filepath.Join(link, "file.txt"))
	if err != nil {
		t.Fatalf("ResolveLinks: %v", err)
	}
	want := filepath.Join(outside, "file.txt")
	if !SamePath(ExpandShortPath(resolved), ExpandShortPath(want)) {
		t.Errorf("ResolveLinks through a root-relative target = %q, want %q", resolved, want)
	}
	if Within(ExpandShortPath(root), resolved) {
		t.Errorf("the resolved %q compares inside %q, want outside", resolved, root)
	}
}

// TestResolveFollowsAJunctionBeforeDotDot checks that a ".." after a
// junction is resolved against the target of the junction and not against
// the directory that contains the junction.
func TestResolveFollowsAJunctionBeforeDotDot(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	home := filepath.Join(base, "home")
	user := filepath.Join(home, "user")
	vault := filepath.Join(home, "vault")
	for _, dir := range []string{work, user, vault} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(vault, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "link")
	if err := junction(link, user); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}

	r, err := New(work, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Built without filepath.Join: Join cleans "link/.." lexically before
	// the resolver sees it.
	raw := link + string(filepath.Separator) + ".." + string(filepath.Separator) +
		filepath.Join("vault", "secret.txt")
	got, err := r.Resolve(raw)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want, err := filepath.EvalSymlinks(secret)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if ExpandShortPath(got) != ExpandShortPath(want) {
		t.Errorf("Resolve = %q, want %q", got, want)
	}
}

// TestResolveFollowsAJunctionAfterAMissingPrefix checks that a missing
// component followed by ".." does not stop the walk in front of a junction.
func TestResolveFollowsAJunctionAfterAMissingPrefix(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := junction(link, outside); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}

	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sep := string(filepath.Separator)
	prefix := filepath.Join(root, "nope") + sep + ".." + sep
	raw := prefix + filepath.Join("link", "secret.txt")
	got, err := r.Resolve(raw)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	want, err := filepath.EvalSymlinks(secret)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if ExpandShortPath(got) != ExpandShortPath(want) {
		t.Errorf("Resolve(%q) = %q, want %q", raw, got, want)
	}
	if _, err := r.ResolveForWrite(raw); err == nil {
		t.Errorf("ResolveForWrite(%q) accepted a path through an escaping junction", raw)
	}

	rawRoot := filepath.Join(root, "nope") + sep + ".." + sep + "link"
	r2, err := New(rawRoot, nil)
	if err != nil {
		t.Fatalf("New(%q): %v", rawRoot, err)
	}
	wantDir, err := filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if ExpandShortPath(r2.Root()) != ExpandShortPath(wantDir) {
		t.Errorf("New(%q).Root() = %q, want %q", rawRoot, r2.Root(), wantDir)
	}
}

// TestResolveWriteTargetRefusesAFinalJunctionAfterAMissingPrefix checks the
// final-component junction refusal through a missing prefix.
func TestResolveWriteTargetRefusesAFinalJunctionAfterAMissingPrefix(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := junction(link, target); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sep := string(filepath.Separator)
	for _, path := range []string{"link", "nope" + sep + ".." + sep + "link"} {
		_, _, err := r.ResolveWriteTarget(path)
		if err == nil {
			t.Errorf("ResolveWriteTarget(%q) accepted a final junction", path)
			continue
		}
		if !strings.Contains(err.Error(), "symbolic link or a reparse point") {
			t.Errorf("ResolveWriteTarget(%q) error = %q, want a reparse point refusal", path, err)
		}
	}
}

// TestResolveWriteTargetRefusesAFinalJunctionBehindAJunctionBeforeDotDot
// checks that a junction followed by ".." is resolved against the target of
// the junction before the final component is inspected, instead of letting
// the host path API collapse "name/.." lexically. The raw path's lexical
// parent names a different directory (with no junction), while the real final
// component reached through the prefix junction is a junction.
func TestResolveWriteTargetRefusesAFinalJunctionBehindAJunctionBeforeDotDot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	sub := filepath.Join(outside, "sub")
	target := filepath.Join(root, "target")
	for _, dir := range []string{root, sub, target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := junction(filepath.Join(root, "a"), sub); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	if err := junction(filepath.Join(outside, "link"), target); err != nil {
		t.Skipf("cannot create a junction: %v", err)
	}
	r, err := New(root, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sep := string(filepath.Separator)
	path := "a" + sep + ".." + sep + "link"
	_, _, err = r.ResolveWriteTarget(path)
	if err == nil {
		t.Errorf("ResolveWriteTarget(%q) accepted a path through a final junction behind a junction and ..", path)
		return
	}
	if !strings.Contains(err.Error(), "symbolic link or a reparse point") {
		t.Errorf("ResolveWriteTarget(%q) error = %q, want a reparse point refusal", path, err)
	}
}

// junction creates a Windows directory junction without requiring the
// symbolic-link privilege.
func junction(link, target string) error {
	cmd := exec.Command("cmd", "/c", "mklink", "/J", link, target)
	return cmd.Run()
}

// createDirectoryLink creates a directory link for the tests, using a
// junction on Windows where no symbolic-link privilege is needed.
func createDirectoryLink(link, target string) error {
	return junction(link, target)
}

// shortPathName returns the 8.3 short spelling of an existing path, or an
// error when Windows cannot provide one.
func shortPathName(path string) (string, error) {
	from, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	const maxPath = 1 << 16
	size := uint32(len(path) + 32)
	for size < maxPath {
		buf := make([]uint16, size)
		n, err := windows.GetShortPathName(from, &buf[0], size)
		if err != nil {
			return "", err
		}
		if n == 0 {
			return "", fmt.Errorf("no short path for %s", path)
		}
		if n < size {
			return windows.UTF16ToString(buf[:n]), nil
		}
		size = n + 1
	}
	return "", fmt.Errorf("short path for %s is too long", path)
}

// TestExpandShortPath checks that ExpandShortPath expands a Windows 8.3
// short-name component to the long spelling, rejoins a missing tail lexically
// and leaves a path without "~" unchanged.
func TestExpandShortPath(t *testing.T) {
	base := t.TempDir()
	longDir := filepath.Join(base, "long-directory-name-for-short-alias")
	if err := os.Mkdir(longDir, 0o755); err != nil {
		t.Fatal(err)
	}
	longFile := filepath.Join(longDir, "file.txt")
	if err := os.WriteFile(longFile, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}

	shortDir, err := shortPathName(longDir)
	if err != nil {
		t.Skipf("cannot compute the short path: %v", err)
	}
	if shortDir == filepath.Clean(longDir) {
		t.Skipf("the volume has no 8.3 alias for %s", longDir)
	}

	shortFile := filepath.Join(shortDir, "file.txt")
	want, err := filepath.EvalSymlinks(longFile)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if got := ExpandShortPath(shortFile); got != filepath.Clean(want) {
		t.Errorf("ExpandShortPath(%q) = %q, want the long form %q", shortFile, got, filepath.Clean(want))
	}
	devicePrefix := `\\` + `.\`
	if got := ExpandShortPath(devicePrefix + shortFile); got != filepath.Clean(want) {
		t.Errorf("ExpandShortPath(device prefix %q) = %q, want the plain long form %q",
			devicePrefix+shortFile, got, filepath.Clean(want))
	}
	globalRoot := `\\?\` + `GLOBALROOT\Device\HarddiskVolume1\file`
	if got := ExpandShortPath(globalRoot); got != globalRoot {
		t.Errorf("ExpandShortPath(%q) = %q, want the prefix intact", globalRoot, got)
	}
	volumePath := `\\?\` + `Volume{0123}\file`
	if got := ExpandShortPath(volumePath); got != volumePath {
		t.Errorf("ExpandShortPath(%q) = %q, want the prefix intact", volumePath, got)
	}

	longShortDir := ExpandShortPath(shortDir)
	missing := filepath.Join(shortDir, "missing-sub", "new.txt")
	wantMissing := filepath.Join(longShortDir, "missing-sub", "new.txt")
	if got := ExpandShortPath(missing); got != wantMissing {
		t.Errorf("ExpandShortPath(%q) = %q, want %q", missing, got, wantMissing)
	}

	plain := filepath.Join(filepath.VolumeName(base)+string(filepath.Separator), "benett-plain-path")
	if got := ExpandShortPath(plain); got != plain {
		t.Errorf("ExpandShortPath(%q) = %q, want it unchanged", plain, got)
	}
}

// TestStripWindowsAliases checks the comparison-layer normalization of
// Windows path aliases.
func TestStripWindowsAliases(t *testing.T) {
	devicePrefix := `\\` + `.\`
	rootLocalPrefix := `\??\`
	base := t.TempDir()
	sep := string(filepath.Separator)
	volumeRoot := filepath.VolumeName(base) + sep
	rootedDriveColon := volumeRoot + `dir` + sep + `C:foo`
	rootedDriveColonWant := volumeRoot + `dir` + sep + `C`
	uncDriveColon := stripExtendedPrefix(`\\?\UNC\server\share\C:foo`)
	uncDriveColonWant := stripExtendedPrefix(`\\?\UNC\server\share\C`)
	uncServerColon := stripExtendedPrefix(`\\?\UNC\server:445`)
	deviceUNCColon := devicePrefix + `UNC\server:445`
	volume := filepath.VolumeName(base)
	extendedDriveRoot := `\\?\` + volume
	rootLocalDriveRoot := rootLocalPrefix + volume
	cases := []struct {
		name string
		path string
		want string
	}{
		{
			name: "plain alternate data stream",
			path: `a\.netrc::$DATA`,
			want: `a\.netrc`,
		},
		{
			name: "final trailing dot",
			path: `a\.netrc.`,
			want: `a\.netrc`,
		},
		{
			name: "final trailing space",
			path: `a\.netrc `,
			want: `a\.netrc`,
		},
		{
			name: "final trailing dot and space",
			path: `a\.netrc. `,
			want: `a\.netrc`,
		},
		{
			name: "intermediate trailing dot",
			path: `a\.ssh.\id_rsa`,
			want: `a\.ssh\id_rsa`,
		},
		{
			name: "intermediate trailing space preserved",
			path: `a\.ssh \id_rsa`,
			want: `a\.ssh \id_rsa`,
		},
		{
			name: "intermediate all dots preserved",
			path: `a\...\b`,
			want: `a\...\b`,
		},
		{
			name: "intermediate dot dot with space preserved",
			path: `a\.. \b`,
			want: `a\.. \b`,
		},
		{
			name: "intermediate dot and trailing space preserved",
			path: `a\.ssh. \id_rsa`,
			want: `a\.ssh. \id_rsa`,
		},
		{
			name: "intermediate single trailing dot trimmed",
			path: `a\name.\file`,
			want: `a\name\file`,
		},
		{
			name: "intermediate double trailing dots preserved",
			path: `a\name..\file`,
			want: `a\name..\file`,
		},
		{
			name: "intermediate ssh double trailing dots preserved",
			path: `a\.ssh..\file`,
			want: `a\.ssh..\file`,
		},
		{
			name: "intermediate triple trailing dots preserved",
			path: `a\name...\file`,
			want: `a\name...\file`,
		},
		{
			name: "trailing separator single dot trimmed as intermediate",
			path: `a\b.\`,
			want: `a\b\`,
		},
		{
			name: "trailing separator trailing space preserved",
			path: `a\b \`,
			want: `a\b \`,
		},
		{
			name: "trailing separator double dots preserved",
			path: `a\b..\`,
			want: `a\b..\`,
		},
		{
			// Win32 strips trailing dots and spaces from the final
			// component, so ".. " resolves to the directory itself
			// (equivalent to "."), not to its parent.
			name: "final dot dot with space maps to dot",
			path: `a\b\.. `,
			want: `a\b\.`,
		},
		{
			name: "final all dots maps to dot",
			path: `a\b\...`,
			want: `a\b\.`,
		},
		{
			name: "extended UNC alternate data stream",
			path: `\\?\UNC\server\share\a\.netrc::$DATA`,
			want: `\\?\UNC\server\share\a\.netrc`,
		},
		{
			name: "extended final trailing dot preserved",
			path: `\\?\UNC\server\share\a\.netrc.`,
			want: `\\?\UNC\server\share\a\.netrc.`,
		},
		{
			name: "extended intermediate trailing dot preserved",
			path: `\\?\UNC\server\share\a\.ssh.\id_rsa`,
			want: `\\?\UNC\server\share\a\.ssh.\id_rsa`,
		},
		{
			name: "extended all dots preserved",
			path: `\\?\UNC\server\share\a\...`,
			want: `\\?\UNC\server\share\a\...`,
		},
		{
			name: "extended dot dot with space preserved",
			path: `\\?\UNC\server\share\a\.. \b`,
			want: `\\?\UNC\server\share\a\.. \b`,
		},
		{
			name: "root-local final trailing dot preserved",
			path: rootLocalPrefix + `UNC\server\share\a\.netrc.`,
			want: rootLocalPrefix + `UNC\server\share\a\.netrc.`,
		},
		{
			name: "root-local alternate data stream cut",
			path: rootLocalPrefix + `UNC\server\share\a\.netrc::$DATA`,
			want: rootLocalPrefix + `UNC\server\share\a\.netrc`,
		},
		{
			name: "device final trailing dot trimmed",
			path: devicePrefix + `device\a\.netrc.`,
			want: devicePrefix + `device\a\.netrc`,
		},
		{
			name: "device intermediate trailing dot trimmed",
			path: devicePrefix + `device\.ssh.\id_rsa`,
			want: devicePrefix + `device\.ssh\id_rsa`,
		},
		{
			name: "device intermediate trailing space preserved",
			path: devicePrefix + `device\.ssh \id_rsa`,
			want: devicePrefix + `device\.ssh \id_rsa`,
		},
		{
			name: "device intermediate all dots preserved",
			path: devicePrefix + `device\...\b`,
			want: devicePrefix + `device\...\b`,
		},
		{
			name: "device path alternate data stream",
			path: devicePrefix + `device\a\.netrc::$DATA`,
			want: devicePrefix + `device\a\.netrc`,
		},
		{
			name: "drive-like component is not cut",
			path: `C:foo`,
			want: `C:foo`,
		},
		{
			name: "drive-like dots component is not cut",
			path: `C:..`,
			want: `C:..`,
		},
		{
			name: "drive-like rooted final component is cut",
			path: rootedDriveColon,
			want: rootedDriveColonWant,
		},
		{
			name: "UNC final drive-like component is cut",
			path: uncDriveColon,
			want: uncDriveColonWant,
		},
		{
			name: "UNC server colon kept",
			path: uncServerColon,
			want: uncServerColon,
		},
		{
			name: "extended UNC server colon kept",
			path: `\\?\UNC\server:445`,
			want: `\\?\UNC\server:445`,
		},
		{
			name: "device UNC server colon kept",
			path: deviceUNCColon,
			want: deviceUNCColon,
		},
		{
			name: "extended drive root colon kept",
			path: extendedDriveRoot,
			want: extendedDriveRoot,
		},
		{
			name: "root-local drive root colon kept",
			path: rootLocalDriveRoot,
			want: rootLocalDriveRoot,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripWindowsAliases(tc.path); got != tc.want {
				t.Errorf("StripWindowsAliases(%q) = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

// TestStripExtendedPrefixAndDevicePaths checks the Windows device/extended
// namespace mappings used by the comparison helpers, and the fail-closed
// classifier for the device forms that do not map to a drive or UNC path.
func TestStripExtendedPrefixAndDevicePaths(t *testing.T) {
	base := t.TempDir()
	drivePath := filepath.Join(base, ".ssh", "id_rsa")
	driveDir := filepath.Join(base, ".ssh")
	devicePrefix := `\\` + `.\`
	doubleBackslash := string([]byte{'\\', '\\'})
	uncPlain := doubleBackslash + `server\share\a`

	if !withinOn("windows", driveDir, devicePrefix+drivePath) {
		t.Errorf("withinOn(windows, %q, %q) = false, want true", driveDir, devicePrefix+drivePath)
	}

	mappings := []struct {
		name       string
		path       string
		want       string
		wantDevice bool
	}{
		{name: "extended drive", path: `\\?\` + drivePath, want: drivePath},
		{name: "device drive", path: devicePrefix + drivePath, want: drivePath},
		{name: "root-local drive", path: `\??\` + drivePath, want: drivePath},
		{name: "lowercase extended UNC", path: strings.ToLower(`\\?\UNC\Server\Share\A`), want: uncPlain},
		{name: "device UNC", path: devicePrefix + `UNC\server\share\a`, want: uncPlain},
		{name: "root-local UNC", path: `\??\` + `UNC\server\share\a`, want: uncPlain},
		{name: "generic extended path", path: `\\?\` + `long\path`, want: `long\path`, wantDevice: true},
	}
	for _, tc := range mappings {
		t.Run("strip/"+tc.name, func(t *testing.T) {
			if got := stripExtendedPrefix(tc.path); got != tc.want {
				t.Errorf("stripExtendedPrefix(%q) = %q, want %q", tc.path, got, tc.want)
			}
			if got := IsDeviceOrGlobalRootPath(tc.path); got != tc.wantDevice {
				t.Errorf("IsDeviceOrGlobalRootPath(%q) = %v, want %v", tc.path, got, tc.wantDevice)
			}
		})
	}

	devicePaths := []struct {
		name string
		path string
		want bool
	}{
		{name: "physical drive", path: devicePrefix + `PhysicalDrive0`, want: true},
		{name: "pipe", path: devicePrefix + `pipe\foo`, want: true},
		{name: "extended global root", path: `\\?\` + `GLOBALROOT\Device\HarddiskVolume1`, want: true},
		{name: "root-local global root", path: `\??\` + `GLOBALROOT\Device\HarddiskVolume1`, want: true},
		{name: "slash global root", path: `//?/` + `GLOBALROOT/Device/HarddiskVolume1`, want: true},
		{name: "slash device path", path: `//./` + `PhysicalDrive0`, want: true},
		{name: "mixed slash global root", path: `\\?\` + `GLOBALROOT/Device/HarddiskVolume1`, want: true},
		{name: "volume path", path: `\\?\` + `Volume{0123}\file`, want: true},
		{name: "mapped slash drive", path: `//?/` + strings.ReplaceAll(drivePath, `\`, `/`), want: false},
		{name: "mapped slash UNC", path: `//?/UNC/server/share`, want: false},
		{name: "plain drive path", path: drivePath, want: false},
		{name: "relative path", path: `a\b`, want: false},
	}
	for _, tc := range devicePaths {
		t.Run("device/"+tc.name, func(t *testing.T) {
			if got := IsDeviceOrGlobalRootPath(tc.path); got != tc.want {
				t.Errorf("IsDeviceOrGlobalRootPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}
