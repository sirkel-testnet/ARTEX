package agent

import (
	"log"
	"path/filepath"

	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/noaadapter"
)

// noaWarn returns a diagnostics sink tagging non-fatal noa messages with the
// session, routed through the package logger (agents have no per-instance one).
func noaWarn(session string) func(string) {
	return func(msg string) { log.Printf("[noa] %s: %s", session, msg) }
}

// noa is the "model-driven context compression" mechanism introduced in norma v0.4.0, provided as a platform experimental feature by the user in
// Toggle in system settings. It is mutually exclusive with built-in compaction: noaadapter.Enable is the only entry point, attached once
// Context compactor (Compactor), Compress tool, and three persistent prompt sections; disabled unless Enable is called
// (Built-in compaction works as usual). The switch is resolved by the noaEnabledFn injected per agent, read on each run
// once, so switching only affects runs started afterward; no need to rebuild the agent.

// enableNoa wires noa into opts when the parser reports it enabled. archiveRoot is the persistent base directory for compressed raw text.
// (uses the global workDir; all agents are stored uniformly under <workDir>/noa, not scattered by task/intent directory), sessionID
// Name the archive subdirectory under it (globally unique, so no conflicts within the same base directory).
//
// noa is an experimental feature: integration failure must not interrupt real tasks. On error, report via onWarn and fall back to built-in compression.
// Clear opts.Compaction on successful enable, to avoid agentcore warning about "two context managers set at the same time".
func enableNoa(opts *agentcore.Options, enabled func() bool, archiveRoot, sessionID string, onWarn func(string)) {
	if enabled == nil || !enabled() {
		return
	}
	if opts.OnWarn == nil {
		opts.OnWarn = onWarn
	}
	if err := noaadapter.Enable(opts, noaadapter.Options{
		ArchiveBaseDir: filepath.Join(archiveRoot, "noa"),
		SessionID:      sessionID,
		OnWarn:         onWarn,
	}); err != nil {
		if onWarn != nil {
			onWarn("Failed to enable noa compression, falling back to built-in compression:" + err.Error())
		}
		return
	}
	// Compactor overrides Compaction, but when both coexist agentcore warns every time; explicitly clear it.
	opts.Compaction = nil
}
