# Changelog

Important changes to this project are recorded in this file, following the format of [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/).

## [Unreleased]

## [0.3.15] - 2026-10-07

### Interception

#### Added

- **Added a built-in interception rule for deletion-style endpoint paths**: Previously, the built-in destructive HTTP rule only recognized the DELETE **method**, while most applications allow deletion through GET/POST, so calls such as `curl 'http://t/api/user/delete?id=1'` could actually delete target data. A `deny` rule now covers `/delete /del /remove /unlink /erase /destroy` (the verb must be followed by a separator, so `/delivery`, `/details`, and `/delta` are not incorrectly blocked). Existing installations receive the rule after upgrading; it can be disabled or deleted under “System → Command Interception.”
- **Token usage for model fallback approvals can now be viewed separately**: Approval calls previously had no independent usage attribution, so their cost could only be guessed. They are now metered separately. A usage card has been added below the “Model Fallback Approval” switch in “System → Command Interception,” with cumulative counts for calls, input, output, cache reads, and cache writes, plus a mini bar chart of daily usage over the last 30 days.

### Vulnerability Notifications

#### Added

- **Vulnerability discoveries can now be sent to IM**: Added a “System → Notification Push” page that can send scan findings through six channels: **DingTalk, Feishu, WeCom, generic Webhook, Telegram, and email**. Any number of instances of each type can be configured, each with independent enablement, rate limits, and filtering rules.
- **Push timing supports real-time and digest modes**: Real-time mode sends each matching item immediately. Digest mode combines items into one message at a global interval (30 minutes by default), with the new-item count and severity distribution at the top. To send “critical items in real time, everything else as a digest,” configure two separate channels.
- **Filtering rules support four dimensions**: Minimum severity, task/asset scope, included and excluded vulnerability-type keywords (exclusions take priority), and whether to receive remediation-status changes (off by default). Messages include a “View details” button; its destination is controlled by the global “Callback URL” setting, and the button is omitted when that setting is empty.
- **Delivery history and manual resend**: Lists each delivery’s status, attempt count, failure reason, and channel; filter by channel and status. Failed items can be resent with one click (resending resets the retry count).
- **Channel credentials are masked when echoed back**: Webhook URLs, signing secrets, Bot Tokens, SMTP passwords, and similar values are returned only as masked values with a suffix hint. Submitting the unchanged masked value means “do not modify”; clearing the input deletes the field.

#### Fixed

> This section records the results of a security audit after the initial feature implementation. Each issue was reproduced, fixed, and covered by a regression test.

- **Fixed a mask bypass that allowed changing the destination while retaining credentials (critical)**: Configuration merging preserved every database value for keys not mentioned in the request. Thus, changing only the destination while omitting credentials could silently cause the server to send stored real credentials to any address. Now, once the destination changes, every credential field must be explicitly addressed: provide a new value or explicitly leave it empty to indicate it is no longer needed.
- **Fixed zero escaping of untrusted content in Markdown-based channels**: Vulnerability titles and summaries come from model output, and asset URLs come from scan results. A crafted title could render as a clickable external link in DingTalk / WeCom / Feishu; image syntax could cause the client to fetch an image and expose the reader’s IP. Content is now normalized to a single line and Markdown metacharacters escaped at each channel’s rendering boundary, rather than in a shared title helper.
- **Fixed the SSRF surface in delivery destinations**: Loopback, internal-network, and cloud metadata addresses were previously all reachable, and the first 200 bytes of an error response were stored in `last_error` and displayed in delivery history, creating a semi-blind read primitive. Protection is now enforced at the **dialing stage**, including against DNS rebinding, and cross-host redirects are rejected. Loopback and link-local destinations require explicit `ARTEX_NOTIFY_ALLOW_LOCAL=1`; RFC1918 private addresses remain permitted (self-hosted SMTP relays are common on internal networks).
- **Fixed push credentials leaking through error messages**: DingTalk’s `access_token`, WeCom’s `key`, and Telegram’s bot token are in URLs. On delivery failure, the complete URL previously flowed into `last_error`, delivery history, server logs, and frontend messages. These values are now consistently redacted; only `scheme://host` and the underlying cause are retained.
- **Fixed digest truncation silently marking the entire batch delivered and losing omitted items**: Vulnerabilities cut from a message appeared neither in the message nor in a failure list, while delivery history showed success. Items are now packed as **whole records**, and only those included in the message are marked delivered. Remaining items are queued for the next message without consuming retry attempts, and the message header states how many items will continue in the next one.
- **Fixed a typo in the minimum-severity threshold silently disabling filtering**: When `min_severity` contained a typo such as `hgih`, the unknown severity had ordinal 0, making the condition always true. Users expecting only critical findings could receive every vulnerability. Values are now validated on write, and available choices are listed.
- **Fixed `rate_per_min = 0` (unlimited) being unreachable**: The database-writing layer silently replaced explicit zero with the default, so operators who thought they had removed rate limiting were still limited. The default is now applied at the API layer only when the field is omitted.
- **Fixed digest channels bypassing the token bucket entirely**: `rate_per_min` previously had no effect in digest mode. The number of claimed items is now constrained by both the current allowance and an in-memory upper bound.
- **Fixed failure handling using the batch’s maximum attempt count and causing new deliveries to fail with old ones**: An old delivery that had already been retried twice could cause all new deliveries in the same batch to be marked failed, permanently losing new findings without even one retry. Decisions are now made per item.
- **Fixed deliveries with unparseable snapshots in digest batches being silently marked successful**: Such items were skipped during rendering but counted as successful with the rest of the batch. They now explicitly fail with a reason.
- **Fixed the number of deliveries per channel per round exceeding the lease duration**: In multi-instance deployments, rows whose leases expired could be claimed again, sent twice, and have their attempt count incremented twice. The per-round limit is now derived from the lease and per-send timeout, with assertions locking in the relationship between these constants.
- **Fixed Telegram truncation splitting HTML entities**: Truncation avoided cutting in the middle of a tag but not an entity fragment such as `&amp`, which could cause the parser to reject the **entire** message. Both are now avoided.
- **Fixed the email channel treating transient SMTP failures as permanent**: Greylisting responses such as `450` are temporary rejections that should be retried later, but were previously treated as terminal failures. Servers using greylisting could therefore fail every push on its first attempt. Responses are now classified by their leading digit: 4xx is retryable, 5xx is permanent.
- **Fixed nested submissions storing mask literals in the database as real values**: Object-valued fields such as `webhook.headers` can only be masked or submitted as a whole. A mask sentinel inside the object was treated as a real value and silently broke authentication. Such submissions are now explicitly rejected.

#### Design Notes

- **The vulnerability-writing transaction performs a single blind INSERT**: `notification_events` and the vulnerability are written in the same transaction, guaranteeing atomic consistency on commit. This INSERT deliberately does not read the channel table or run user filtering rules, and is wrapped in a `SAVEPOINT`; otherwise, one misconfigured filter could abort the transaction and prevent a critical vulnerability from being stored.
- **Deliveries are claimed with leases, not long-running transactions**: After `FOR UPDATE SKIP LOCKED` claims a row, it is marked `sending` and `next_attempt_at` is moved into the future as a lease. No database lock is held during delivery. Rows left behind by a crashed process are reclaimed after lease expiration, self-healing without infinite retries.
- **Rate limiting does not consume retry budget**: The token bucket is used to calculate this round’s capacity before rows are claimed. Reversing the order would count rate-limited deliveries as attempts; the retry budget could be exhausted by waiting alone, causing failure.

### Test Infrastructure

#### Fixed

- **Fixed permanent asset residue caused by the cleanup order in the company ICP association test**: `defer d.Close()` ran on function return before `t.Cleanup`, so every cleanup statement ran against an already closed connection; its errors were discarded, leaving test assets and companies permanently in the database and causing unrelated asset-count assertions to fail. Connection closing now also uses `t.Cleanup` and is registered first, and cleanup failures are made visible.

### Traffic

#### Added

- **Traffic list supports content search, path / status-code / length filters, and column sorting**: The filter row can filter by **response content** (using the full-text index), **path**, **status code** (exact value or a bucket such as `2xx`), and **response-length range**. Headers can sort by time, status code, and response length; sorting preference is stored locally. Two indexes have been added and are applied automatically after existing installations upgrade. The Agent tool’s query contract is unchanged.
- **Added “Clear All” to the traffic list**: Deletes all traffic records at once (regardless of the current filters) and removes historical host directories no longer tracked by the index. After clearing, it also runs a full compaction and reports the actual space reclaimed. Traffic evidence already attached to vulnerabilities is stored in a separate evidence database and is unaffected.

#### Fixed

- **Fixed disk space not being reclaimed after deleting traffic**: The index database was created without `auto_vacuum`, so the file never shrank; the full-text index also used `contentless_delete`, where `DELETE` only writes tombstones without reclaiming original postings. Deleting traffic could therefore make the index larger (measured: 6 MB of captured body → 16 MB index, still 16 MB after deleting everything). New index databases now enable `auto_vacuum=incremental`; after each deletion, full-text index merging and incremental reclamation run in the background in chunks, gradually returning space to the system (104 KB in the same scenario). Write locks are released between chunks, so traffic recording is not blocked.

> Upgrade note: `auto_vacuum` can only be set when a database is created, so **existing installations’ index databases remain in the old mode**; incremental reclamation is a no-op on them (a notice is printed at startup). After upgrading, tombstone growth is stopped; reclaim already occupied space once with “Clear All,” which converts the database to incremental reclamation mode. Routine deletions then work automatically.

### LLM

#### Fixed

- **Fixed custom session headers not taking effect in the “one-shot LLM call” path**: Goal decomposition (round 0) and cold-node compression are one-shot calls without a transcript store, so their context had no session ID and the gateway could not read the header. On endpoints such as opencode zen that return 400 when the header is missing, this appeared as “round 0 fails, but subsequent planner rounds work normally.” Both paths now explicitly attach a session ID stable per exploration, and token usage can now be correctly attributed to the relevant exploration (it was previously not recorded at all).

### Tools

#### Fixed

- **Fixed output truncation not taking effect for MCP and custom tools, allowing large results to overflow context**: MCP tool responses were not truncated at all. HTTP-style custom tools received an empty tool context and therefore always used a hard-coded 6000-character limit rather than the session setting. Both paths now use `actool.Capture`: truncate according to the session’s `MaxOutputChars` (default 30000), and, when `ToolOutputDir` is configured, spill full output to disk and leave only the opening excerpt and file pointer in the message.
- **Upgraded norma to v0.4.3**: The harness uniformly executes `CaptureOnce`, so no tool (including future additions) can overflow context because truncation was forgotten.

### Deployment

#### Fixed

- **Fixed the activity stream failing to connect behind a reverse proxy**: The SSE address was unconditionally assembled as `${hostname}:8787`. With deployments reverse-proxied on 443, the page loaded from `https://domain/` while SSE pointed to port 8787, which was not open to the public, causing repeated reconnects. Behavior now depends on `NODE_ENV`: production defaults to same-origin; only `next dev` retains `:8787` to bypass Next.js buffering of SSE. `NEXT_PUBLIC_SSE_BASE` remains available to override it. Reverse-proxy deployment instructions were added to the README.

### Discoveries

#### Fixed

- **Fixed the asset list overflowing without a scrollbar in the “By Asset” view**: The outer card had only `max-height` and no definite height, so the scroll viewport’s percentage height could not be resolved. With many assets the list either broke out of the card or was clipped and could not scroll. The height limit is now applied directly to the asset tree’s native scroll container and adapts to the window height.

### Database

#### Fixed

- **Set a connection-pool limit**: `database/sql` does not limit the number of connections an application may open by default. When the pool has no idle connections, it opens more unconditionally until PostgreSQL’s `max_connections` (100 by default) rejects them. The pool is now capped at 32; excess queries wait for an idle connection, making the system slower under the same load rather than returning errors. If `max_connections` has been lowered, lower this limit accordingly.
- **Improved connection reuse**: The default `MaxIdleConns` is 2; connections beyond two are closed as soon as they are used, requiring another TCP and PostgreSQL authentication handshake on the next request. The idle limit now matches the total limit, with a 30-minute connection lifetime and 5-minute idle eviction so the pool naturally replaces long-lived bad connections.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.14] - 2026-09-24

### Task List

#### Added

- **Added a “Vulnerabilities” column to the task list**: Counts are grouped by severity and displayed as Critical / High / Medium / Low; nonzero levels are colored by severity, making the scale and distribution of findings immediately visible for each task.

#### Changed

- **Narrowed the “Description / Target” columns**: Long content is truncated with the full text available on hover, reducing the horizontal space occupied by long text in the list.

### Exploration Graph and Planning Overview

#### Changed

- **Streamlined the planning overview (`graph_overview`) and set item limits for each list**: Recent facts, completed intents, pending intents, cold-zone digests, and confirmed vulnerability details now use “latest window + count fallback”; omitted items can be queried as needed. This substantially reduces LLM context per round and prevents context growth in long tasks (the cold zone in related-task overviews is limited too).

#### Fixed

- **Removed reverse duplicate edges between digests and findings in the exploration graph after collapsing cold nodes**.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.13] - 2026-09-19

### Asset Interception

#### Added

- **Added global asset interception rules (blocklist)**: Supports exact and fuzzy matching for domains / IPs / URLs and CIDR ranges, with create, read, update, delete, enable, and disable operations. The management page is under “System → Asset Interception.” Fuzzy rules for government (`.gov` / `.gov.cn`) and education (`.edu` / `.edu.cn`) websites are built in by default.
- **Integrated asset interception into the execution chain**: Before issuing an intent (`add_intent`) or inserting an asset (`insert_assets`), the Agent checks the target asset. Blocked intents are not issued and blocked assets are not inserted; the Agent receives the asset details and reason for interception.
- **Added task-level block / allow (allowlist) rules**: Independent of global rules and effective only for the current task. Evaluation order is “block first, then allow”: a block match denies the operation; if no block matches but allow rules are configured and none match, testing is not allowed. The allowlist is not active when no allow rules are configured. Rules can be entered when creating a task or created, updated, deleted, enabled, and disabled under “Overview” in task details.
- **Task templates support preset categories and task-level block / allow rules**: Templates can save a task category and a set of task-level rules, which are included in the new-task form when the template is applied.

### Action Review

#### Fixed

- **Tightened the model-judge output protocol to reduce false approvals caused by truncation**: The decision explanation (`comment`) limit was lowered from 500 Chinese characters to 120, and output is now required to contain “JSON only, without a preface or code block.” This prevents a decision truncated by `MaxTokens` from becoming unparsable and consequently being allowed by the model-failure policy (fail-open).

### Task Archiving

#### Fixed

- **Skip symbolic links during archiving instead of failing the entire archive**: The archive format supports only regular files and directories end to end. Previously, any symbolic link in the working directory caused the entire task archive to fail. Such links are now skipped and logged; other files are archived normally (links are not followed and the directory tree is not escaped).

### Accounts and Compliance

#### Added

- **Added a “Terms of Use and Disclaimer” dialog before login**: Users must check the consent box before logging in.

### License and Dependencies

#### Changed

- **The project adopted the AGPL-3.0 open-source license**, and the README’s license and disclaimer information was expanded.
- **Upgraded norma to v0.4.1**.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.12] - 2026-09-17

### Exploration Activity Feed

#### Added

- **Added an “Exploration Activity Feed” to task details** (#144): Presents task exploration nodes (root / goal / intent / fact / vulnerability / hint / compaction) as a chronological timeline. Supports type filters, keyword search, ascending/descending order, pagination, and automatic refresh. When on the first page with newest items first, it acts as a live view and refreshes each round. When the user leaves that position, it accumulates an unread count without interrupting reading; “N new updates · Return to latest” returns to the newest items in one click. Items are grouped by day so that pages in long-running tasks retain their time context.
- **Displayed each node’s ID on every feed row** (#145), making it easier to compare the feed with the exploration graph and locate a node.
- **Expanded feed node details to show upstream/downstream links and anchored assets** (#147): Expanding a feed item shows upstream (“derived from”) and downstream (“produced by”) relationships. Hovering a related item opens a node card (type / status / source / time / summary / payload excerpt); assets anchored to the node are also listed (type label + identifiable text). Related data is delivered with the feed, so expanding does not trigger extra requests.
- **Feed search supports filtering by node ID** (#150): In addition to “content / source,” the search box matches node IDs. Enter a number or the displayed “#41” form to locate a node exactly.

### Intent Management

#### Added

- **Intent deletion supports “soft delete / hard delete” modes** (#149): Pending, running, and paused intents can all be deleted; a reason is required. Select the deletion mode in the confirmation dialog.
  - **Soft delete (default)**: Marks the intent as “deleted” and stores the reason in a separate field, preserving the intent node, all its outputs, and lineage.
  - **Hard delete**: Physically removes the intent and exclusive descendant nodes supported only by it (cascading along the output / intent chain to the leaves), avoiding orphaned data. Token usage for the deleted intent is retained under its original date. Shared nodes (also referenced by other intents), goals, and task-root facts are preserved. The dialog shows the estimated number of nodes affected by cascading deletion.

  Both modes notify the planner that “the intent was deleted by the user + reason” and trigger replanning.

### Action Review

#### Added

- **Approval records can be filtered by status and decision source** (#139), making it easy to find a target record.

#### Fixed

- **Pending approval requests load independently of historical pagination** (#133): Pending requests are no longer affected by pagination of the history list and remain fully visible while browsing old records.

### Agent

#### Changed

- **Changed the Worker role description to use generic network-security-platform wording** (#138).

#### Fixed

- **Fixed cold-node compression never being triggered**: Connected the Compactor to the task-scoped planner; cold-node compression (`cold-digest`) had never run because it was not wired in, and is now restored.

### Chat

#### Added

- **Chat supports @-referencing multiple record types and scrolling pagination** (#135): Multiple record types can be mentioned in chat, and mention candidates support scrolling pagination.

#### Fixed

- **Constrained long message bubbles to the conversation panel** (#137): Overly long message bubbles no longer overflow the conversation area.
- **Fixed file uploads in a not-yet-created conversation reporting “missing upload file”**: The Composer snapshots the file selection as an array before clearing the input and invoking the callback. Previously, draft mode had to create the conversation asynchronously first; by the time execution resumed, the input-bound `FileList` had been cleared, so the upload lacked its file field and the backend returned 400.

### Traffic

#### Fixed

- **Traffic recording proxy now listens on 127.0.0.1 by default** (#129, #130), preventing an open proxy from being exposed on other network interfaces under the default configuration.

### Web

#### Fixed

- **Fixed the static-export task list page losing the global header**.
- **Added the missing related-traffic mock to the demo vulnerability details page and fixed a blank page**.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)
- [@RuoJi6](https://github.com/RuoJi6)
- [@dingpotian](https://github.com/dingpotian)

## [0.3.11] - 2026-09-15

### Action Review

#### Added

- **Approval records can locate their source** (#125): Clicking “Source” on an approval record returns to the exact tool execution that triggered the approval—opening the original full conversation, automatically paginating to the target position, expanding the command and result inline, and centering it in the scroll area while keeping surrounding messages readable. Automatic repositioning stops when the user scrolls manually. Across regular chat, task Worker, planner, and main-Agent segmented conversations, persistent `tool_use_id` plus task mapping locates the execution precisely (a new index for scoped call IDs was added). Missing, duplicate, or ambiguous associations now produce an explicit notice instead of jumping to another execution. Clear notices are also shown if the conversation was deleted or the task was archived / its records are missing.
- **Approval records support pagination** (#115).

#### Changed

- **Streamlined model-review input** (#124, #125): Model review (the LLM judge after no rule matches) now receives versioned JSON containing only “the complete current tool call + explicitly selected brief context + the local working directory.” Context is limited to real user messages (the current user message in chat / the task’s main-Agent conversation). Workers no longer include intent summaries and inherited context from parent Agents is removed. Planners and automatically triggered sessions do not fabricate user messages. Task descriptions, goals, operation constraints, global exploration state, historical calls, and full Worker intents are no longer attached. They remain available for Agent execution and independent session audits, but are not part of action review. All decisions must return JSON with `decision` / `comment`; the explanation must include “the actual operation, its consequences if successful, and the matched rule.” Instructions in parameters or background context cannot change review policy. The exact input sent to the model is saved along with its fingerprint; old snapshots are retained and version-labeled rather than reconstructed from current data.

#### Fixed

- **Code-fenced model decisions no longer silently allow a command** (#126): If the model’s decision JSON was wrapped in a ``` code block, parsing previously failed and the model-failure policy silently allowed it. Code fences are now stripped before parsing; only if parsing still fails is the configured failure policy used.

### Agent

#### Added

- **Added experimental noa context compression** (norma upgraded to v0.4.0): An experimental feature that can be enabled in system settings; off by default. When enabled, noa (model-driven context compression) takes over context compression for the main Agent, planner, Worker, and chat Agent, replacing the built-in compressor. Original compressed text is archived persistently under `<workDir>/noa/<sessionID>/` (centralized rather than scattered across task directories), with globally unique directories by session ID. If integration fails, it automatically falls back to built-in compression without interrupting real tasks. The setting is read once per run, so changing it affects only subsequently started runs.

#### Fixed

- **Exploration-graph tools now return an error instead of crashing on nil when no task context exists**: Calls to exploration-graph tools outside a task context now return a clear error instead of panicking due to a nil storage reference.

### MCP

#### Added

- **Added support for legacy SSE MCP servers** (#117): Compatible with MCP servers that provide only the older SSE transport.

### Traffic

#### Fixed

- **Traffic search now matches hosts with port awareness** (#114): `traffic_search` includes the port in host matching, preventing records for the same host on different ports from interfering with each other.
- **A failed `traffic_search` description migration no longer interrupts later reporter migrations**: A failure in one migration is isolated and does not affect subsequent migrations.

### Web

#### Changed

- **Added a separator between vulnerability options in the task retest selector** (#122), improving visual clarity.

#### Fixed

- **Fixed the demo task details page crashing entirely**: In mock mode, the task details “Sessions” tab requested `GET /api/tasks/<id>/side-questions` (side-question history), but the mock handler lacked this route. A read fallback treated any path ending in “s” as a collection and returned `[]`, so `data.items` was `undefined`; the side-question hook’s `merge()` then threw `TypeError: t is not iterable`. The exception occurred in the `setItems` updater and React rethrew it during render, outside the caller’s `catch`, so the error boundary took over the page and displayed “This page couldn't load”. The mock handler now explicitly returns empty side-question history, and `sideAPI.history` normalizes the return value (`items` that is not an array becomes `[]`) as defense in depth.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)
- [@RuoJi6](https://github.com/RuoJi6)

## [0.3.10] - 2026-09-13

### Network

#### Added

- **Added the official DeepSeek source to web search**: Reuses the currently active LLM configuration. Unlike the other three sources, DeepSeek has no directly callable search endpoint; search is available only as a server-side tool inside its Anthropic-compatible API (`web_search_20250305`) and is executed by DeepSeek’s server. Therefore, it **supports only the official DeepSeek endpoint + Anthropic protocol** (OpenAI-protocol endpoints reject server-side tools outright). Each search **consumes one additional model call**, the request **does not pass through the search egress proxy**, and it **is not captured in traffic records**. Results contain **only titles and links** (no snippets; use WebFetch to retrieve page text). The settings page explains these limits but **does not validate or block configuration**; users confirm suitability themselves and can use “Test Search” to run a live validation.

### Agent

#### Added

- **Workers can review traces across works**: Added `search_all_worker_traces` (search all execution steps across every work in the current task by keyword without first knowing `intent_id`) and `get_worker_trace` (select a work, list its step sequence, search within it, and retrieve full content by `step_id`). These help reuse observations seen in other works but not written into facts, and avoid duplicated effort.
- **Made `node_detail` available to workers**: With the trace-review tools above, workers can directly retrieve complete node details once they have an intent ID / node ID.
- **Planning rounds triggered by `add_hint` are explicitly announced**: Previously, new hints were only folded into the overview for the planner to discover. Now each `add_hint` triggers a note for the planner saying “the user added N strategic hints: ...” (one note for a batch, not one per hint), explicitly identifies that the round was triggered by new hints, and provides the hint contents.

#### Changed

- **Changed the global overview prompt to use a more open-ended tone**: Encourages divergent exploration and timely reporting of cross-intent clues instead of premature convergence.
- **Streamlined Worker boundary wording**: Initial obstruction does not mean a direction has been fully explored; focus on exhausting bypass methods within the current intent before drawing a conclusion.
- Removed the per-asset `related` argument from `insert_assets`: Its only purpose was to decide whether to add an asset to the task scope, but the value was not persisted (it was invalidated if the same asset was registered again and the UI could not show which assets were deemed unrelated). In practice this only made the model perform another unretained judgment.
- **Test scope (`task_scope`) is no longer affected by the asset-coverage switch**: `insert_assets` automatic inclusion in scope (`source='auto'`) now runs regardless of whether coverage is enabled, and `add_task_scope` is always available to the planner / task main Agent / goal-decomposition Agent. Scope is the task’s authorization boundary and the filtering basis for asset queries; the coverage switch should only decide whether to use it as the denominator for metrics, not whether to accumulate it. Previously, disabling coverage disabled both `auto` and `agent` write paths, leaving `task_scope` with only rows added manually in the UI. `list_untested_assets` remains hidden when coverage is disabled (it is purely a coverage view).

#### Fixed

- **Fixed assets leaking between tasks** (#59): `list_assets` previously hard-coded the task ID to 0 and queried the entire shared asset store without scope filtering. The model could not provide its own scope filter, so it could treat another task’s assets (especially IPs) as targets and be misdirected. It now returns only assets within the test scope (`task_scope`) of **the current task and directly linked tasks**, matching by **ownership** rather than literal values: a root domain in scope exposes all its subdomains / services / endpoints, and a network range exposes hosts and services within it. Looking up an out-of-scope asset by ID also returns nothing. Outside task context (Auto/pentest), no scope is available, so it falls back to the entire library. Also fixed a blind spot where a directly accessed IP host (such as `http://1.2.3.4/api`) was not matched by a CIDR scope. The UI’s “Test Assets” view (filtered by task producer) is unaffected.
- **Fixed cross-work trace-review tools being accidentally removed from workers**: After `search_all_worker_traces` / `get_worker_trace` (and `node_detail`) were added to the worker defaults, an older migration that “narrowed the worker tool surface” detached them again at startup. They have been removed from that detachment list, and libraries that already ran the old migration receive a one-time rebinding for workers.
- **Fixed intermittent `/btw` side-question persistence failures**: JSONB does not support NUL (`\u0000`) escapes. Such escapes are now stripped before the side-question checkpoint is written, preventing errors when content contains that character.

### Triggers

#### Fixed

- **Deduplicated task descriptions and goals by task in merged trigger sessions**: When a trigger merges multiple tasks, a task’s description / goal is no longer repeated in the message, preventing long goals from repeatedly bloating the context.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.9] - 2026-09-11

### Agent

#### Added

- The task main Agent supports **multiple sessions**: Create, switch, and independently reset context; each session can be interacted with.
- Added persistent `/btw` **side questions**: Ask follow-up questions without interrupting the main thread; Q&A is stored in the database and survives restarts.
- Added `source_task_ids` to `spawn_task`: New tasks can **inherit source-task assets and findings as read-only**.

#### Changed

- Disabled workers’ cross-engagement memory and narrowed their default toolset: Reading context and reviewing work across works are planning responsibilities; workers handle only execution and write-back for a single intent.
- Streamlined worker default prompts; removed the `terminated` and `worker_name` fields from `get_worker_output`; streamlined descriptions for `insert_assets` / `list_assets`.

#### Fixed

- Fixed work stopping early after an **empty-turn spin**: Sometimes the model used an entire round only to produce reasoning, with no body and no tool call. The harness saw this as a natural end (`end_turn` without `tool_use`) and finished with `completed` plus an empty summary—an unfinished intent stopped halfway, appearing as “task ended normally but there is no text summary.” None of the five LLM retry layers could catch this: it is not an error; same-provider safe-window retries are triggered by “stream failure”; the circuit breaker treats `err == nil` as success; and intent reruns only recognize `model_error`. The SDK’s empty-response retry cannot catch it either because that layer considers a response empty based on whether any event was yielded, and reasoning deltas are events. The work Stop hook now recognizes this turn and injects a continuation instruction so the model continues from the reasoning it already produced. It deliberately does not resend the original request unchanged, because this kind of spin is usually determined by prompt and context shape and is stable behavior rather than random noise; resending would only make the model think the same thing again.
- Reuses the **empty-response retry count** on the LLM page under "Retry and Backoff" (both address "the model finished but produced no substantive content," though their criteria and mechanisms differ). Default is 2; set `-1` to disable and restore the previous "end on empty spin" behavior. This is a **total** cap per intent, not a consecutive-turn count: the harness already limits consecutive empty spins to one continuation, and the allowance resets only after a real tool round. Thus the cap prevents cycles such as "tool ? empty turn ? continue ? tool ? empty turn" from consuming the intent budget. On trigger, logs record `[work <worker> ? #<intent>] empty turn...inject continuation instruction (n/N)`. See `docs/LLM????.md` ?1.1.
- Fixed `/btw` context budgeting and input layout in long conversations; when the non-secure context (non-HTTPS access) is used, the side-question request ID is generated as a fallback.

### Traffic

#### Added

- Vulnerabilities can be **linked to multiple traffic evidence records**, which can be ordered, annotated, and assigned roles (request / response / supporting evidence).
- The report Agent automatically **links relevant traffic evidence** before writing a report.
- Added an Agent **traffic-binding switch** and completed evidence handoff between Agents.

### Tasks

#### Added

- Added **session-level vulnerability retesting**: Retests run in an independent Agent session, and their run status appears in lists and details.

### Interception

#### Added

- Added **approval details and execution auditing**: View tool-request context, preliminary model / rule decisions, execution output, and parameter fingerprints.

### Assets

#### Added

- Task test assets support **DSL search**.

### LLM

#### Fixed

- Fixed connection tests failing to resend custom session headers and therefore returning 400 from opencode zen.

### Network

#### Added

- MCP HTTP transport supports **skipping TLS certificate verification**, making it easier to connect to services with self-signed certificates.

### UI

#### Added

- Session lists are grouped by Agent, support expand/collapse and independent pinning; conversations can be filtered by Agent.
- Attack-chain graphs render compressed (digest) nodes and collapse their members.

#### Fixed

- Fixed a blank page caused by login credentials being out of sync.
- Interception messages now explicitly say “platform control” to avoid being mistaken for defenses on the target side.

### Deployment and Updates

#### Added

- Added **one-click updates from the page**: A “Version and Updates” card was added to system settings, and the top bar shows a notice when an update is available. The process downloads the release package → verifies `SHA256SUMS` → runs a smoke test → stages it → exits so the guardian script can relaunch and perform the upgrade; the page then refreshes automatically.
- Added guardian startup scripts `start.sh` / `start.bat` as the official startup entry points (included in release packages and Docker images; `install.sh` is unchanged). They decide whether to relaunch based on the exit code and forward SIGTERM to artex. Validation and upgrade logic is in Go; the scripts remain simple.
- Automatic recovery on failure: If validation or smoke tests fail, the update is discarded and the current version continues running. If the new version fails to start three times consecutively, the previous version is restored. The settings page also offers manual rollback (note that database schema changes are not rolled back).
- Updates accept only GitHub domains and require HTTPS; the release source is not configurable. One-click updates are disabled in development builds. GitHub query results are cached for 30 minutes to avoid exhausting the API quota for the top-bar notice.

#### Known Limitations

- Under Docker, only the program is replaced, not the image: the toolchain is not upgraded, and rebuilding the container restores the image’s bundled version. Use `docker compose pull artex` when needed.
- The release package’s `skills/` directory is not synchronized; newly added built-in skills in a release do not take effect automatically.
- Updating restarts the application and interrupts running tasks.

### Dependencies

#### Changed

- Upgraded norma to v0.3.7.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)
- [@RuoJi6](https://github.com/RuoJi6)

## [0.3.8] - 2026-09-09

### LLM

#### Added

- Added a "Retry and Backoff" tab to the LLM page: Both the **count** and **interval** for five retry layers can be configured. A failed model call passes from inner to outer through connection retries (SDK; connection reset / timeout / 429 / 5xx before streaming starts), empty-response retries (SDK; normal completion with no content, OpenAI format only), same-provider safe-window retries (replay after a stream break before any output was delivered to the caller), polling circuit breaker (cool down after consecutive failures reach a threshold), and intent rerun (rerun the whole intent after a worker ends with `model_error`). An outer layer runs only after the inner one is exhausted. Each layer has two controls with consistent semantics: blank = use the original default count and exponential backoff; entering a count uses that count; entering an interval replaces exponential backoff with a fixed interval; `-1` disables that retry layer. The first three follow the endpoint and can override global defaults field by field in each model configuration (configuring only an interval still inherits the global count); the circuit breaker and intent rerun are process-level behavior and have only one global setting each. Changes take effect immediately without restarting. Leaving everything blank preserves current behavior, and upgrading an old database leaves behavior byte-for-byte unchanged (new columns default to 0; absent settings keys mean all defaults). Connection tests deliberately omit these parameters: they have a 30-second hard timeout, and adding configured retries could make a working endpoint appear to time out. See `docs/LLM retry design.md` for the design.
- Each LLM configuration supports a custom **session header** (`session_header_key`): When nonempty, every LLM request includes that HTTP header with the current run’s session ID (for example, `conv-<id>` for chat and `exp<x>-worker-i<intent>` for workers). This is for gateways that use session-ID headers for prompt caching / sticky routing. The implementation reads the session ID from request context and injects it without changing norma; even a shared provider can send a different header value per session. Existing databases are migrated, and the frontend LLM configuration dialog has a new input.

#### Fixed

- Fixed `23502` when saving an LLM configuration with an empty session-header field: The column is `NOT NULL DEFAULT ''`, but `NULLIF($n,'')` incorrectly wrote an unset header as NULL and violated the constraint. Empty strings are now passed directly.

### Agent

#### Added

- **Wall-clock timeouts now wrap up in place**: Requires norma v0.3.6. When `MaxDuration` is reached, the running tool is interrupted and the live context continues for the configured number of wrap-up rounds (writing back recognized content + summary, with terminal state `timeout`). The system no longer relies on a separate `maxDur+90s` hard context for workers / planners that could kill a stuck run as `aborted_tools`. Chat uses the same harness and receives the same behavior automatically; the main Agent is unaffected because it has no `MaxDuration`.
- Added a deadlock fallback: When the planner wakes on a heartbeat / no-change event and the graph contains no open or running intents, the opening message is changed to a deadlock warning. It explicitly says no worker is running and no direction is queued; the round must produce one or more distinct new intents (not zero intents).

#### Changed

- Reworked the worker prompt: Intent / startup instruction / anchored-asset raw JSON is moved into the system prompt, rebuilt every round, and never lost to compaction; continuation no longer depends on the transcript retaining its first message. The startup user message is slimmed down to the global overview only (which can degrade gracefully and tolerate staleness). The tradeoff is per-intent data in the system prompt and loss of cross-intent cache reuse—a deliberate choice to avoid losing the intent.
- Streamlined default planner / worker text and fixed several practical issues: The planner distinguishes `recent_done` statuses (check traces before deciding on blocked/exhausted; neither treat them as dead ends nor rerun blindly), changes negative conclusions to “observation / uncertain, not definitive” and checks evidence before accepting them, and must produce work when the goal is unmet and no open/running intent exists (a hard requirement); depth takes precedence over coverage. Workers write negative conclusions only as “observation + tentative interpretation”; the planner owns judgment. Cross-intent clues go into the fact summary for the planner rather than being pursued by the worker. Reseeding appends a new default as a new version and activates it; user-customized and older versions remain in history and can be restored.
- Narrowed the default work-agent toolset and asset write-back instructions: Workers handle only execution and write-back for a single intent; reading context / cross-work review belong to planning. Removed `list_facts` / `node_detail` / `list_companies` and cross-work retrieval (`search_all_worker_traces` / `list_worker_traces` / `get_worker_trace`) from their default tools. Kept `list_findings` (deduplicate before reporting a vulnerability) + `add_finding` / `record_fact` + `insert_assets` / `list_assets`. Removed stale field descriptions (`type=tech` / `on_url` / `props`) that conflicted with the `insert_assets` schema. Existing databases get a one-time migration removing corresponding bindings; planner / main-agent bindings with the same names are unchanged.

### Exploration Graph

#### Added

- **Cold-node compression for the exploration graph (`cold-digest`)**: Old, long-inactive intents / facts are folded into digest nodes displayed in `graph_overview`; original nodes are permanently retained and can be fully restored by ID (lossless storage, compressed presentation only, reversible folding). Hot/cold classification uses reverse reachability and treats any live branch as hot, with R=6 rounds of debouncing and connected-component grouping. Background compression (minor folds uncovered cold blocks; major reloads and recompresses from source to merge fragments) includes an activity recheck and mutually exclusive cooldown; it never runs on a hot path and never overwrites a reactivated node. The overview provides `cold_digests` and asset-indexed `cold_index`; `expand_digest` / `expand_index` restore nodes. Related / inherited task overviews also reuse their own collapsed views, and `expand_digest` supports read-only restoration across tasks. `expand_digest` / `expand_index` are available only to the planner and main Agent, not workers. Includes migration for existing databases.
- `graph_overview` now outputs the complete `finding_list`: Findings are the task’s most valuable output and usually few per task, so all are included in the overview (unlike facts, which include only a recent window). The planner / worker can see all confirmed vulnerabilities at a glance each round without calling `list_findings`. Each item is compacted to `{id, summary, evidence?, from_intent?, assets?}`; affected assets are provided as readable values (URL / domain / ip:port), not raw IDs.

#### Changed

- `graph_overview` no longer flattens `hosts`: The coverage block omits its host list (up to 500 host strings per round in large tasks, with limited planning value) and retains only `host_count`; use `list_assets` to query hosts as needed. Added top-level `done_intents_total` (total completed intents), alongside `recent_done_intents` truncated to ≤15, so the planner knows whether deduplication omits older intents.

### Tools

#### Changed

- Changed the default binding for `add_company_scope` from worker to planner: Defining enterprise asset scope is the responsibility of planning / control / Auto; workers only explore. New database seeds bind it to mainagent/planner/auto by default; old databases receive a one-time migration.
- Added `list_assets` to the planner’s default bindings: The planner now has both `list_assets` (DSL search across the library) and `list_untested_assets` (untested assets in scope). Existing databases are updated once without overriding user unbindings.

### Tasks

#### Added

- Added a “Running Workers” column to the task list: Counts intent nodes with `state='running'` for the task, using exactly the same definition as the “Running Workers” overview in task details. Displays 0 when none are running.

### Network

#### Added

- Added **global egress proxy** configuration: All target traffic can egress through one global proxy (http/https/socks5; supports `user:pass`). When traffic capture is enabled, it acts as the upstream proxy for the MITM recording proxy (traffic is recorded and then egresses through the proxy; both interception and passthrough paths use the upstream, so the source IP is not exposed). When capture is disabled, it is injected directly into the Agent’s bash environment and WebFetch (`proxyEnv` now supports `ALL_PROXY` for socks5). Configuration is stored in the settings KV table (no migration required); the system configuration page has a new “Global Proxy” card. It is independent of the web-search proxy and LLM proxy.

### UI

#### Fixed

- Corrected the semantics of intent status labels: `exhausted`, “Exhausted” → “Budget exhausted” (the step / time budget was interrupted mid-run and only partial results were written back; the direction was not fully explored); `blocked`, “Blocked” → “Execution error” (model / API / network failures exhausted retries and the intent was barely explored, not blocked by a target / WAF); also added the previously missing `stopped`, “Stopped” (work manually stopped by the user).

### Dependencies

#### Changed

- Upgraded norma to v0.3.4: MCP tool output now supports truncation and spill-to-disk (see `651b961`); v0.3.6 later added in-place wall-clock wrap-up.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.7] - 2026-08-31

### LLM

#### Added

- Added an “Output Limit” to model configuration and let users choose the request field name for the limit: The limit controls the maximum number of tokens generated in one response and is sent with every request. `0` (default) = omit this field and use the server’s default. This is separate from the “Context Window,” which is the model’s total capacity and is used locally only to calculate the compaction threshold; it is not sent in requests. The field-name selector matters only for `openai` (Chat Completions) format: blank (default) sends `max_tokens`, which most compatible gateways recognize. OpenAI official reasoning models (o-series / GPT-5) accept only `max_completion_tokens` and return `unsupported_parameter` for `max_tokens`, so those endpoints must be switched manually. The other formats have fixed field names (Anthropic uses `max_tokens`, Responses API uses `max_output_tokens`), so the selector is disabled and cleared on save for non-OpenAI formats. Also connected a previously unwired path: planner / worker / chat / main Agent / goal decomposition had never set an output limit; OpenAI-family models sent none, while Anthropic used the SDK’s 8192 fallback. Adding a setting without wiring this path meant a configured value had no effect. Values are now resolved each round just like “Streaming,” so the next round uses the new setting after failover. Existing databases behave exactly as before after upgrade (new column defaults to 0 and empty field name).
- When “Test” is clicked in the backend, log the status code and gateway’s raw response body for each HTTP attempt (body truncated to 4K), helping diagnose 401s, quota messages, empty frames, HTML responses, and similar issues; operators no longer see only the UI’s collapsed `ok` / `err`. These logs do not depend on the “LLM Records” switch.

#### Changed

- Task LLM configuration chains can now be edited in any status; they are no longer limited to “running / paused / chain exhausted.” The main-Agent conversation still uses the chain after a task reaches done / failed / timeout, so previously a broken model on the chain made the conversation impossible to fix and resume. Terminal-state restrictions were removed from both backend HTTP and DB transaction paths, and the frontend dialog now allows editing and saving for terminal tasks too. Saving a terminal task no longer reopens quota-blocked intents (those intents would move to open but have no worker to execute them and would no longer meet the “rerun intent” condition). To continue running, use rerun intent / add goal, which returns the task to a running state.

### Agent

#### Changed

- Replaced the custom mechanism for “sending a direction-correction message to a running Worker” with the existing pause / resume + transcript-resume mechanism, matching main-Agent chat. Previously this used a custom intervention-persistence protocol that affected scheduler barriers, recovery, and more than ten activity queries and filters. Messages are now injected into the next round, and the intent runs directly in its dedicated goroutine, unaffected by the three-slot worker pool and able to run immediately. The frontend keeps the message box and restores the “Continue directly” button; sending is carried by SSE. No DB schema changes. Tradeoff: messages are stored only in memory and cannot be recovered after a crash; while sending, the task may briefly exceed the worker concurrency limit by one (a low-frequency, acceptable case).

### Tasks

#### Fixed

- **Fixed out-of-memory (OOM) crashes when archiving large tasks**: Archiving now streams snapshot writes rather than reading the entire task into memory at once. Also filled three recovery gaps on the cold-archive path: modern installations store traffic only in SQLite, and a crash between PostgreSQL commit and SQLite commit previously left traffic from archived tasks in hot storage with no recovery path. A staging journal is now written whether or not a historical directory exists, and a missing `journal.json` is treated as discardable.
- **Fixed system lag when there are many tasks**: Loading conversations and the interface had noticeable delays. Queries for task lists, task context, and exploration records were optimized together, while duplicate requests were reduced on the frontend dashboard, conversation page, and task details page.

### Assets

#### Changed

- Removed the “maximum 256 rules” limit for enterprise asset scope: Enterprises that enter IPs / domains one by one could easily hit the limit and then had to be split into multiple enterprises, even though a larger number of scope entries does not itself make the scope slower. The frontend, backend, and demo mock limits were all removed. Each rule is still limited to 1024 characters, and the 2 MiB request-body limit remains as a safeguard (approximately 40,000–50,000 rules).

### Skills

#### Fixed

- Fixed skill archives failing with “upload failed: zip: unsupported compression”: The Go standard library includes only Store / Deflate decompressors, so bzip2 and Zstandard archives produced by non-default compression settings could not be extracted. Added both decompressors (pure Go, no new external dependency). For unsupported methods such as Deflate64 / LZMA / XZ / PPMd, and for encrypted archives, a Chinese error is now reported before extraction, naming the file, compression method, and how to repackage it, instead of exposing a low-level English error.
- Fixed skill file-name validation rejecting non-ASCII names: Path validation previously used the ASCII whitelist `[A-Za-z0-9-_./]`, so one file with a non-ASCII name in an archive caused the entire upload to fail with "archive contains an invalid path." It now uses a Unicode blacklist: filenames in different languages and spaces are allowed, while control characters, invalid UTF-8, zero-width and bidirectional control characters (RLO filename spoofing), `\ % # ? * : " < > |`, `..`, absolute paths, and empty path segments remain prohibited, preserving traversal protection. Skill names are also more permissive?ASCII names remain restricted to lowercase letters, digits, and hyphens (agentskills.io specification), while non-ASCII letters can be used directly; spaces, dots, and path separators are not accepted.
- Fixed filenames in archives created by Windows compression software becoming garbled or causing the entire archive to be rejected: These ZIPs omit the UTF-8 flag and encode filenames as GBK; filenames are now decoded as GBK as a fallback before path validation. Quoted frontmatter names are also parsed correctly.

### UI

#### Added

- Added a flat “All Findings” view to the Discoveries page and made it the default, with a header tab to switch to the original “Grouped by Task” view: The grouped view requires expanding each task to see vulnerabilities, making it cumbersome to scan across tasks. The flat view is a cross-task table (10/20/50/100 rows per page) with the same behavior as the grouped view—select and export, expand rows to view evidence and detailed reports, edit name / category / severity inline, change remediation status, investigate, and delete. Both views share statistics cards and filters; switching views preserves filters, and the selected view and filter values are stored locally. Polling applies only to the current view, and inline changes update both caches so switching does not show stale data.
- Added a “By Asset” view to the Discoveries page: The left side is an asset tree (enterprise → root domain / IP → subdomain → service → endpoint; enterprise appears only when an asset actually belongs to one), and the right side shows findings under the selected node’s entire subtree. It shares the same table and filters as the other views. The tree includes only assets with findings and fills in ancestors as needed (even when a finding is attached only to the deepest endpoint, the higher levels are reconstructed); node counts aggregate across subtrees and deduplicate findings. Findings with deleted assets or no associated asset go in an “Unlinked assets” bucket. Unlike the other views, the asset view does not poll—it queries only when entering the view, changing filters, adding / editing / deleting a finding on the page, or clicking the tree’s refresh button. The tree is navigation, so there is no need to recompute it every five seconds. Each level shows only the difference from its parent (subdomains omit the root-domain suffix, services show `https :443`, endpoints show only the path); full values appear in hover text and breadcrumbs. If a level has too many nodes, endpoint / service levels are dropped entirely and a notice is shown, while counts remain included in the parent.

#### Fixed

- Fixed session records being squeezed and clipped in mobile session details: The session list now collapses on narrow screens to leave room for the records themselves.

### Dependencies

#### Changed

- Upgraded norma v0.3.2 → v0.3.3: Added `Config.MaxTokensField`, allowing OpenAI Chat Completions output limits to use `max_completion_tokens` (the key required by reasoning models). The two keys are mutually exclusive; only one is sent, and the default remains `max_tokens`.
- Upgraded `golang.org/x/mod` v0.37.0 → v0.40.0, fixing two dependency security alerts.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)
- [@neouks](https://github.com/neouks)
- [@begininvoke](https://github.com/begininvoke)

## [0.3.6] - 2026-08-27

### LLM

#### Fixed

- Fixed the “Non-streaming” switch reverting to “Streaming” after saving and reopening (#69): The DTO for the configuration-list endpoint omitted the `streaming` field, so the response never included it and the frontend always fell back to the default streaming value after reading `undefined`. Writes and DB storage were already correct; the value simply could not be read back. The DTO now includes the field (without `omitempty`; `false` must also be present in the response).
- Connection tests now verify that the model actually responds and use the configured request / response mode (#65): Previously, they checked only HTTP success. A request could succeed while the model returned nothing (reasoning exhausted the budget / safety policy swallowed the body / compatibility layer dropped `content`) and still report “connection successful,” unlike the “no response” behavior in a conversation. Tests also always used streaming, so a non-streaming configuration was actually testing a different path. Empty responses now fail directly; successful tests display the model response and use the current streaming setting, keeping “test passed” consistent with “conversation works.”

### Agent

#### Changed

- Changed `list_facts` to use pagination + keyword filtering to prevent a large number of facts from overflowing context in one call (#74): Returns the newest 20 by default and supports `limit` (maximum 100) / `before` cursor / `q` summary keyword. Returns `{facts, total, has_more, next_before}`; long summaries are truncated by character count (the full content remains available through `node_detail`). Worker / planner prompts now use pagination semantics. Existing databases receive the new parameter schema in the tool-catalog table through a one-time migration (`SeedTool` is insert-only; otherwise the tool-management page would show “no parameters”).

### Tools

#### Added

- Added tool-call counts to the “Tool Execution” page (#72): The “Statistics” toolbar button opens a dialog showing call count, share, and failure count per tool, sorted by count descending. It reuses the task / keyword filters from the list, counts the entire result set rather than only the current page, and fetches data only when the dialog opens.

### Dependencies

#### Changed

- Upgraded norma v0.3.1 → v0.3.2: Fixed silently dropped reasoning/refusal in OpenAI-family responses (added `reasoning_text` for Responses), deduplicated three reasoning fields, added bounded retry for empty responses (zero content blocks), and fixed gateway 400 errors caused by compaction splitting tool-call pairs (also fixes existing orphaned entries already baked into transcripts).

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)

## [0.3.5] - 2026-08-25

### LLM

#### Added

- Each LLM configuration supports switching between streaming and non-streaming (streaming by default): Streaming uses SSE; non-streaming uses true non-streaming (`stream:false`, returning the complete JSON response at once), which can bypass poor SSE implementations in some gateways (empty frames, dropped reasoning fields) at the cost of real-time progress and Token counts during a run. Worker / planner / mainagent / chat / goals all read the active configuration dynamically; the `llmpool` / `llmrec` / task-runtime provider wrappers all support non-streaming. Added the `streaming` column to `llm_profiles` and an `ALTER` migration for old databases (default `true`, with no impact on old configurations).
- Added LLM configurations using the OpenAI Responses API format: Each configuration has a third format, `openai-responses` (calls `POST /v1/responses`), alongside Chat Completions / Anthropic. `BaseURL` is normalized, and the default model is `gpt-5`; the `format` constraint on `llm_profiles` now includes `openai-responses`, with an idempotent migration for old databases; the frontend format selector includes “OpenAI (Responses API).” Upgraded dependency norma v0.3.1 (includes a fix for returning `reasoning_content`).
- Recorded raw LLM request / response HTTP data: Captures the real wire body at the HTTP transport layer, preserving tool schemas, `tool_use` blocks, and original SSE frames that are not visible in the normalized view. Multiple internal norma retries are retained individually. Added `raw_request` / `raw_response` columns to `llm_records` and an `ALTER` migration for old databases. Added a “Raw” view switch and request/response copy buttons to the details pane on the recording page (with an `execCommand` fallback for non-secure contexts).

### Conversations

#### Changed

- Changed session-list multi-select to a “Multi-select” mode switch: The default list no longer permanently shows checkboxes on each row (cleaner appearance); the header now shows “N total + Multi-select.” Clicking “Multi-select” enters selection mode (checkboxes, select all, bulk delete). “Done” exits and clears selection. Successful bulk deletion exits automatically; if some deletions fail, selection mode remains available for retry. Single rename / pin / delete still use each row’s ⋯ menu.

### UI

#### Changed

- Enhanced task management, conversation operations, and traffic-viewing experience (#57): Task-list sorting preferences are now persisted; inline renaming is triggered directly by an icon instead of a menu; drawer (sheet) interaction and traffic-view details have been improved.

#### Fixed

- Worker asset labels now show only the domain and IP, and empty labels are handled correctly.

### Agent

#### Added

- Added a “quantified acceptance check” when the planner judges goal completion: If a goal contains a measurable acceptance condition (asset test coverage reaches X%, obtain N flags, obtain a permission), `prove_goal` must first verify actual values in `graph_overview` (`coverage.pct`, finding counts, etc.). If actual measurements do not meet the condition, `prove_goal` is forbidden and intents must be assigned to close the gap; the goal must not be marked met early on the grounds that “most of it is done / broadly achieved.” Fixes the case where a goal required 100% coverage but was judged complete at 40% actual coverage.

#### Changed

- Rewrote the planner prompt’s criteria for “zero intents this round”: The original wording described zero intents as “the most common and most important principle,” encouraging the planner to stop early while the goal was unmet and untested surfaces remained in scope. Now zero intents should be produced only in two specific cases: 1) every direction considered is already covered by an open/running/recent_done intent; 2) the next step depends on output from currently running work, and that output is not yet available (wait for it to finish and plan on the next wake-up after the graph is updated). Added the reverse constraint: If there is a genuinely uncovered direction that does not depend on running work, or the goal is unmet and untested surfaces remain, do not stop just because zero intents are described as common.
- Strengthened the worker prompt’s evidence threshold for negative conclusions: For conclusions such as “cannot inject / port closed / no login entry point” that could lead the planner to abandon an entire direction, first exhaust reasonable methods within the intent (change encoding / parameters / paths / methods). If methods have not been exhausted or evidence is weak, always mark `confidence=inferred`; avoid using a careless `observed` negative conclusion to permanently close an entire route (especially early in a task, when a false negative can misdirect exploration and be difficult to recover from).
- Applied the default planner / worker prompt changes with a one-time migration (`reseedPlannerPrompt` / `reseedWorkerPrompt`, each guarded by a settings flag), appending them as new versions and making them current. Older versions remain in version history so users with customized prompts can restore them.

### Operations

#### Added

- Added `reset-password.sh` to reset the administrator password (username fixed as `ARTEX`): Supports local / Docker deployments; connection details can be specified explicitly or read automatically from `--dsn` / `$ARTEX_PG_DSN` / `config.json`. Uses `pgcrypto` in the database to generate a bcrypt hash compatible with backend login and writes it to `settings.auth.password_hash`; no service restart is required afterward. The password is passed through an environment variable rather than process argv, with escaping to prevent injection.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)
- [@neouks](https://github.com/neouks)

## [0.3.4] - 2026-08-24

### UI

#### Added

- After selecting multiple tasks in the task list, categories can be changed in bulk. “Uncategorized” is available as the target category to remove tasks from their current category. The entire batch is written in a single transaction; failures can only be tasks that were deleted after selection.

#### Changed

- Changed “Task Category” when creating a task from a dropdown to a searchable input: Typing filters existing categories; pressing Enter (or clicking “Create” in the dropdown) immediately creates and selects a category not yet in the database. The selection is displayed as a removable tag; only one category is still allowed.

### Conversations

#### Fixed

- Fixed sending a message being blocked by “LLM not configured; conversation unavailable” when the session already had an LLM configuration but no globally active configuration existed. The pre-send check previously looked only at the global active configuration, while actual execution prioritized the session’s selected configuration; the resolution logic differed. Both now use the same priority (session / Agent binding first, global fallback).
- Messages shown when chat is unavailable now distinguish the state: “Add a configuration” when no configuration exists; “Activate one or assign one to this session” when a configuration exists but is inactive. It no longer always says “Not configured,” making the problem easier to locate.

### Agent

#### Added

- When all goals are achieved, intents issued by the main Agent through `add_intent` can be claimed and executed directly by Workers, then stop when complete. The Planner does not run in this state (a task with no open goals does not enter planning), preventing it from re-evaluating goal completion and canceling a newly issued intent. After the frontier is drained, the task returns to completed. Before issuing an intent, the main Agent asks the user whether to register its content as a formal goal; registering it returns the task to regular autonomous planning.

#### Changed

- When `step_ids` passed to `get_worker_trace` / `get_task_worker_trace` exceed the per-call limit (5), the request no longer fails. It returns full content for the first five steps and reports through `returned_step_ids` / `omitted_step_ids` / `notice` which were retrieved and which were omitted, with a note that no further retrieval is needed if the result is sufficient. Duplicate and invalid IDs are deduplicated / removed before counting.

#### Fixed

- Task lists now sort by descending task ID (newest created first), replacing the previous creation-time sort. Multiple tasks created at the same moment have identical timestamps and unstable ordering; combined with 10-second polling and random in-memory map iteration, their positions could frequently swap.

### Assets

#### Fixed

- **Fixed enterprise ownership recalculation failing because of a single dirty row**: If a hostname had been stored in `assets.ip` (written by an Agent or asset API), `a.ip::inet` threw `22P02`, causing enterprise scope additions/changes and deletion of all enterprise assets to fail and roll back. It now uses safe conversion with `try_inet()`, skipping invalid values rather than aborting the whole statement.
- **Unparseable `ip` values are no longer silently skipped**: After enterprise scope is saved, the user is explicitly told how many assets have an `ip` that is not a valid IP (with the IDs and values), reminding them these assets will not be assigned by IP/CIDR rules. The same information is logged server-side, including paths with no frontend response (enterprise deletion, scopesentry synchronization, Agent writes).
- Task test-scope IP/CIDR matching also now uses `try_inet()`, replacing the previous regex guard that checked only the character set (`abc.def`, a hostname made entirely of hexadecimal letters, could still slip through and trigger the same error).

#### Changed

- Hostnames are no longer accepted in the `ip` field of `ip`, `service`, and `endpoint` assets: `insert_assets` and the asset API return an error for each item with its `index` and a direct correction (use `type=subdomain` and fill `domain`, or resolve A/AAAA records first), allowing the Agent to correct and reinsert it. Other assets in the same batch are unaffected and are stored normally.

### Contributors

- [@neouks](https://github.com/neouks)

## [0.3.3] - 2026-08-23

### Worker

#### Added

- Running Workers support pausing, resuming, or canceling individual items. Pausing preserves intents, facts, and vulnerabilities; cancellation transactionally cleans up the current intent and its direct outputs after execution exits.
- Added the `paused` intent state, an execution fence, and named termination reasons to prevent late blackboard writes after pausing, cancellation, or task deletion.
- Added an optional task concurrency limit. New work, resumption, vulnerability investigation, and queue refill all use a persistent FIFO admission path.

#### Changed

- Increased the default wall-clock duration for one Worker run from 600 to 1200 seconds; after a timed-out task is revived, its timer restarts on its next actual execution.
- Actual execution state for Workers, Planner, and main Agent now consistently drives the task-status badge, fixing the issue where the badge still showed “Idle” while a Worker was running.
- Worker sessions retain per-item controls and the current session’s aggregate Token count; the model name is now displayed to the right of the current session title.

#### Removed

- Removed Worker multi-select, select-all, and bulk pause / continue UI; also removed the Worker bulk-control API and mock contract.
- Removed Token badges and tooltips from Worker list rows; the complete underlying Token ledger and task aggregation endpoint remain.

### LLM

#### Added

- Tasks support an ordered LLM configuration chain. When provider quota exhaustion is clearly recognized, the next configuration is selected automatically; current configuration, exhausted status, and error summary are persisted.
- Running and paused tasks can edit the full configuration chain, change its order, and manually switch the current configuration; changes take effect on the next LLM call.
- Automatic switching, manual switching, and exhaustion of the full chain are written as structured system activity and shown as deduplicated alerts in the task activity stream.
- Added a task-role model resolution endpoint that resolves the configuration and model for the next Main Agent, Planner, and Worker calls consistently.
- Added an optional global LLM Pool supporting call order, fallback for a selected model’s failure, health status, cooldown recovery, and manual reset.
- Added an always-on LLM usage ledger aggregating input, output, and cache Tokens by task, session, model, and configuration.

#### Changed

- Goal decomposition, Planner, Worker, and main Agent share the task-level LLM runtime (see resolution priority below).
- Failover responds only to explicit quota, balance, or billing errors; ordinary rate limits, authentication, network, server, and context errors do not cause an incorrect switch.
- The LLM configuration page now uses configuration cards and a right-side drawer for editing, and provides Pool rotation order, priority, exclusions, health status, and recovery actions.
- Configuration-chain exhaustion information wraps on narrow screens; the current model has changed from an icon in the session list to a text label beside the current session title, with a full tooltip.
- LLM resolution order for task roles changed to “Agent binding → task configuration chain → global”: Roles explicitly bound to a model always use that model; unbound roles use the task chain, then fall back to global if the chain is empty.
- An empty egress proxy setting now means direct connection, with no fallback to `HTTP_PROXY` / `HTTPS_PROXY` environment variables (explicit `ARTEX_LLM_PROXY` is unaffected). Proxy input supports credentials in `socks5://user:pass@host:port`.

#### Fixed

- Transient streaming failures before any output is produced are retried with safe backoff on the same provider, substantially reducing cases where a run stopped after only one or two tool calls with no summary and terminal state `model_error`. Quota exhaustion, oversized context, and deterministic 4xx errors are not retried; they continue to be handled by failover and compaction recovery respectively.

#### Removed

- Removed the LLM icon from the session list to avoid confusion with Worker status icons.

### UI

#### Added

- Tasks support creating, renaming, and deleting global categories and filtering by category; a category can be selected directly when creating a task.
- Added global task-template CRUD and a right-side management drawer; a new task can load preset descriptions and goals, and current content can be saved as a template.
- New tasks can link multiple source tasks and multiple enterprise asset scopes. Enterprise scope is recognized from a single multiline text box, including domains, URLs, IPs, CIDRs, ICP numbers, and enterprise keywords.
- Task test assets can be added and deleted in real time, with sources recorded as manual, enterprise, inherited, or Agent-discovered. The current test assets and source summary appear beside the Worker session title.
- The Discoveries page is grouped by task with independent pagination within each group; supports entering a vulnerability description and creating a high-priority investigation intent.
- Conversations support rename, pin, unpin, and delete; task lists support pausing and resuming multiple tasks on the current page.
- Traffic details and tool-execution details now use right-side drawers. HTTP messages include `Host` and highlight the request line, status code, headers, JSON, and markup-language body.
- Added “Details” and “Pause/Resume” buttons to the task-list actions. The session send key can be configured in system settings (`Enter` / `Cmd+Enter`, etc.); a proxy input was added to web search.
- The badge to the right of a session title now shows the LLM configuration name, and the model ID moved to a hover tooltip. Tasks can have optional names; the task list has a name column and search (falls back to description when empty).
- The Skills page now shows usage count, last-used time, and missing-dependency statistics to help locate inactive or uninstalled skills.

#### Changed

- Task titles are now focusable detail links. Task assets, enterprise assets, discovery task groups, and vulnerabilities within groups use true server-side pagination, stable sorting, and exact totals.
- New enterprises use a right-side drawer; scope input is unified in a multiline field with real-time recognition, validation, and type previews.
- The main Agent input supports auto-growing, `Enter` to send, and `Shift+Enter` for a newline, without accidentally sending during Chinese IME composition.
- Agent previews, task reports, and related details use the shared Markdown renderer. Delete confirmations, long errors, and mobile drawer widths have also been standardized and fixed.
- The task-template selector displays and searches by template name, and submits the template ID; restored the system’s original font size; the application version consistently displays as `0.3.3`.
- Task totals and current-session Token usage highlight only input, cache-read, and output values; the send button uses a simpler up-arrow icon.
- Task overview’s test scope now displays enterprise names rather than IDs.

#### Fixed

- Ordinary text containing a period is no longer misidentified as an ICP filing number.
- Fixed duplicate keys in the Agent editor’s variable list when a directory variable collided with a global runtime variable such as `{{.Now}}`.

#### Removed

- Removed the separate “Enter” button from task cards; click the task title to open details.
- Removed the dashboard’s “New Task” button, the Logo URL field when adding an enterprise, and the vulnerability-count badges at the top of the Discoveries page and in task groups.
- Reverted the global 10% font-size increase and removed the Worker selector, model icon, and row-level Token statistics from the session list.

### Agent

#### Added

- New tasks can directly link multiple existing tasks and inherit, in real time and read-only, the direct source tasks’ goals, facts, vulnerabilities, completed intents, asset scopes, and blackboard context.
- Blackboard reading tools can query source-task nodes, facts, vulnerabilities, and execution traces on demand; inherited nodes are marked with their source, and all write tools reject modifications.
- Enterprise-scope tools support domains, URLs, IPs, CIDRs, ICP numbers, and enterprise keywords; keywords are only Agent scope hints and do not participate in automatic asset ownership assignment.
- Vulnerability investigation creates a high-priority manual Worker intent in the original task with an asset anchor and a `derived_from` edge.
- Added a “Goal Management” card to the overview for users to view, add, edit, and delete goals. Adding or editing notifies the Planner and revives the task. Deletion hard-deletes the goal node (cascading to edges and anchors) but does not revive the task.
- The main Agent receives `steer_work` by default, allowing it to inject real-time corrective instructions into a running Worker without interrupting it or losing progress (intent ownership is still validated against the task).

#### Changed

- Source-task intents are excluded from the new task’s frontier; the new task continues to use independent exploration, execution queue, working directory, and conversation history.
- Deleting a running intent no longer destroys data: It is stopped as `stopped`, requires a deletion reason, stores that reason as a fact attached to the intent and in its payload, and notifies the planner as `cancelled` (preserving the intent content and reason).
- Main-Agent chat is now driven by the server-side activity stream; failed sends can restore the input. Opening a session automatically scrolls to the bottom and stays there after lazy-loading details.
- Pausing a task terminates current Main Agent, Planner, and Worker calls, but does not prevent the user from starting a new main-Agent orchestration session during the pause.
- Cancellation, closure, and stream interruption now consistently preserve the actual termination reason, generated content, number of run rounds, elapsed time, Tokens, and unreturned tool calls.

#### Removed

- Removed optimistic client-side message echo from the main Agent to prevent duplicate messages and cross-session stream mixing during pauses, failures, or concurrent activity.

### Constraints

#### Added

- The goal-decomposition stage extracts operation constraints (allow/deny) before breaking down goals; the main Agent can add constraints at runtime. Constraints are injected into Planner and Worker system prompts at the highest priority; debiasing, diversity, and broad exploration explicitly remain subject to the constraints.
- Added a “Constraint Management” card and CRUD endpoints to the overview. Constraint injection can be toggled separately for Planner / Worker (both on by default; read every round and effective immediately). The new `task_constraints` table uses `CREATE TABLE IF NOT EXISTS` and is created automatically for old databases.

### Interception

#### Added

- Added model fallback approval to command interception alongside regex / string rules: If no rule matches, the model makes a semantic `ALLOW` / `ASK` / `DENY` decision. The failure fallback action and approval timeout action are configurable. The interception page has separate “Interception Rules” and “Model Configuration” tabs; model decisions are marked with an `[Model]` prefix and include the reason.

#### Fixed

- Hardened judge-output parsing to prevent a correct `DENY` decision from being misinterpreted as allow.

### Traffic

#### Changed

- Traffic recording now stores each complete exchange in SQLite (large bodies spill into hash-deduplicated blob buckets); textual bodies use a trigram full-text index supporting arbitrary substrings and Chinese search. Deletion is now a single SQL transaction, dropping from hours to milliseconds without pausing recording. Added streaming downloads for large bodies and full-text parameters to `traffic_search`. Old filesystem-tree data requires no migration and remains readable, searchable, and deletable.

### Tasks and Assets

#### Added

- Added an “Asset Coverage” switch to task creation (on by default): When off, coverage is not calculated or displayed, the overview graph shows only assets, `task_scope` is not accumulated automatically, and related tools are removed from Planner / main Agent. Enterprise associations are unaffected.
- Added a `related` marker for each asset in `insert_assets` (default `true`): Effective only when coverage is enabled. `false` adds the asset only to the shared asset library and excludes it from this task’s coverage (for example, a related site found incidentally or an unrelated asset).
- Enterprise scope and task test assets now consistently recognize domains, URLs, IPs, CIDRs, ICP numbers, and keyword text. Domains / IPs can create or reuse global assets; CIDR / ICP / keyword entries remain as task-scope context.

### Build

- `build.sh --release` builds Linux amd64/arm64, macOS amd64/arm64, and Windows amd64 in one invocation, and creates a ZIP release package containing `skills/`, a configuration example, and the README.
- Uses the Go linker to remove debug information and creates a ZIP release package; UPX is now an explicit optional step to avoid segmentation faults at startup in some Linux environments caused by self-extracting ELF binaries.
- The Release Workflow runs a startup smoke test on the Linux amd64 binary and includes `SHA256SUMS` in the release package.

### Contributors

- [@neouks](https://github.com/neouks)

## [0.3.2] - 2026-08-20

### Added

- New tasks can link multiple existing tasks and inherit facts, vulnerabilities, completed intents, asset scope, and blackboard context from direct source tasks in real time and read-only. The new task still uses its own execution queue, working directory, and session history.
- Tasks support an ordered LLM configuration chain. When provider quota exhaustion is explicitly recognized, the next configuration is selected automatically, with current configuration, exhausted status, and structured audit activity persisted.
- Running and paused tasks can edit the LLM configuration chain, reorder it, and manually switch the current configuration; automatic switching, manual switching, and full-chain exhaustion are shown in task details.
- Running Workers can be paused, resumed, or canceled. Pausing preserves blackboard data; after a Worker stops writing, cancellation transactionally removes the intent and its directly produced facts, vulnerabilities, and execution records.
- Deleting a task can also remove linked assets, traffic, vulnerabilities, and task files. Added a deletion barrier, concurrency protection, and auditable deletion statistics.
- Added an optional task-concurrency limit; new tasks beyond the limit wait in a FIFO queue and start automatically when a running slot is released.
- Added task-asset pagination, company-asset pagination, task-category statistics, and a paginated-intent mock contract.
- Added `build.sh` for building a single binary, supporting static frontend export, embedded resources, cross-platform targets, and build-version injection.

### Changed

- Explicit task-level LLM configuration chains coexist with the existing global LLM Pool. An explicit chain retains strict quota failover semantics; without one, existing Agent-binding and global-configuration rules apply.
- The main Agent input supports auto-growing multiline text; `Enter` sends and `Shift+Enter` inserts a newline, without accidental sends during Chinese IME composition.
- Planner, Worker, and main Agent share the task-level LLM runtime; the task chain uses the smallest context window among candidate models as the safe compaction threshold.
- Task details display running, idle, and paused according to real LLM-call status. Facts, vulnerabilities, intents, asset references, and graph nodes from source tasks are consistently marked as inherited and remain read-only.
- Agent previews, task reports, and related detail views now use the shared Markdown rendering component.
- LLM model configuration uses cards and drawer interactions; the model list scrolls independently within the drawer.
- Pausing a task no longer blocks main-Agent chat: Main-Agent orchestration sessions are independent of task pause, so new messages can still be sent while paused (pause only terminates the current in-progress round).
- Increased the default wall-clock duration for one Worker run from 600 to 1200 seconds.

### Fixed

- Removed optimistic echo from the main-Agent console and switched to rendering server-side data only, fixing messages being scrambled or appearing in another session during pauses or send failures.
- Opening the main-Agent session now scrolls to the bottom and shows the last reply in full: it automatically scrolls down after the complete content of the final reply is lazy-loaded, so it is no longer pushed offscreen.
- Fixed the main-Agent session continuing after a task is paused, and the orchestrating Agent failing to stop the main Agent when pausing a task.
- Fixed task-status badges and action buttons becoming inconsistent while a task is complete or the Planner, Worker, or main Agent is actually running.
- Fixed late blackboard writes or leftover files caused by races between Worker cancellation, task deletion, and concurrent writes.
- Fixed broken Markdown previews, overflowing long text in deletion confirmations, mobile width issues, and misaligned buttons in some task details.
- Added named termination reasons to every Agent cancellation path. Activity details can show who canceled, terminal state, run rounds, elapsed time, Token usage, and unreturned tool calls.
- Fixed a race where the parent context could overwrite the named `shutdown` reason during backend shutdown, and garbled Chinese activity summaries caused by truncating by bytes.
- Fixed cancellation events with partial streaming output losing the real termination reason, while preserving content generated before cancellation.

### Contributors

- [@Autumn-27](https://github.com/Autumn-27)
- [@neouks](https://github.com/neouks)

[Unreleased]: https://github.com/Autumn-27/ARTEX/compare/v0.3.10...HEAD
[0.3.10]: https://github.com/Autumn-27/ARTEX/compare/v0.3.9...v0.3.10
[0.3.9]: https://github.com/Autumn-27/ARTEX/compare/v0.3.8...v0.3.9
[0.3.8]: https://github.com/Autumn-27/ARTEX/compare/v0.3.7...v0.3.8
[0.3.7]: https://github.com/Autumn-27/ARTEX/compare/v0.3.6...v0.3.7
[0.3.6]: https://github.com/Autumn-27/ARTEX/compare/v0.3.5...v0.3.6
[0.3.5]: https://github.com/Autumn-27/ARTEX/compare/v0.3.4...v0.3.5
[0.3.4]: https://github.com/Autumn-27/ARTEX/compare/v0.3.3...v0.3.4
[0.3.3]: https://github.com/Autumn-27/ARTEX/compare/v0.3.2...v0.3.3
[0.3.2]: https://github.com/Autumn-27/ARTEX/compare/v0.3.1...v0.3.2
