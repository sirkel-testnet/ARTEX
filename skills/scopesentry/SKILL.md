---

## name: scopesentry-mcp
description: Manage the ScopeSentry security scanning platform (projects, tasks, templates, assets, and nodes) through ScopeSentry MCP. Use when the user mentions ScopeSentry, MCP, API keys, scan tasks, or asset queries.

# ScopeSentry MCP Guide

For users of an **already deployed ScopeSentry instance**. Connect to the platform through Cursor (or another MCP client); no local source code is required.

## 1. Setup

### 1.1 Confirm the service is reachable

- Default Web interface: `http://<host>`
- MCP endpoint: `http://<host>/mcp` (if a reverse proxy or frontend proxy is in front, use the actual `/mcp` URL)

### 1.2 Create an API key

1. Sign in to the ScopeSentry Web interface in a browser.
2. Open the **API Key** management page and create a key (or use the endpoint provided by an administrator).
3. Save the returned `ssk_...` string (**it is displayed only once**).

### 1.3 Configure Cursor MCP

Cursor → Settings → MCP → Add server:

```json
{
  "mcpServers": {
    "scopesentry": {
      "url": "http://<your-host>:8082/mcp",
      "headers": {
        "X-API-Key": "ssk_your-key"
      }
    }
  }
}
```

You can also use: `Authorization: Bearer ssk_your-key`

After configuration, restart MCP or reload Cursor, then confirm that tools such as `list_projects` and `list_assets` appear in the tool list.

---

## 2. Tool overview

| Tool | Purpose |
| --- | --- |
| `list_projects` | Project tree grouped by tag (includes project IDs) |
| `list_projects_data` | Paginated project list, searchable by name |
| `get_project` | Project details |
| `create_project` | Create a project |
| `list_tasks` | Scan task list |
| `get_task` | Task details |
| `list_scan_templates` | Scan template list |
| `get_scan_template` | Template details |
| `list_plugin_modules` | Scan pipeline module names |
| `list_plugins` | Available plugins (including hashes and default parameters) |
| `create_scan_template` | Create a scan template |
| `create_scan_task` | Create a scan task |
| `list_assets` | Query assets of various types (paginated list) |
| `count_assets` | Count assets (`/api/assets/common/total`) |
| `get_asset_detail` | Asset or vulnerability details |
| `add_asset_tag` | Add a tag to an asset |
| `list_nodes` | Scan node list |

Use each tool's MCP schema as the source of truth for its parameters. `list_assets` and `count_assets` use the same `search` and `filter` syntax; review the `list_assets` description before querying assets.

When you need a total count, use `count_assets` (the equivalent of the Web pagination total endpoint) rather than repeatedly paging through `list_assets`.

---

## 3. Common workflows

### 3.1 Query assets by project

When the user or context **already specifies a project**, prefer `filter.project` to narrow the scope and avoid slow responses from querying across projects. A project filter is not required when no specific project is known.

1. Use `list_projects` or `list_projects_data` to get the target project's **ObjectID** (`id` / `children[].value`).
2. Pass it as `filter.project` to `list_assets` (**use the ID, not the project display name**).

```json
{
  "asset_type": "asset",
  "pageIndex": 1,
  "pageSize": 20,
  "search": "domain=^example.com",
  "filter": {
    "project": ["<project ObjectID>"]
  }
}
```

### 3.2 Create a scan task

1. Use `list_nodes` to get the names of online nodes.
2. Use `list_scan_templates` or `create_scan_template` to get the template **ObjectID**.
3. For `create_scan_task`, `name` and `node` are required; set `template` to the template ID (not the template name).

**Target source `targetSource` (same as the Web interface):**

| targetSource | Description | Required parameter |
| --- | --- | --- |
| `general` | Enter targets directly | `target` |
| `project` | Read targets from a project | `project` (array of project ObjectIDs) |
| `asset` | Search the Web asset library | `search`; optional `project`, `filter`, `targetNumber` |
| `RootDomain` | Search the root-domain library | `search`; optional `project`, `filter`, `targetNumber` |
| `subdomain` | Search the subdomain library | `search`; optional `project`, `filter`, `targetNumber` |
| `UrlScan` | Search URL scan results | `search`; optional `project`, `filter`, `targetNumber` |
| `*Source` (for example, `subdomainSource`) | Create from items selected/searched on the asset page | Use `search` when `targetTp=search`; use `targetIds` when `targetTp=select` |

**Example — scan root domains directly:**

```json
{
  "name": "example-subdomain-collection",
  "node": ["node-1"],
  "template": "<template ObjectID>",
  "targetSource": "general",
  "target": "example.com\nfoo.com",
  "project": ["<project ObjectID>"]
}
```

**Example — continue scanning from the subdomain library (filtered by the previous task name):**

```json
{
  "name": "example-ports-and-vulnerabilities",
  "node": ["node-1"],
  "template": "<follow-up module template ObjectID>",
  "targetSource": "subdomain",
  "search": "task==\"example-subdomain-collection\"",
  "project": ["<project ObjectID>"]
}
```

### 3.3 Collect complete information for root domains (two stages recommended)

When the input is a **root domain** and you need **complete information collection**, split the work into two scans rather than running the entire pipeline at once.

**Why:** Distributed tasks are dispatched per **individual target**. When a root domain is the target, the node assigned that root domain also runs later modules on the subdomains it discovers. This can lead to uneven load, slow scans, and errors.

**Recommended practice:**

1. **Stage 1 — subdomain discovery only**
   - `targetSource`: `general`
   - `target`: all root domains (one per line)
   - Template: enable only `SubdomainScan` and `SubdomainSecurity` (subdomain scanning and subdomain takeover checks)
   - Use `get_task` to wait for the task to finish.

2. **Stage 2 — follow-up modules**
   - `targetSource`: `subdomain`
   - `search`: `task=="<stage 1 task name>"` (exact task-name match)
   - Optionally set `project` to narrow the scope.
   - Template: port scanning, asset mapping, vulnerability scanning, etc. (`SubdomainScan` can be omitted)
   - Subdomains are dispatched to nodes as individual targets, enabling better parallelism.

Alternatively, filter by task name on the **Subdomains** asset page in the Web interface, then use **Create task from subdomains** to achieve the same result.

```mermaid
flowchart LR
  A[Root domain list] --> B[Stage 1: general + SubdomainScan]
  B --> C[Subdomains added to asset library]
  C --> D[Stage 2: subdomain + task==stage 1 task name]
  D --> E[Port / asset / vulnerability modules]
```

### 3.4 Create a scan template

1. `list_plugin_modules` → module name list.
2. `list_plugins` (optionally filter by `module`) → each plugin's `hash` and default `parameter`.
3. `create_scan_template`: use `modules` to specify a mapping of modules to arrays of plugin hashes.

---

## 4. Asset queries (`list_assets` / `count_assets`)

`count_assets` and `list_assets` use the same `asset_type`, `search`, and `filter` parameters. `count_assets` returns `{ "total": N }` and corresponds to `/api/assets/common/total` in the Web interface.

```json
{
  "asset_type": "subdomain",
  "search": "task==\"some-task-name\"",
  "filter": {"project": ["<project ObjectID>"]}
}
```

**Performance guidance (applies to `list_assets` and `count_assets`):** When a project is known, use `filter.project` to narrow the scope. For indexed fields in `search`, prefer exact `==` or prefix `^` matching (see [4.3](#43-search-expression)) to avoid slow broad `=` fuzzy searches. A project filter is not required when no project context is available.

See the table in [4.4](#44-exact-filtering) for asset types that support `filter.project`.

### 4.1 Asset types `asset_type`

`asset`, `RootDomain`, `subdomain`, `app`, `mp`, `UrlScan`, `SensitiveResult`, `DirScanResult`, `crawler`, `vulnerability`, `PageMonitoring`, `IPAsset`, `SubdomainTakerResult`

Alias examples: `web` → `asset`, `vuln` → `vulnerability`, `ip` → `IPAsset`, `url` → `UrlScan`

### 4.2 Parameters

| Parameter | Description |
| --- | --- |
| `pageIndex` / `pageSize` | Pagination; defaults to 1 / 20 |
| `search` | Search expression (see below) |
| `filter` | Exact-filter JSON (see below) |
| `sort` | Sorting by `length` is supported only for UrlScan and DirScanResult |
| `sid` | Sensitive rule name; only for SensitiveResult |

`search` and `filter` **can be used together**.

### 4.3 `search` expression

Custom DSL (**not SQL**):

| Operator | Meaning | Index use | Example |
| --- | --- | --- | --- |
| `=` | Fuzzy match (regex) | No index | `domain=example` |
| `==` | Exact match | **Indexed** | `port==443` |
| `!=` | Exclude | — | `port!="80"` |
| `&&` | AND | — | `domain==example.com && port==443` |
| `||` | OR | — | `title=admin || body=login` |

**Indexes and operators:** Fields such as `domain`, `ip`, `port`, and `title` are indexed, but only exact `==` matches or prefix matches with a value beginning with `^` (for example, `domain=^example.com`) use the index. **`=` becomes a fuzzy regex match and cannot use the index**, so it may be slow on large datasets.

**Search fields available for all types:** `tag`, `task` (task name), `rootDomain`

**Do not put `project` in `search`**; it is invalid and may error when combined with `&&`. Use `filter.project` to filter by project.

**Common search fields by type:**

| asset_type | Fields |
| --- | --- |
| asset | domain, ip, port, service, app, title, statuscode, icon, banner, type, body, header |
| RootDomain | domain, icp, company |
| subdomain | domain, ip, type, value |
| app | name, icp, company, category, description, url, apk |
| mp | name, icp, company, category, description, url |
| UrlScan | url, input, source, resultId, type |
| SensitiveResult | url, sname, body, info, md5 |
| DirScanResult | url, statuscode, redirect, length |
| vulnerability | url, vulname, matched, request, response, level |
| crawler | url, method, body, resultId |
| PageMonitoring | url, hash, diff, response |
| IPAsset | ip, domain, port, service, webServer, app |
| SubdomainTakerResult | domain, value, type, response |

**Search examples:**

- `domain==www.example.com && port==443` (exact match; uses the index)
- `domain=^example.com` (prefix match; uses the index)
- `ip==192.168.1.1`
- `task=="some-task-name"`
- `level==high` (vulnerability)
- `statuscode==200` (DirScanResult)

Use `=` only when a fuzzy substring match is needed, such as `title=admin` (not indexed; pair it with a project or other scope-limiting condition where possible).

### 4.4 Exact `filter`

A JSON object: multiple values for the same key are combined with **OR**; different keys are combined with **AND**.

**Prefer `project` when a project is known:** If the user or context identifies a project and the asset type supports `project`, include it to narrow the scope. It is not required when no project is known.

| Filter key | Meaning | Value |
| --- | --- | --- |
| `project` | Owning project | **ObjectID**; get it with `list_projects` / `list_projects_data` |
| `task` | Source task | **Task name**; use the `name` from `list_tasks` |
| `port` | Port | For example, `"443"` |
| `service` | Service/protocol | For example, `"https"` |
| `app` | Application fingerprint | For example, `"Nginx"` |
| `icon` | Icon hash | |
| `statuscode` | HTTP status code | Mainly used for asset |
| `status` | Status | UrlScan/DirScan HTTP code; vulnerability/sensitive information processing status |
| `level` | Vulnerability severity | critical / high / medium / low / info |
| `type` | Type | For example, subdomain record types A and CNAME |
| `color` | Sensitive rule color | SensitiveResult |
| `sname` | Sensitive rule name | SensitiveResult |
| `tags` | Tags | |

**Filter keys by type:**

| asset_type | Filter keys |
| --- | --- |
| asset | project, port, service, app, icon, statuscode, type, task, tags |
| RootDomain | project, tags |
| subdomain | project, type, task, tags |
| app / mp | project, tags |
| UrlScan | status, tags |
| DirScanResult | status, tags |
| SensitiveResult | status, color, sname, tags |
| crawler | project, task, tags |
| vulnerability | project, level, status, task, tags |
| PageMonitoring / SubdomainTakerResult | tags |
| IPAsset | project, port, service, app |

**Filter example:**

```json
{"project": ["<project ObjectID>"], "port": ["443"]}
```

**Combined query example:**

```json
{
  "asset_type": "asset",
  "search": "domain=^baidu && port==443",
  "filter": {"project": ["<project ObjectID>"]},
  "pageIndex": 1,
  "pageSize": 10
}
```

**Notes:**

- When a project is known, prefer `filter.project` where supported; it is optional without project context.
- Do not set `filter.project` to a project display name.
- Use `==` for known values and `^` for prefixes; avoid broad `=` fuzzy matches on large tables.
- For UrlScan, filter HTTP status with `filter.status`; for DirScanResult, use `statuscode==200` in `search`.
- To filter SensitiveResult by rule name, use `sname=rule-name` in `search` or `filter.sname`.

### 4.5 Sorting `sort`

Supported only for **UrlScan** and **DirScanResult**:

```json
{"length": "ascending"}
```

Other types ignore `sort` and use the default time ordering.

---

## 5. Scan template module names

`TargetHandler`, `SubdomainScan`, `SubdomainSecurity`, `PortScanPreparation`, `PortScan`, `PortFingerprint`, `AssetMapping`, `AssetHandle`, `URLScan`, `WebCrawler`, `URLSecurity`, `DirScan`, `VulnerabilityScan`, `PassiveScan`

---

## 6. Troubleshooting

| Symptom | Resolution |
| --- | --- |
| No MCP tools | Check the URL, API key, and whether ScopeSentry is running. |
| 401 / 403 | Create or replace the API key. |
| Assets not found | Confirm `filter.project` is an ObjectID; do not put `project` in `search`. |
| Template/task creation fails | `template` must be a template ObjectID; `node` must be the name of an online node. |
| Query is slow or stuck | If a project is known, add `filter.project`; use `==` or the `^` prefix for indexed fields in `search`, avoid `=`, and reduce `pageSize`. |

---
