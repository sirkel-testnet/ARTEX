---
name: api-recon
description: Use this skill when collecting website API endpoints.
---

# API Recon (Frontend API Reconnaissance)

With **authorization**, discover as completely as possible: **backend APIs** (paths, methods, parameters, response bodies), **frontend routes**, and **UI feature triggers** (tabs, dialogs, table actions, etc.).

---

## Scope and prohibitions (agents must read; violations are out of scope)

This skill is **only for API and parameter-surface reconnaissance**, not vulnerability discovery or exploitation.

### Task boundaries

| Scope | Allowed | Prohibited |
|---|---|---|
| **Target** | Enumerate paths, methods, parameters, routes, and UI trigger points | SQLi/XSS/authorization bypass/brute force/vulnerability fuzzing, request-tampering attacks, destructive operations |
| **Authentication** | Use hooks and stubs/mocks to bypass the **client-side** login gate | Ask the user for or guess credentials; submit a real login form |
| **Runtime** | Hook interfaces without credentials and use mock responses to render the SPA's post-login shell | Flows that require a real backend session to continue |

### Dynamic analysis without credentials (default for Phase 3)

1. Use `preload.js` / `runtime_harvest.js` to **intercept and stub** bootstrap interfaces such as login, permissions, and menus.
2. Return mock bodies for business queries with a **valid structure, successful business status code, and optionally empty data**.
3. This lets the frontend render post-login pages without a backend or in a 401 environment, triggering more XHR/fetch/WebSocket requests.
4. **Empty data, blank tables, and placeholder UI are expected**—do not switch to real login or vulnerability testing because of them.

**In short:** use mocks to expose frontend routes and mount components; **record outbound requests only**. The backend response is not the focus; what matters is **which other requests the frontend sends**.

### Hard workflow prohibitions

| Prohibited | Alternative |
|---|---|
| Before Phase 1 is complete, grep/curl/Read the main entry `index-*.js` to extract API paths | Run `OUTDIR/harvest_static.py` |
| Write replacement scripts such as `extract_apis.py` instead of using harvest | Modify `OUTDIR/harvest_static.py` and rerun it |
| Repeat the same failed grep/command ≥2 times | Change approach: read tool_logs, modify harvest, or consult the reference |
| Skip gates A/B and run the original in `scripts/` directly | Copy it to OUTDIR and adapt it to the target |
| Authenticate with real usernames/passwords, OTP, OAuth, etc. | Use stubs/mocks (see above) |
| Skip stubbing to obtain “real data” and perform authorization-bypass/injection tests | Record outbound requests only; that is the recon boundary |
| Delete, export sensitive data, perform bulk writes, or take other irreversible actions | This also applies to coverage clicks |
| Claim all pages and interfaces were found without runtime and dynamic enumeration | See “Definition of done” or state the limitations |
| Claim all parameters are known without a parameter-trigger matrix and diff | Use the Phase 3b matrix and Phase 5 diff |
| Infer required/optional status from a single runtime sample | Use multi-sample diffs or infer from validation rules/errors |

---

## Two-layer model and run modes

| Layer | Output | Limitations |
|---|---|---|
| **Static** (JS bundle) | All endpoint paths, route drafts, candidate fields at request-building sites | No HTTP methods; parameters require Phase 1b; misses URLs assembled at runtime |
| **Runtime** (live session) | Methods, body, responses, dynamic URLs, WS/SSE; multi-sample diffs to complete parameters | A page must actually render to send requests; one sample is insufficient to determine required/optional fields |

| Run mode | Engine | Use |
|---|---|---|
| **depth** | `runtime_harvest.js` (Puppeteer) | API inventory, METHOD/params/response bodies, WS/SSE, reproducible batch runs |
| **coverage** | browser + `preload.js` | Click tabs/dialogs/table controls for deeper feature coverage |
| **both** | depth followed by coverage | Most complete; takes the longest |

**Parameter methodology** (no universal script): find paths with harvest/regex; investigate parameters using **anchor-window expansion + UI binding chain + multi-sample diff + error-based inference** (grep recipes in section J of [reference.md](reference.md)).

---

## Definition of done

Recon may be reported complete only when all conditions are met:

- [ ] **Static**: Phase 1 harvest produced `api_static.txt`, `routes.txt`, and `js/`.
- [ ] **Runtime**: At least one of depth or coverage was completed; coverage/both requires an **active hook and a dynamic enumeration loop**.
- [ ] **Shell access**: Visiting a business path does not end up at `/login` (check hash routes).
- [ ] **Parameters**: For coverage/both, complete the parameter-trigger matrix and produce `param_samples.json`; merge into `params_merged.json` in Phase 5.
- [ ] **Depth** (if module pages are blank): Reconstruct the Phase 4 permission tree and rerun until **module-level APIs** appear (not only locale/bootstrap APIs).
- [ ] **Delivery**: All Phase 5 outputs are present (see the Phase 5 output table); `insert_assets` has written service and endpoint assets.

---

## Scripts and gates

Everything in `scripts/` is a **reference template**. **Do not** run the original as-is and treat it as the final result.

**Rule:** read it first → adapt it for the target → write the copy to `OUTDIR` (such as `recon/`) → document changes in `CHANGES.md`. If it does not fit, rewrite according to the methodology and borrow only its structure.

| Gate | When | Reference script → OUTDIR copy | Common required changes |
|---|---|---|---|
| **A (static)** | After Phase 0, before the **first** harvest/spider run | `harvest_static.py` / `spider_mpa.py` | **Default regexes work for most sites**; change endpoint regexes, webpack/Vite `publicPath`, or MPA exclude/cookie settings only when the manifest/dialect differs |
| **B (runtime)** | After Phase 2, before depth/coverage | `runtime_harvest.js` / `preload.js` + `config.json` | Cookie/localStorage keys, neutralized success values, stubs, login regex, API prefixes, hash/history |

**Required SPA sequence** (do not reorder; Phase numbering takes precedence over “explore first, script later”):

| Step | Required | Prohibited |
|---|---|---|
| After Phase 0 | Next Bash command = `python3 OUTDIR/harvest_static.py <URL> OUTDIR` | curl/grep/Read the main entry `index-*.js` (usually >500KB) |
| Gate A | Copy script → make small changes as needed → **run immediately** | Manually extract APIs first and decide later whether to harvest |
| Before Phase 1 is complete | Validate outputs with `wc -l`; on 404, modify harvest and retry | Write an extract script; repeatedly grep URLs that were not downloaded |
| From Phase 1b onward | grep only `OUTDIR/js/*.js` | Use the main bundle instead of harvest |

- ✅ Copy `harvest_static.py` → optionally adjust regex → **run immediately**
- ❌ curl the main bundle → grep repeatedly → write a temporary extract script → harvest last
- **MPA**: After Phase 0, the next Bash command = `python3 OUTDIR/spider_mpa.py ...`

---

## Tool and output constraints

| Constraint | Description |
|---|---|
| Large files | **Do not** Read/grep `index-*.js` files >100KB into context; process them with scripts in OUTDIR |
| grep output | Must use `\| head -20` or `-m 5`; keep only path summaries in the conversation, not bundle snippets |
| Validation | Use `wc -l` and `ls \| wc -l`; do not Read entire directories |
| Initial regex exploration | Optional, ≤1 time, only small chunks ≤50KB or HTML; use harvest as the authoritative static output |
| Reference | Recipes/templates/troubleshooting are in [reference.md](reference.md); do not inline a duplicate copy |

---

## Execution roadmap

```
Phase 0 classify + OUTDIR
  → Gate A → Phase 1 harvest (★ run immediately ★)
  → Phase 1b parameter reverse engineering
  → Phase 2 three authentication gates → config.json
  → Gate B → Phase 3 runtime + parameter matrix
  → Phase 4 permission tree (if needed) → rerun Phase 3
  → Phase 5 merge report + insert_assets: bulk-insert every discovered service and endpoint API asset; do not omit any discovered assets
```

Check off steps in order; **do not proceed to the next phase until the previous step is complete**.

1. [ ] **Phase 0**: Initial SPA/MPA classification; create `OUTDIR` → [Phase 0](#phase-0--classification)
2. [ ] **Gate A + Phase 1**: Copy script → **immediately** harvest → validate with `wc -l` → [Phase 1](#phase-1--static)
3. [ ] **Phase 1b**: Anchor-window expansion + binding layer → `param_candidates.json` → [Phase 1b](#phase-1b--parameter-reverse-engineering)
4. [ ] **Phase 2**: Three authentication gates → `config.json` → [Phase 2](#phase-2--three-authentication-gates)
5. [ ] **Gate B**: Adapt runtime scripts → [Phase 3](#phase-3--runtime)
6. [ ] **Phase 3**: depth / coverage / both; confirm shell access; parameter-trigger matrix → `param_samples.json`
7. [ ] **Phase 4** (if needed): Permission tree → patch stubs → rerun Phase 3 → [Phase 4](#phase-4--permission-tree-reconstruction)
8. [ ] **Phase 5**: Merge outputs + report + `insert_assets` → [Phase 5](#phase-5--merge-and-report)

---

## Phase 0 — Classification

Fetch the entry HTML and **create `OUTDIR`** (do not modify `scripts/` inside the skill):

- **SPA**: Empty shell + `<div id=app>` + chunks → Phases 1–5
- **MPA**: SSR + `<form>`, no endpoint bundle → after Gate A:

```bash
python3 recon/spider_mpa.py <BASE_URL> <OUTDIR> [--cookie "session=..."] [--max 300] [--depth 5] [--exclude "logout|delete|destroy"]
```

Outputs: `forms.txt`, `links.txt`, `api_inline.txt`. If an SPA has approximately zero forms, continue to Phase 1.

---

## Phase 1 — Static

Follow [Scripts and gates](#scripts-and-gates) and [Tool and output constraints](#tool-and-output-constraints).

```bash
python3 recon/harvest_static.py <BASE_URL> <OUTDIR>
```

Harvest parses HTML scripts → webpack/Vite manifest → downloads all lazy chunks → produces `js/`, `api_static.txt`, `routes.txt`, and `chunkmap.txt`.

```bash
wc -l OUTDIR/api_static.txt OUTDIR/routes.txt
ls OUTDIR/js | wc -l
```

- Compare the chunk count with the manifest; for 404s, modify harvest and retry rather than manually curling each chunk.
- If `api_static.txt` has too few entries, broaden the endpoint regex inside OUTDIR and rerun (see reference).

### Phase 1b — Parameter reverse engineering

Paths come from Phase 1; parameter fields require separate reconnaissance. See [Tool and output constraints](#tool-and-output-constraints) for grep rules.

**Completion criteria**: For important interfaces, determine field names, transport locations, inferred types, whether fields are required, sample values, and confidence.

#### 1b.0 — Transport shape

| Shape | Parameter location | Static clues to inspect first |
|---|---|---|
| REST JSON | body + query | `(params\|data\|body)\s*:\s*\{` near the path anchor |
| GraphQL | `variables` | gql template, `$page: Int` |
| Traditional form | urlencoded | `<form>`, `FormData` |
| File upload | multipart | `FormData.append` |
| Path parameters | `/user/:id` | Route table + `useParams` / `$route.params` |
| Encryption/signing | Wrapped in `sign`/`data` | Arguments to the encryption function hook (reference section D) |

For each interface, record `transport: query|json|form|graphql|encrypted`.

#### 1b.1 — Anchor-window expansion

Use a known path as an anchor and expand the search window to find the request-building object:

```bash
grep -n '\"/api/user/list\"' OUTDIR/js/*.js | head -20
grep -rhoaE '.{0,120}("/api[^"]+").{0,200}' OUTDIR/js/*.js | head -20
grep -rhoaE '(params|data|body|payload)\s*:\s*\{' OUTDIR/js/*.js | head -20
```

| Wrapper layer | Parameter clues |
|---|---|
| axios instance | `data` / `params` |
| Shared request function | Interceptor-injected global fields |
| OpenAPI client | Generated method signature |
| React Query / SWR | Second hook argument |
| Vue composable | Composable arguments |

Type information may remain in `yup`/`zod`/rules, `Form.Item name=`, or embedded Swagger.

→ `param_candidates.json`: `{ path, fields[], source: "static-callsite", confidence }`

#### 1b.2 — Binding layer

```
Form field → onFinish/handleSubmit → transform → API payload
```

| Binding source | Method |
|---|---|
| Form submit | Follow submit → transform → API |
| Table search | `getFieldsValue()` → `params` |
| Route | `:id` / `?tab=` |
| Interceptor | Global `tenantId`, pagination, sign |
| Enum select | `options` → API enum value |

Use the DevTools call stack to trace upward from `fetch`/`XHR.send` to the request-building function.

#### 1b.3 — Three request-building questions (≠ the three Phase 2 authentication gates)

| Question | What to determine |
|---|---|
| **Assembly** | Where the payload is built; signs of transformation |
| **Validation** | required, pattern, enum |
| **Transport** | path / query / body / multipart / headers |

Also inspect globally injected fields at the interceptor gate (Phase 2), such as Authorization, `X-Tenant-Id`, and sign.

#### 1b.4 — Connection to Phase 3

Candidate fields come from static analysis/binding-layer tracing. **Required/optional/conditional dependencies** must be established with the Phase 3 parameter matrix, diffs, and Phase 5 error-based inference.

---

## Phase 2 — Three authentication gates

grep in `OUTDIR/js/` (with `head`) and write `config.json` (recipes in reference):

| Gate | Question | Keywords |
|---|---|---|
| **Render gate** | How is login state determined? | `isLogin`, `getToken`, Cookie/localStorage |
| **Interceptor gate** | What triggers a redirect to `/login`? | `response_code`, `errno`, axios interceptor |
| **Content gate** | Where do menus/permissions come from? | `menu`, `permission`, `role`, `acl`, `routes` |

Do not assume a localStorage key is a credential; confirm it from the chunk/request chain.

**Exit = Gate B**: Record findings in `config.json` and adapt `OUTDIR/runtime_harvest.js` / `preload.js`.

### Phase 2b — API observation (optional)

Use `preload.js` in OUTDIR to confirm session key names, Authorization, and nested API URLs:

| Configuration | Output |
|---|---|
| `recordDetail: true` | `__API_RECON_DETAIL__` |
| `observe.xhrHeaders: true` | Header observations |
| `extractUrlsFromResponse: true` | Nested APIs found in responses |
| `observe.storageReads/cookieReads: true` | Values to feed back into config |
| `neutralizeVueRouter: true` | `__API_RECON_ROUTES__` |

Export the following after each coverage run: `__API_RECON_LOG__`, `__API_RECON_DETAIL__`, `__API_RECON_ROUTES__`, `__API_RECON_OBSERVE__`.

---

## Phase 3 — Runtime

Gate B must be complete; follow [Scope and prohibitions](#scope-and-prohibitions-agents-must-read-violations-are-out-of-scope) and the mock strategy for analysis without credentials.

Set `"runtimeMode": "depth" | "coverage" | "both"` in `config.json` (template in reference).

### Hooks and stubs (shared by depth + coverage)

| Layer | Scope | Purpose |
|---|---|---|
| L1 exact | Auth/permission/bootstrap stubs | Pass initial authentication |
| L2 negative correction | All JSON responses | Convert unauthenticated status codes to success |
| L3 fallback | Unmatched `/api` etc. | Empty successful body to expose UI |

- **depth**: fake auth + `forward` business-code rewriting + `stubs`; traverse `routes` (hash/history); output `runtime_api.json`.
- **coverage**: inject `preload.js` at **document-start** (CDP `addScriptToEvaluateOnNewDocument` or Userscript).

Verify that `window.__API_RECON_PRELOAD__` exists and business paths do not return to `/login`.

```bash
cd recon && npm install
node runtime_harvest.js config.json
```

### 3b — Dynamic coverage enumeration (required)

1. Main navigation/sidebar — click each item and wait 1–3 seconds for network activity.
2. Tabs — `role=tab`, `.ant-tabs-tab`.
3. Tables — inspect/view/edit the first row.
4. Toolbars — export, filter, create (**avoid irreversible deletion**).
5. On entering each module — merge API/route findings.
6. SPA — use controlled `pushState` for paths in `routes.txt` not yet covered (prohibited for MPA).

**Parameter-trigger matrix** (required): record each operation type once per module and **diff multiple samples**:

| Operation | Parameters commonly added |
|---|---|
| Initial list view | Pagination + default filters |
| Search click | keyword, filter |
| Advanced filters | More optional fields |
| Create/edit | Complete entity |
| Bulk/export/sort | `ids[]`, `exportType`, `sortField` |

**Outbound request bodies/headers remain real under stubs**—use the request as evidence. Record to `scan_raw.json`, `param_samples.json`, and `api_detail.json`.

- **Vue**: `neutralizeVueRouter: true` + document-start preload.
- **React**: `routes.txt` + sidebar clicks + `pushState`.
- **both**: run 3a depth first, then 3b coverage.

---

## Phase 4 — Permission tree reconstruction

**Trigger**: module pages are blank, or each route produces only bootstrap calls (such as locale) → the content gate has not passed.

| Symptom | Meaning |
|---|---|
| Shell loads successfully | Render and interceptor gates passed |
| Sidebar items missing/clicks show blank pages | Stub shape or permission codes are incomplete |
| Every route has the same few APIs | `v-if permission` check did not pass |
| `routes.txt` has far fewer routes than the bundle | Complete it from the auth module |

```bash
grep -rhoaE '\"/api[^\"]*(permission|perm|role|menu|acl)[^\"]*\"' OUTDIR/js/*.js | sort -u | head -30
grep -rhoaE 'userRouteAuth|getResultTree|routeMap|routeLink|menuList|authList' OUTDIR/js/*.js | head -20
```

Typical chain: `role_permissions` (flat codes) + `permissions/all` (tree) → `getResultTree` → `userRouteAuth[CODE].url`.

```bash
python3 recon/extract_route_map.py recon/js recon/
python3 recon/build_perm_tree.py recon/js recon/ --config recon/config.json
```

Intermediate outputs: `route_map.json`, `userRouteAuth.json`, `permissions_tree.json`, `*_stub.json`, `perm_codes_all.txt`.

Check stubs: outer `response_code` agrees with the interceptor gate; flat codes align with the tree; `routes` covers every link in `route_map`.

After updating `config.json`, **rerun Phase 3**. For large SPAs, tune `waitUntil`, `routeTimeout`, and `perRouteMs` (reference sections A3/I).

---

## Phase 5 — Merge and report

### Output table

| File | Phase | Contents |
|---|---|---|
| `js/`, `api_static.txt`, `routes.txt`, `chunkmap.txt` | 1 | Static bundles and paths |
| `param_candidates.json` | 1b | Static parameter-field candidates |
| `config.json` | 2 | Three gates + runtime configuration |
| `runtime_api.json` | 3a | Detailed depth recording (including WS/SSE) |
| `param_samples.json`, `scan_raw.json`, `api_detail.json` | 3b | Multiple samples, click logs, details |
| `route_map.json`, etc. | 4 | Permission-tree intermediate files (if performed) |
| `params_merged.json` | 5 | Merged parameter fields + confidence |
| `api_merged.txt` | 5 | `METHOD /path [params] [static\|runtime\|both]` |
| `site_map.json` | 5 | Routes, APIs, params, features, limitations |
| **insert_assets** | 5 | Write all service and endpoint assets to the asset library |

### 5b — Merge parameters

Diff `param_samples.json`; **there is no universal merge script**. See reference J7 for confidence rules (high/medium/low/not yet triggered).

### 5c — Infer from errors

Within the authorized scope, incomplete requests may be sent to inspect 400 responses (**this is parameter reconnaissance, not vulnerability testing**), such as `field 'x' is required` or enum errors. Watch for `data` wrappers, `variables`, and pre-encryption `bizData`.

Reports must state: runtimeMode, static/runtime API counts, parameter confidence, uncovered modules, and a summary of `CHANGES.md` relative to the reference scripts.

Suggested `site_map.json` structure:

```json
{
  "site": "https://example.com",
  "runtimeMode": "both",
  "appType": "vue-spa",
  "routeGuardStrategy": ["nav-neutralize", "L1-auth", "L2-patch", "forward"],
  "apisFromStatic": [],
  "apisFromRuntime": [],
  "apis": [],
  "params": [{ "method": "POST", "path": "/api/user/list", "transport": "json", "fields": [] }],
  "frontendRoutes": [],
  "routesVerifiedByClick": [],
  "featuresTriggered": [],
  "limitations": ""
}
```

See [reference.md](reference.md) for more fields and grep recipes.

---

## General notes

- **Framework-agnostic**: webpack/Vite/Angular lazy-loading methods are similar.
- **Transport**: REST/JSON, GraphQL, WebSocket, SSE; gRPC-web is out of scope.
- **SSR**: Client-side fetches can be recorded; RSC/Server Actions cannot be fully enumerated.
- **Blind spots**: JSVMP, WASM, strong HMAC/mTLS checks → use static analysis and document limitations.
- **Parameter blind spots**: conditional dependencies, hidden params, WASM request building → mark “not yet triggered” / “unreachable”.
- **Static analysis is the safety net**: when runtime is blocked, static analysis can still enumerate endpoint paths.

---

## Additional resources

- Grep recipes, `config.json` template, troubleshooting, hooks, parameter reverse engineering (section J), and site_map template: **[reference.md](reference.md)**
- Reference script paths are listed in the [Scripts and gates](#scripts-and-gates) table.
