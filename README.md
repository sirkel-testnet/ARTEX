<div align="center">

# ARTEX

AI-powered autonomous penetration testing system (Go backend + Next.js frontend)

🌐 **Live demo**: [https://artex-demo.vercel.app/](https://artex-demo.vercel.app/)

</div>

---

## Screenshots

> See the [live demo](https://artex-demo.vercel.app/) for the full interactive experience.

| Dashboard (overview / token usage / activity) | Tasks |
| :---: | :---: |
| ![Dashboard](screenshots/dashboard.png) | ![Tasks](screenshots/tasks.png) |

| Task execution (sessions / tool calls) | Exploration graph |
| :---: | :---: |
| ![Execution](screenshots/sessions.png) | ![Exploration graph](screenshots/graph.png) |

| Findings | Assets |
| :---: | :---: |
| ![Findings](screenshots/findings.png) | ![Assets](screenshots/assets.png) |

| Asset coverage map (force-directed layout · tested assets highlighted · nodes can be collapsed/expanded) |
| :---: |
| ![Asset coverage map](screenshots/assets_test.png) |

| Traffic recording | Human-in-the-loop chat |
| :---: | :---: |
| ![Traffic](screenshots/traffic.png) | ![Chat](screenshots/chat.png) |

| Agent management | LLM configuration |
| :---: | :---: |
| ![Agents](screenshots/agents.png) | ![LLM](screenshots/llm.png) |

| Intercept approvals | Backend logs |
| :---: | :---: |
| ![Interception](screenshots/intercept.png) | ![Logs](screenshots/logs.png) |

## Approval Record Details

Approval records in the global **Approvals** view, task **Intercept approvals**, and chat approval cards can all be expanded to show details. The presentation is based on [AegisHook's approval detail component](https://github.com/RuoJi6/AegisHook/blob/main/web/src/components/CallDetail.vue), adapted to ARTEX components and theme.

## Asset Sync (ScopeSentry)

Sync asset data directly from [ScopeSentry](https://github.com/Autumn-27/ScopeSentry) to avoid collecting it again:

- Enter the ScopeSentry URL and API key on the **Asset Sync** page to add a data source.
- Choose targets and asset types by **project** or **task** (domains / subdomains / IPs / ports / sites / endpoints, etc.).
- Import assets in one step, group them by company asset scope, and make them available in ARTEX's asset graph for Agent exploration.

---

## Installation

> Requires **PostgreSQL**. Exploration requires an **LLM** configuration (`ANTHROPIC_API_KEY` or `OPENAI_API_KEY`; this can also be configured in the UI).

### Option 1: One-command installer (recommended)

```bash
git clone https://github.com/Autumn-27/ARTEX.git
cd ARTEX
./install.sh
```

The script checks for Docker and can install it, then offers **1: all in Docker** or **2: build and run locally**:

- **1. All in Docker**: Enter a Postgres password (press Enter to generate one), then the script writes `.env` and runs `docker compose up -d`.
- **2. Local run**: Choose an existing database or start one with Docker; the script creates `config.json`, builds the embedded single binary with Go, and starts it.

Once installed, open **http://localhost:8787**. On first visit, go to `/setup` to set the administrator password.

### Option 2: Docker Compose (manual)

```bash
git clone https://github.com/Autumn-27/ARTEX.git
cd ARTEX
cp .env.example .env          # Set POSTGRES_PASSWORD and optionally ANTHROPIC_API_KEY
docker compose up -d          # Pull the autumn27/artex image and start Postgres
# → http://localhost:8787
```

The image includes commonly used tools (ripgrep/curl/vim/npm/nmap, etc.). `./skills` and `./data` are persisted using bind mounts.

For remote MCP, select `http` (Streamable HTTP) or `sse` (legacy SSE) in system settings. Legacy SSE services usually establish an event stream with `GET /sse`, then receive JSON-RPC requests at the returned `/message?sessionId=...` endpoint. Set the URL to `/sse` and configure the header as `Authorization=Bearer <token>`.

### Option 3: Download a prebuilt binary (Releases)

Download the platform-specific ZIP from [Releases](https://github.com/Autumn-27/ARTEX/releases) and extract `artex`, `start.sh` (`start.bat` on Windows), `skills/`, and `config.example.json`:

```bash
cp config.example.json config.json   # Configure the database connection
./start.sh                           # → http://localhost:8787
```

> Start ARTEX with `start.sh` / `start.bat`, not by running `./artex` directly. These are supervisor scripts: they decide whether to restart after an exit code. **The [one-click page updater](#option-1-one-click-update-from-the-ui-recommended) relies on them to finish replacing the binary.** If you run `./artex` directly, it will not be restarted after an update.
>
> Run in the background with `nohup ./start.sh >artex.log 2>&1 &`.

### Option 4: Build a single binary from source

```bash
# 1) Export the frontend as static files
cd web && npm ci && npm run build:static && cd ..
# 2) Copy the frontend into the embedded asset directory
cp -r web/out server/webui/dist
# 3) Build (the embedui tag embeds the frontend)
CGO_ENABLED=0 go build -tags embedui -o artex ./cmd/artex
./start.sh
```

### Option 5: Build cross-platform release archives

`build.sh` builds and embeds the frontend, strips debug information with the Go linker, and packages release files as ZIPs. Release mode builds Linux amd64/arm64, macOS amd64/arm64, and Windows amd64 by default:

```bash
./build.sh --release
# Output: dist/artex-0.3.3-*.zip
```

UPX self-extracting binaries may be incompatible with some Linux kernels, virtualization environments, or security policies, so UPX is disabled by default. Set `ARTEX_TARGETS` to customize targets. If the target environment is known to be compatible, pass `--upx` to further reduce the binary size:

```bash
ARTEX_TARGETS=linux/amd64,windows/amd64 ./build.sh --release
./build.sh --target linux/amd64 --upx
```

---

## Updating

> Updates replace the application only; data is preserved. The Postgres `pgdata` volume, `./data` (JWT key / SQLite, etc.), and `./skills` are retained. **Database migrations do not need to be run manually**: every time `artex` starts, it idempotently reapplies `schema.sql` (including `ADD COLUMN` / `CREATE INDEX IF NOT EXISTS`), so restarting performs migrations. Back up `./data` and the database before updating.

### Option 1: One-click update from the UI (recommended)

On the **System Configuration** page (sidebar **System Configuration** → `/system/settings`), use the **Version and Updates** card to check for and install a release without logging in to the server.

After you click **Update**, ARTEX downloads the release for the current platform, verifies it against the release's `SHA256SUMS`, smoke-tests the new binary with `-h`, stages it as `artex.new`, and exits. `start.sh` / `start.bat` then relaunches the program and completes the replacement. The page waits for the new version and refreshes automatically.

- **A failed update does not leave a broken binary behind**: failed verification or smoke tests discard the staged file and keep the current version. If the new version fails to start three times in a row, it is rolled back to `artex.old`; the failed binary is retained as `artex.failed` for investigation.
- **You can roll back at any time**: the previous version is retained as `artex.old`, and the card provides **Roll back to previous version**. Database schema changes are not rolled back.
- **An update interrupts running tasks** because it restarts the process. Update while idle.
- **Development builds cannot self-update**: updates are disabled when the version is `dev` or `git describe` includes a suffix, preventing a release from overwriting a locally debugged binary.
- **Docker updates replace the program, not the image**: tools such as Playwright and nmap in the image are not updated, and recreating the container with `docker compose up -d` restores the version bundled in the image. To update the image too, run `docker compose pull artex && docker compose up -d artex`.
- If GitHub access requires a proxy, configure the **global proxy** on the same page; the update flow uses it. Updates download only from GitHub domains over HTTPS.

### Option 2: Update script

```bash
cd ARTEX
./update.sh
```

The script optionally runs `git pull` first, then offers **1: Docker update** or **2: local rebuild**, corresponding to `install.sh`:

- **1. Docker**: Optionally specify an image tag (press Enter to keep `.env`'s `ARTEX_TAG`, default `latest`), then run `docker compose pull` and `docker compose up -d`. Restarting on the new image applies migrations automatically.
- **2. Local**: Rebuild the static frontend and recompile `./artex`; restart the process to use the new binary.

### Option 3: Docker Compose (manual)

```bash
cd ARTEX
git pull                       # Update Compose files / scripts (optional)
# Select a version by setting ARTEX_TAG=v0.2.0 in .env; otherwise latest is used
docker compose pull artex
docker compose up -d artex     # Restart with the new image → schema migrates automatically
docker image prune -f          # Remove old images (optional)
```

### Option 4: Prebuilt binary (Releases)

Download the new ZIP from [Releases](https://github.com/Autumn-27/ARTEX/releases), stop the old process, replace `artex` and `skills/` (keep your `config.json` and `data/`), and restart:

```bash
cp -r <extracted-directory>/skills ./ && cp <extracted-directory>/artex ./
./start.sh
```

### Option 5: Build from source

```bash
git pull
cd web && npm ci && npm run build:static && cd ..
cp -r web/out server/webui/dist
CGO_ENABLED=0 go build -tags embedui -o artex ./cmd/artex
# Restart ./start.sh
```

---

## Configuration

**Database** (`config.json`, or override with `ARTEX_PG_DSN`):

```json
{
  "database": {
    "host": "127.0.0.1", "port": 5432,
    "user": "artex", "password": "yourpass",
    "dbname": "artex", "sslmode": "disable"
  }
}
```

**LLM**: `export ANTHROPIC_API_KEY=sk-...` (or `OPENAI_API_KEY`), or enter credentials on the UI's **LLM Configuration** page. Optional settings: `ARTEX_LLM_PROVIDER` / `ARTEX_LLM_MODEL` / `ARTEX_LLM_BASE_URL` / `ARTEX_LLM_PROXY`.

**Concurrency**: Set the number of work Agents per task in **System Settings** (default: 3).

**Common options**: `./start.sh -addr :8787 -proxy :8788` (`-addr` serves the frontend and API; `-proxy` is the traffic-recording proxy). The startup script passes all arguments through to `artex` unchanged.

### Reverse proxy deployment (HTTPS / port 443 only)

The frontend and API/SSE are served by one backend port (default `:8787`). The live activity stream uses a **same-origin** URL by default, so **`NEXT_PUBLIC_SSE_BASE` does not need to be configured**. Expose only port 443 publicly and keep 8787 on the private network.

SSE uses a persistent connection and continuous streaming. The reverse proxy **must disable buffering**; otherwise the browser connects but receives no events, and the activity stream appears to spin indefinitely. Nginx example:

```nginx
server {
    listen 443 ssl;
    server_name your.domain.com;
    # ssl_certificate / ssl_certificate_key ...

    location / {
        proxy_pass http://127.0.0.1:8787;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;

        # Required for SSE: disable buffering, use a long timeout and HTTP/1.1
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
    }
}
```

> Set `NEXT_PUBLIC_SSE_BASE` at **build time** only if SSE must use a different origin than the page (for example, a separate subdomain). This variable is baked into the static bundle during `next build`; setting it at container runtime has no effect.

---

## Development

### Manual finding retests

The **Retests** tab in task details lets you page through the task's findings, review previous conclusions and evidence, and start a retest manually. The current tab stays open while the retest runs, with a spinner and **Retesting** status. Once remediation is confirmed, the finding's status is updated.

Click **Retest** in a finding row or **Start retest** in the finding detail's **Finding Retest** section. Optionally provide a fix version, test conditions, or constraints. The system creates a separate retest Agent session and keeps the current page open. This entry point is available in flat, task-grouped, and asset views. While a retest is running, a spinner and **Retesting** status appear; open the associated session for details. When it ends, the **Retest** action is restored. Retests do not restart the original scan. Conclusions are **Still reproducible**, **Fixed**, or **Unable to confirm**; each conclusion, its evidence, and a session link are saved with the finding.

On first startup, the new backend seeds an editable **Finding Retest** (`retester`) Agent. Configure its prompt, LLM, run budget, and tools in Agent Management. It uses its assigned LLM, or the globally active configuration if none is assigned. When a retest session completes successfully with a **Fixed** conclusion, the system automatically marks the finding as fixed. In-progress, failed, stopped, or other conclusions leave its status unchanged. Original evidence and reports are always retained. You can also choose **Fixed** manually in the status menu. If the same finding is already being retested, the existing session is reused; retests can be restarted after stopping, failure, or a service restart.

Historical retest records are available from finding details and sessions, but are not yet included in finding report exports or task archives and are not automatically associated with traffic packages. Demo mode creates clearly labeled simulated records and does not contact real targets.

### Local development and tests

```bash
./dev.sh    # Backend (:8787) + traffic proxy (:8788) + frontend next dev (:5173) → http://localhost:5173
```

- Backend: `go run ./cmd/artex` (without `-tags embedui`, the frontend is not embedded)
- Frontend: `cd web && npm run dev` (`/api` is proxied to the backend with hot reload)
- Tests: `go test ./...`

---

## System Architecture

ARTEX is an **LLM-driven multi-Agent autonomous penetration testing system**: a monolithic Go backend (with the Next.js frontend embedded) and PostgreSQL. Agent capabilities are provided by the [`norma`](https://github.com/Autumn-27/norma) SDK (`agentcore` / `tool` / `permission` / `harness` / `memory` / `transcript`). Its core is a **dual-graph architecture**, supported by two autonomy mechanisms: **process-level information exchange between workers** and a **multi-round planner with a shared to-do list for stable attack chains**.

### Overall layers

```mermaid
flowchart TB
  subgraph FE["Frontend Next.js (embedded in single binary via go:embed)"]
    UI["Dashboard · Tasks · Assets · Coverage map · Traffic · Workspace · System settings"]
  end
  subgraph SRV["server (Go net/http)"]
    API["REST /api/* JWT auth SSE"]
    ENG["engine scheduling loop"]
    MGR["Manager task/engine/store lifecycle"]
  end
  subgraph AG["agent (norma SDK)"]
    GO["goals decomposition + scope extraction"]
    PL["planner (sole intent generator)"]
    WK["worker ×N"]
    MA["mainagent human-in-the-loop"]
  end
  subgraph DB["PostgreSQL"]
    AGRAPH["Asset graph assets / companies / task_scope"]
    EGRAPH["Exploration graph exploration_nodes / anchors / activity"]
  end
  subgraph SUB["Supporting subsystems"]
    PROXY["Traffic-recording proxy MITM + CA audit trail"]
    GUARD["guard / intercept tool approval gate"]
    ENR["enrich asynchronous DNS / HTTP enrichment"]
    EXT["MCP · skills · memory · report"]
  end

  UI -->|HTTP| API
  API --> MGR --> ENG
  ENG --> PL
  ENG --> WK
  API --> MA
  API --> GO
  PL --> DB
  WK --> DB
  MA --> DB
  GO --> DB
  WK -->|"Bash / HTTP fully audited"| PROXY
  WK --> GUARD
  WK --> ENR
  PL -.-> EXT
  WK -.-> EXT
  MA -.-> EXT
```

| Layer | Responsibilities |
| --- | --- |
| **Frontend** | Next.js static export embedded in a single binary with `go:embed`; visualizes tasks, assets, exploration paths, and coverage; provides human-in-the-loop chat |
| **server** | `net/http` routes, JWT authentication, and SSE; `Manager` owns the lifecycle of tasks, engines, and DB stores |
| **engine** | One `plannerLoop` plus N worker goroutines per task; intent claiming, timeout/pause/drain |
| **agent** | goals / planner / worker / mainagent; `ToolSet` exposes both graphs as LLM tools |
| **db** | PostgreSQL persistence for both graphs (pgx); schema is embedded with `go:embed` and idempotently applied on every startup |
| **Supporting systems** | Recording MITM proxy, approval gate, asynchronous enrichment, MCP/skills/memory/reports |

### Dual-graph architecture: exploration graph + asset graph

The system separates **what the goal is** from **how far testing has progressed**, using two independent graphs linked by anchors:

- **Asset graph (globally shared)**: a shared source of truth for assets across tasks. Nodes are `root_domain / subdomain / ip / service / app / endpoint` and belong to a company. The program computes parent-child relationships (domain → subdomain → service → endpoint) and deduplication keys; Agents submit only raw data.
- **Exploration graph (per task)**: records the thinking and progress of one task. Nodes are `goal / intent / fact / finding / hint`, joined by edges such as `spawns / derived_from / yields / proves` into a **lineage chain** that answers which facts led to a direction and what it produced.
- **Anchors link the graphs**: `exploration_anchors(node_id, asset_id)` ties intents, facts, and findings to specific assets. This makes it possible to see which assets an exploration direction targeted and, from an asset, which intents tested it and what facts they produced. It also supports **asset test coverage** and the **asset coverage map** (in-scope assets with tested assets highlighted).

```mermaid
flowchart LR
  subgraph EG["Exploration graph (per task · progress chain)"]
    direction TB
    G["goal"]
    I1["intent A"]
    F1["fact"]
    I2["intent B"]
    FD["finding"]
    G -->|spawns| I1
    I1 -->|yields| F1
    F1 -->|derived_from| I2
    I2 -->|proves| FD
  end
  subgraph AG["Asset graph (shared globally · source of truth)"]
    direction TB
    RD["root_domain"]
    SD["subdomain"]
    SV["service"]
    EP["endpoint"]
    RD --> SD --> SV --> EP
  end
  I1 -. anchor .-> SD
  F1 -. anchor .-> SV
  I2 -. anchor .-> EP
  FD -. anchor .-> EP
```

> **Division of responsibilities:** The **planner** reads the exploration graph, evaluates goals, and adds **intents** to the frontier only for new, uncovered directions. A **worker** claims one intent, executes it with real tools, writes discovered assets/facts/findings to both graphs, and stops. The asset graph stores shared facts; the exploration graph tracks each task's progress.

### Engine and intent lifecycle (an exploration loop)

The engine is an **event-driven** loop: a graph change wakes the planner; the planner assigns intents; workers claim and execute them, write results back, and trigger the next round—until the goal is proven (`prove_goal`).

```mermaid
sequenceDiagram
  autonumber
  participant EV as Graph-change debounce
  participant P as planner
  participant FR as intent frontier
  participant W as worker
  participant PX as recording proxy
  participant DB as dual graphs + activity

  EV-->>P: wake
  P->>DB: read state (graph_overview prefetch + coverage/scope)
  P->>FR: assign 0..N intents (with asset_ids)
  Note over P,FR: Most wake-ups assign zero intents—no new direction means stop
  W->>FR: claimNext one intent
  W->>DB: get raw assets for the intent's asset_ids as initial context
  W->>PX: execute real tools (Kali / Bash / HTTP)
  PX-->>W: response (fully audited + CA verification)
  W->>DB: write fact / asset / finding + activity for each step
  DB-->>EV: graph changed
  EV-->>P: wake again (loop)
```

### Process-level information exchange between workers

During deep exploration, useful observations (an error, a response fragment, a hidden parameter) may occur in a worker's **execution trace** without becoming a formal fact. To avoid duplicated work and let later workers build on earlier ones, workers can search traces across work items:

- `search_all_worker_traces(q)`: keyword-search execution traces from **other work items in the current task**, automatically excluding the current intent's steps; results include `intent_id`.
- `list_worker_traces` / `get_worker_trace(intent_id, step_ids=[...])`: list completed work, then retrieve the full content of specific steps from a work item.

Thus, even if no corresponding fact exists in the exploration graph, later workers can reuse observations from earlier execution. **Information flows between workers at execution-trace granularity**, while each worker remains scoped to its assigned intent.

```mermaid
flowchart LR
  WA["worker A (intent #12)"] -->|"each activity step"| ACT[("Exploration graph · activity trace store")]
  WB["worker B (intent #34)"] -->|"each activity step"| ACT
  WC["worker C (intent #56)"] ==>|"1) search_all_worker_traces(q)"| ACT
  ACT ==>|"2) matching A/B steps (excluding self)"| WC
  WC ==>|"3) get_worker_trace(id, step_ids)"| ACT
  ACT ==>|"4) return full trace contents"| WC
```

### Multi-round planner with a shared to-do list → stable attack chains

Real attack chains often consist of multiple dependent steps (for example, find an injection point → obtain credentials → move laterally → escalate privileges). Dispatching all of them in parallel creates disorder. The planner therefore maintains a **task-scoped planning to-do list shared across wake-ups**:

- The planner is event-driven: each graph change wakes it, but **each wake-up is a fresh session**. The shared to-do list lets it record a serial exploitation chain once and dispatch intents step by step over subsequent rounds, rather than expanding the whole chain in advance in one round.
- Each round dispatches only the next step whose prerequisites are complete and whose required facts exist, then updates the list (marking fact-satisfied steps complete).

```mermaid
flowchart TB
  subgraph TODO["Shared to-do list (retained per task · persists across wake-ups)"]
    direction LR
    T1["1 Injection point [complete]"]
    T2["2 Obtain credentials [in progress]"]
    T3["3 Lateral movement [prerequisite pending]"]
    T4["4 Privilege escalation [prerequisite pending]"]
    T1 -. prerequisite satisfied .-> T2 -.-> T3 -.-> T4
  end
  R1["Wake-up 1: dispatch intent 1"] --> T1
  R2["Wake-up 2 (step 1 produced a fact): dispatch intent 2"] --> T2
  R3["Wake-up 3 (step 2 produced a fact): dispatch intent 3"] --> T3
```

This keeps attack chains **progressing reliably without repetition or out-of-order execution** despite the event-driven, stateless-session environment—a key part of ARTEX's ability to autonomously complete multi-step exploitation chains.

---

## Community

Follow the **SecSentry** WeChat Official Account by scanning the QR code, then send a private message through the account to join the discussion group.

<div align="center">

<img src="screenshots/wx.png" alt="SecSentry WeChat Official Account" width="480" />

</div>

---

## References

https://github.com/oritera/Cairn

## License and Disclaimer

### Open-source license

This project is licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)**. See the repository's [LICENSE](LICENSE) file for the complete terms.

Anyone may use, modify, and distribute this project, but **derivative works must also be released under AGPL-3.0**. In particular, **if you modify this project and provide it to users over a network (for example, as an online service), you must make the complete corresponding source code available to those users**.

> ⚠️ **Important:** The open-source license itself does not restrict how the software may be used. The following **Use Restrictions** and **Disclaimer** are additional terms and statements from the author and must be followed.

**ARTEX is for personal learning, code study, and local technical verification only. It must not be used to conduct actual tests against any online system or website.**

### Permitted use

- Reading, learning from, and studying this project's source code, and verifying technical principles in an **isolated local environment** only.
- Personal learning, academic research, code review, and other non-offensive purposes.

### Prohibited use

- **Do not use this tool to scan, probe, exploit, or attack any website, online service, or networked system**, regardless of authorization or asset ownership.
- Do not use this tool for any actual penetration test, offensive/defensive exercise, or production environment.
- Do not use this tool for unauthorized access, data theft, extortion, denial of service, or any destructive or criminal activity.
- Do not use this tool in violation of the laws or regulations of your country or region.

### Compliance responsibility

Users are solely responsible for complying with all cybersecurity, data protection, and computer-crime laws and regulations in their country or region. In mainland China, this includes but is not limited to the Cybersecurity Law, Data Security Law, Personal Information Protection Law, and relevant judicial interpretations. **Users bear all legal responsibility and consequences arising from their use of this tool.**

### Disclaimer

This project is provided **"AS IS"** without any express or implied warranty. The authors and contributors are not liable for any direct or indirect loss, data loss, system damage, or legal dispute resulting from use of this tool, whether or not it is used appropriately. **By downloading, installing, or using this project, you acknowledge that you have read, understood, and agreed to all of the terms above.**
