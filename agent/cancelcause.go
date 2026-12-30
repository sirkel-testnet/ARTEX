package agent

import (
	"context"
	"errors"
	"fmt"
)

// AbortCause names why an agent run's context was cancelled. Every cancellation
// site should attach one so the activity trace can report the real initiator.
type AbortCause struct {
	Code  string
	Short string
	Text  string
}

func (c *AbortCause) Error() string { return c.Text }

func cause(code, short, text string) *AbortCause {
	return &AbortCause{Code: code, Short: short, Text: text}
}

// Causef builds a cause that includes runtime-specific detail.
func Causef(code, short, format string, args ...any) *AbortCause {
	return &AbortCause{Code: code, Short: short, Text: fmt.Sprintf(format, args...)}
}

var (
	// Task-level execution context.
	AbortPausedByUser = cause("paused_by_user", "User paused the task",
		"The user paused the task via the task control API (POST /api/tasks/{id}/control, action=pause). This Planner/Worker run was actively cancelled; intents that were running will be returned to the frontier (open) and will be claimed again and executed from scratch after the task is resumed.")
	AbortPausedByOrchestrator = cause("paused_by_orchestrator", "Orchestration Agent paused the task",
		"The orchestrator Agent called the pause_task tool to pause this task. This Planner/Worker run was actively cancelled; running intents will be returned to the frontier (open) and re-executed after resuming")
	AbortTaskDeleted = cause("task_deleted", "Task deleted",
		"The task is being deleted (DELETE /api/tasks/{id}); the deletion barrier has cancelled the task's running Planner, Worker, and main Agent; this run's results will no longer be used")
	AbortPausedOnReload = cause("paused_on_reload", "Backend restored the task's paused state",
		"On backend startup, task pause was restored from the state persisted in the database. This run was cancelled; normally there are no running Agents during the restore phase")
	AbortGoalMet = cause("goal_met", "Planner determined the task goal has been achieved",
		"The planner determines the task goal has been achieved and sets the task to done, then cancels Workers still running; these intents are marked as stopped rather than failed")
	AbortSettleDrainTimeout = cause("settle_drain_timeout", "The wait time for task timeout wrap-up has been exhausted",
		"After the task reaches timeout, it waits for running Workers to gracefully finish, but the 90-second drain grace period is still insufficient, so a hard cancel is performed; the intent will be marked exhausted, and facts and assets already written during the wrap-up phase will be retained")

	// Per-work context.
	AbortKilledByPlanner = cause("killed_by_planner", "The planner terminated this intent",
		"The planner called kill_work and actively terminated this intent, which usually means the direction went off track or there is no further value in continuing; the intent will be marked stopped and will not be automatically re-claimed")
	AbortWorkPausedByUser = cause("work_paused_by_user", "The user paused this Worker intent",
		"The user paused the running Worker. This call was canceled, and the intent changed to paused; all registered intents, facts, findings, and activity records are retained, and execution restarts from the beginning after resuming.")
	AbortWorkCancelledByUser = cause("work_cancelled_by_user", "The user deleted this Worker intent",
		"The user deleted the running Worker. This call was cancelled; after the Worker exits the write region, the server handles that intent according to the deletion mode selected by the user—soft delete only marks it as deleted and retains all outputs, while hard delete cascades to remove that intent and downstream nodes supported solely by it.")
	AbortWorkFinished = cause("work_finished", "Worker has ended normally and released context",
		"Worker has ended normally; the engine releases its context resources in detachWork. This is not a run interruption; if it appears in an interruption message, it means a race occurred between cancellation and teardown events")
	AbortPausedRaceGuard = cause("paused_race_guard", "Reject starting new runs while task is paused",
		"When the task is paused, the engine refuses to issue new execution context, to prevent a race between claim and pause from causing the Worker to continue starting; claimed intents are returned to the frontier.")

	// Main Agent and standalone conversation contexts.
	AbortChatStoppedByUser = cause("chat_stopped_by_user", "User stopped this turn of the conversation",
		"User clicked Stop, actively aborting this round's main Agent or session Agent run. Activity records already produced are retained; you can continue by sending the next message")
	AbortChatPausedWithTask = cause("chat_paused_with_task", "Task paused and aborted the main Agent conversation",
		"When the user pauses the task, the running main Agent conversation is also cancelled in sync. Activity records already produced are kept; resuming the task will not automatically replay this round's messages")
	AbortChatTurnFinished = cause("chat_turn_finished", "This conversation round ended normally and released context",
		"This round of conversation has ended normally; the server is releasing the context resources for this round. This is not an interruption; if it appears in an interruption message, the cancellation and finalization events raced.")

	// Process-level and per-run hard backstop.
	AbortShutdown = cause("shutdown", "Backend process is shutting down",
		"Backend process received SIGINT or SIGTERM; restarting, updating, or shutting down. All running Agents will be cancelled; leftover running intents after restart will be reset to open and re-executed")
	AbortRunHardTimeout = cause("run_hard_timeout", "The hard timeout fallback for a single run has been triggered",
		"A single run exceeding the soft wall-clock budget plus extra grace means a model request or some tool did not return for a long time, preventing normal turn-boundary wrap-up from executing. Focus on the last unreturned tool call before the interruption")
)

// AbortReason resolves the named cause attached to a cancelled run context.
func AbortReason(ctx context.Context) (code, short, text string, ok bool) {
	c := context.Cause(ctx)
	if c == nil {
		return "", "", "", false
	}
	var ac *AbortCause
	if errors.As(c, &ac) {
		return ac.Code, ac.Short, ac.Text, true
	}
	switch {
	case errors.Is(c, context.DeadlineExceeded):
		return "deadline_exceeded", "Upstream context reached deadline",
			"Upstream context reached deadline, but the setter did not attach a named cause via WithTimeoutCause: " + c.Error(), true
	case errors.Is(c, context.Canceled):
		return "canceled_no_cause", "The canceling party did not attach a named reason",
			"The upstream context was cancelled, but the canceller did not attach a named cause via context.WithCancelCause; please register the cause in agent/cancelcause.go and wire it into that cancellation point", true
	default:
		return "other", firstLine(c.Error(), 80), c.Error(), true
	}
}
