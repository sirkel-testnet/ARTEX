// Package selfupdate implements ARTEX in-app updates: it fetches a new binary from GitHub Release,
// verifies and stages it, then atomically installs it on the next startup.
//
// Overall responsibilities (see start.sh / start.bat):
//
//	Launcher script = a simple watchdog loop; it only decides whether to restart based on the process exit code
//	This package  = all error-prone logic (download / SHA256 verification / smoke test / installation / rollback)
//
// Installation is handled in Go rather than scripts because SHA256 verification and smoke tests would need two implementations
// for sh and bat (sha256sum / shasum / certutil), and this is precisely the part that must not fail?installing a binary that
// cannot run would cause the watchdog to relaunch it repeatedly, leaving the user to repair the machine manually.
//
// A complete update involves three process starts:
//
//  1. Old server receives /api/update/apply ? downloads and verifies ? stages artex.new ? exit 75
//  2. Script relaunches old version ? Bootstrap finds artex.new ? verifies + smoke tests ? installs ? exit 75
//  3. Script relaunches the new version ? Bootstrap records an attempt ? clears the marker after successful startup
//
// Any failure falls back to the old version: at step 2, failed verification deletes the staged binary and continues with the old version;
// at step 3, if startup fails three times before the marker is cleared, artex.old is restored automatically.
package selfupdate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ExitRestart is the exit code (EX_TEMPFAIL) meaning "ask the watchdog to restart me." The launcher immediately retries
// without crash backoff. 0 means the user stopped normally (the launcher exits its loop); all other codes count as crashes.
const ExitRestart = 75

// maxAttempts is the number of startup attempts allowed after installation. Each startup increments the counter; surviving
// settleDelay clears the marker. If startup crashes maxAttempts times, the new version cannot run and is rolled back automatically.
const maxAttempts = 3

// Paths contains all files involved in an update, kept together in the **executable's directory**.
// CWD is deliberately avoided: service working directories can be / or any other path, and using CWD could place staged files
// elsewhere and break the installation process.
type Paths struct {
	Dir     string // Directory containing the executable
	Current string // Currently running binary      artex      / artex.exe
	New     string // Staged new version             artex.new  / artex.new.exe
	Sum     string // New version SHA256 (hex)       artex.new.sha256 / artex.new.exe.sha256
	Old     string // Previous version backup        artex.old  / artex.old.exe
	Marker  string // Update state marker             artex.upgrade.json
}

// ResolvePaths derives all update paths from the current executable.
//
// On Windows, .new/.old must also have the .exe suffix or smoke testing and execution after installation will fail,
// so strip the extension first and then append the suffix to keep naming symmetric across platforms.
func ResolvePaths() (Paths, error) {
	exe, err := os.Executable()
	if err != nil {
		return Paths{}, fmt.Errorf("locating executable: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)
	name := filepath.Base(exe)
	ext := filepath.Ext(name) // ".exe" on Windows; usually empty on Unix
	stem := strings.TrimSuffix(name, ext)

	join := func(suffix string) string { return filepath.Join(dir, stem+suffix+ext) }
	return Paths{
		Dir:     dir,
		Current: exe,
		New:     join(".new"),
		Sum:     join(".new") + ".sha256",
		Old:     join(".old"),
		Marker:  filepath.Join(dir, stem+".upgrade.json"),
	}, nil
}

// marker records the progress of an installation so a failed new version can trigger automatic rollback.
type marker struct {
	From     string `json:"from"`     // Version before update
	To       string `json:"to"`       // Target version
	Attempts int    `json:"attempts"` // Startup attempts since installation
	StagedAt int64  `json:"staged_at"`
}

func readMarker(path string) (marker, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return marker{}, false
	}
	var m marker
	if json.Unmarshal(b, &m) != nil {
		return marker{}, false
	}
	return m, true
}

func writeMarker(path string, m marker) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// cleanStaged removes staged files. Installation success, verification failure, and user cancellation all use it to prevent a leftover
// artex.new from being tried again on the next startup.
func cleanStaged(p Paths) {
	_ = os.Remove(p.New)
	_ = os.Remove(p.Sum)
}

// CompareVersions compares two version numbers and returns -1/0/1 (a<b / a==b / a>b).
// ok=false means at least one version is not comparable (for example, a local development build "dev" or
// a version from git describe such as "0.3.7-2-gabc1234-dirty"). In that case the caller should disable one-click updates,
// or a development build could be "upgraded" to a stable release, overwriting uncommitted changes.
func CompareVersions(a, b string) (int, bool) {
	av, aok := parseVersion(a)
	bv, bok := parseVersion(b)
	if !aok || !bok {
		return 0, false
	}
	for i := range 3 {
		if av[i] != bv[i] {
			if av[i] < bv[i] {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}

// parseVersion parses a version in "v0.3.7" / "0.3.7" format into [3]int.
//
// Only clean three-part versions are accepted: for non-tag builds, build.sh uses git describe to produce
// suffixed versions such as "0.3.7-2-gabc1234". They must be considered incomparable rather than treated as
// 0.3.7; otherwise a development build could be incorrectly considered "up to date" or overwritten by a stable release.
func parseVersion(s string) ([3]int, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "v")
	if s == "" {
		return [3]int{}, false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

// InDocker reports whether the process is running in a container. Updates in Docker modify the container writable layer,
// so `docker compose up -d` recreates the container with the image's version?this is expected behavior
// (the user would be pulling a new image anyway), but the frontend should explain this clearly.
func InDocker() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	b, err := os.ReadFile("/proc/1/cgroup")
	if err != nil {
		return false
	}
	s := string(b)
	return strings.Contains(s, "docker") || strings.Contains(s, "containerd")
}
