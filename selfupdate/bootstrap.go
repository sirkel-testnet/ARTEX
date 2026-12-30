package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"
)

// smokeEnv makes child processes launched for smoke tests skip Bootstrap directly.
//
// Strictly speaking, this is not necessary: os.Executable() in the child process is artex.new, so all derived paths
// have a .new prefix and cannot touch the actual update files. But relying on this coincidence is fragile;
// an explicit short-circuit is clearer and avoids an unnecessary disk probe by the child process.
const smokeEnv = "ARTEX_SELFUPDATE_SMOKE"

// Action is an instruction from Bootstrap to main.
type Action int

const (
	// Continue: start the server normally.
	Continue Action = iota
	// Restart: exit immediately with ExitRestart so the watchdog script relaunches the process.
	Restart
)

// State describes the update status during this startup, so /api/update/check can tell the frontend whether
// "the previous update succeeded or was rolled back."
type State struct {
	Pending     bool   // Installation has not yet been confirmed stable
	RolledBack  bool   // Automatic rollback was just performed during this startup
	FailedStage bool   // Staged binary failed verification/smoke test and was discarded
	Detail      string // A user-facing explanation
}

// Bootstrap runs at the very start of main and must be called before listening on any port or opening the database.
//
// Three scenarios:
//
//  1. Staged file artex.new exists ? verify + smoke test; install and request restart if successful, otherwise discard and run old version
//  2. Only marker file remains   ? installation just completed; count an attempt and roll back after enough consecutive failures
//  3. Neither exists             ? normal startup
func Bootstrap() (Action, State) {
	if os.Getenv(smokeEnv) != "" {
		return Continue, State{}
	}
	p, err := ResolvePaths()
	if err != nil {
		log.Printf("[update] Bootstrap skipped: %v", err)
		return Continue, State{}
	}

	if _, err := os.Stat(p.New); err == nil {
		return applyStaged(p)
	}

	m, ok := readMarker(p.Marker)
	if !ok {
		return Continue, State{}
	}
	return confirmOrRollback(p, m)
}

// applyStaged handles the "staged file exists" scenario: install if verification passes, discard otherwise.
//
// This is the only place in the entire update flow that overwrites the executable, and it is the final gate?the smoke test catches
// issues such as a corrupted download, wrong architecture, or missing dynamic libraries. If an unstartable binary gets through,
// the watchdog will relaunch it endlessly, and Go code never gets a chance to run, making automatic rollback impossible.
func applyStaged(p Paths) (Action, State) {
	m, _ := readMarker(p.Marker)

	if err := verifyStaged(p); err != nil {
		log.Printf("[update] Staged version failed verification and was discarded; continuing with current version: %v", err)
		cleanStaged(p)
		_ = os.Remove(p.Marker)
		return Continue, State{FailedStage: true, Detail: "New version failed verification and was discarded: " + err.Error()}
	}

	if err := swap(p); err != nil {
		log.Printf("[update] Installation failed; continuing with current version: %v", err)
		cleanStaged(p)
		_ = os.Remove(p.Marker)
		return Continue, State{FailedStage: true, Detail: "Installation failed: " + err.Error()}
	}

	// Installation succeeded. Keep the marker so the next startup (running the new version) can confirm stability.
	m.Attempts = 0
	if m.StagedAt == 0 {
		m.StagedAt = time.Now().Unix()
	}
	if err := writeMarker(p.Marker, m); err != nil {
		log.Printf("[update] Failed to write update marker (automatic rollback unavailable): %v", err)
	}
	log.Printf("[update] Installed version %s; exiting to restart (exit %d)", orUnknown(m.To), ExitRestart)
	return Restart, State{Pending: true}
}

// confirmOrRollback handles startup after installation: count attempts and restore the old version if the limit is exceeded.
//
// The count increments only after Go code starts running, so it covers failures that can execute but crash during initialization
// (incompatible configuration, occupied port, failed DB migration). Failures that prevent exec are caught by the pre-install
// smoke test; together these cover both cases.
func confirmOrRollback(p Paths, m marker) (Action, State) {
	m.Attempts++
	if m.Attempts > maxAttempts {
		if err := rollback(p); err != nil {
			// If rollback itself fails, do not restart again or we would enter an infinite restart loop. Remove the marker
			// and let the process start in its current state?if it cannot start, at least the user can see the cause in the logs.
			log.Printf("[update] New version failed to start %d consecutive times, and rollback failed: %v", maxAttempts, err)
			_ = os.Remove(p.Marker)
			return Continue, State{Detail: "New version failed to start and rollback failed: " + err.Error()}
		}
		log.Printf("[update] New version failed to start %d consecutive times; rolled back to %s, exiting to restart (exit %d)",
			maxAttempts, orUnknown(m.From), ExitRestart)
		_ = os.Remove(p.Marker)
		return Restart, State{RolledBack: true, Detail: fmt.Sprintf("New version failed to start; rolled back to %s", orUnknown(m.From))}
	}
	if err := writeMarker(p.Marker, m); err != nil {
		log.Printf("[update] Failed to update update marker: %v", err)
	}
	log.Printf("[update] Starting new version (attempt %d/%d); update will be confirmed after stable runtime",
		m.Attempts, maxAttempts)
	return Continue, State{Pending: true}
}

// Settle confirms that the new version has run stably and clears the update marker.
//
// Called by main after the HTTP listener starts, after a delay: only surviving this period counts; otherwise the marker remains
// and the next startup increments the attempt count until rollback is triggered.
func Settle() {
	p, err := ResolvePaths()
	if err != nil {
		return
	}
	settle(p)
}

func settle(p Paths) {
	if _, ok := readMarker(p.Marker); !ok {
		return // Not a startup after an update; nothing to do
	}
	if err := os.Remove(p.Marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("[update] Failed to clear update marker: %v", err)
		return
	}
	log.Printf("[update] New version is stable; update complete (previous version retained as %s)", p.Old)
}

// SettleDelay is the runtime required to determine that the "new version has survived."
const SettleDelay = 30 * time.Second

// verifyStaged verifies a staged file by checking its SHA256 and then actually launching it once.
func verifyStaged(p Paths) error {
	want, err := os.ReadFile(p.Sum)
	if err != nil {
		return fmt.Errorf("reading checksum: %w", err)
	}
	got, err := fileSHA256(p.New)
	if err != nil {
		return fmt.Errorf("calculating checksum: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(string(want)), got) {
		return errors.New("SHA256 mismatch (download corrupted or tampered with)")
	}
	return smokeTest(p.New)
}

// smokeTest launches the new binary with -h to confirm that it can actually execute on this system.
// This catches many issues, including truncated downloads, wrong architecture (exec format error), and missing dependencies.
func smokeTest(bin string) error {
	if err := os.Chmod(bin, 0o755); err != nil {
		return fmt.Errorf("setting executable permissions: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, bin, "-h")
	cmd.Env = append(os.Environ(), smokeEnv+"=1")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return errors.New("smoke test timed out (new binary did not respond)")
	}
	if err != nil {
		snippet := strings.TrimSpace(string(out))
		if len(snippet) > 300 {
			snippet = snippet[:300] + "…"
		}
		return fmt.Errorf("smoke test failed: %v: %s", err, snippet)
	}
	return nil
}

// swap replaces the current binary with the staged new version.
//
// Both Unix and Windows allow renaming a running executable (Windows forbids deleting and overwriting it,
// but not renaming it), so no platform-specific handling or self-shutdown is needed here.
func swap(p Paths) error {
	// Windows rename does not overwrite an existing target, so remove the .old backup left by the previous update first.
	if err := os.Remove(p.Old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("cleaning up old backup %s: %w", p.Old, err)
	}
	if err := os.Rename(p.Current, p.Old); err != nil {
		return fmt.Errorf("backing up current version: %w", err)
	}
	if err := os.Rename(p.New, p.Current); err != nil {
		// Installation failed after the current version was moved; restore it unchanged or the next startup will have no executable.
		if rerr := os.Rename(p.Old, p.Current); rerr != nil {
			return fmt.Errorf("installing new version failed (%v), and restoring current version failed: %w", err, rerr)
		}
		return fmt.Errorf("installing new version: %w", err)
	}
	_ = os.Remove(p.Sum)
	return nil
}

// rollback restores the old version backed up by swap.
func rollback(p Paths) error {
	if _, err := os.Stat(p.Old); err != nil {
		return fmt.Errorf("no rollback backup available at %s: %w", p.Old, err)
	}
	// Move the unstartable new version to .failed for investigation instead of deleting it.
	failed := p.Current + ".failed"
	_ = os.Remove(failed)
	if err := os.Rename(p.Current, failed); err != nil {
		return fmt.Errorf("moving failed version aside: %w", err)
	}
	if err := os.Rename(p.Old, p.Current); err != nil {
		return fmt.Errorf("restoring old version: %w", err)
	}
	return nil
}

// Rollback implements /api/update/rollback: manually restore the previous version.
// It only swaps binaries; restart is still handled by the watchdog script (the caller then exits with ExitRestart).
func Rollback() error {
	p, err := ResolvePaths()
	if err != nil {
		return err
	}
	if _, err := os.Stat(p.Old); err != nil {
		return errors.New("No previous version is available to roll back to (" + p.Old + " does not exist)")
	}
	cleanStaged(p)
	if err := smokeTest(p.Old); err != nil {
		return fmt.Errorf("previous version cannot execute; refusing to roll back: %w", err)
	}
	// Swap the current version and backup so another rollback remains possible.
	tmp := p.Current + ".swap"
	_ = os.Remove(tmp)
	if err := os.Rename(p.Current, tmp); err != nil {
		return fmt.Errorf("moving current version aside: %w", err)
	}
	if err := os.Rename(p.Old, p.Current); err != nil {
		_ = os.Rename(tmp, p.Current)
		return fmt.Errorf("installing previous version: %w", err)
	}
	if err := os.Rename(tmp, p.Old); err != nil {
		log.Printf("[update] Failed to clean up backup after rollback (does not affect runtime): %v", err)
	}
	_ = os.Remove(p.Marker)
	return nil
}

// HasBackup reports whether a previous version is available for rollback, so the frontend can decide whether to show the rollback button.
func HasBackup() bool {
	p, err := ResolvePaths()
	if err != nil {
		return false
	}
	_, err = os.Stat(p.Old)
	return err == nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func orUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "unknown version"
	}
	return s
}
