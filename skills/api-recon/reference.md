# api-recon — Reference Manual

Grep recipes, `config.json` template, and troubleshooting. Run all grep commands against the `js/` directory. If a bundle is on one line, you can first use `js-beautify` or `sed 's/}/}\n/g'`; raw grep with context windows is usually sufficient.

## Script notes

All files in `scripts/` are **reference templates** and must be adapted for the target site before execution. Common adjustment points:

| Script | Common items to adjust |
|---|---|
| `harvest_static.py` | Endpoint regex, webpack/Vite manifest parsing, microfrontend publicPath, retries/concurrency |
| `runtime_harvest.js` | neutralize field names and success values, stub matching rules and body shape, route sources, WS recording, `waitUntil`/`routeTimeout`/`proxy` |
| `preload.js` | `loginPathRe`, L1 stubs, `neutralize.fields`, `apiPattern`, whether to enable L3, `recordDetail`, `observe.*`, `neutralizeVueRouter` |
| `spider_mpa.py` | Destructive links in `--exclude`, cookie, depth/max, same-domain filtering |
| `extract_route_map.py` | `routeMap` / `routeLink` regex, KEY naming pattern |
| `build_perm_tree.py` | `userRouteAuth` parsing, `ROOTS`/`PREFIX_PARENT` hierarchy heuristics, outer stub field names |
| `config.json` | Central entry point for all site-specific settings above |

Put adapted files in the task working directory (for example, `recon/`) and document the specific changes from the reference scripts in the report.

---

## A. Reverse-engineer the three gates

### A1. Render gate — “How is login state determined?”

```bash
grep -rhoaE '.{0,40}(isLogin|isAuthenticated|loggedIn|hasLogin|requireAuth)\b.{0,80}' js | head
grep -rhoaE 'function (getUser|getToken|getAuth)[0-9]?\([^)]*\)\{.{0,200}' js | head
grep -rhoaE '(localStorage|sessionStorage)\.getItem\("[^"]+"\)' js | sort -u
grep -rhoaE '(Cookies?|cookie)\.(get|load)\("[^"]+"\)' js | sort -u
grep -rhoaE '\batob\(|JSON\.parse\(|jwt|decode' js | head
```

Trace the chain `isLogin = f(getUser())` → `getUser = decode(storage.read(KEY))` and determine the **storage key**, **container** (Cookie vs localStorage), and **encoding**:

| Encoding | Config forgery approach |
|---|---|
| Plain string / `"1"` / token | `"value": "anything-truthy"` |
| `JSON.parse(x)` | `"value": "json:{\"id\":1,\"username\":\"admin\"}"` |
| `JSON.parse(atob(x))` | `"value": "b64json:{\"id\":1,\"username\":\"admin\"}"` |
| JWT | Unsigned/`alg:none` JWT, or sign with a key found in the bundle |
| Encryption (SM2/AES/RSA) | Find a hard-coded key; if the render gate only requires a decodable blob, it may be forged; otherwise fall back to static analysis |

→ Write to `cookies` / `localStorage`.

### A2. Interceptor gate — “What triggers a redirect to /login?”

```bash
grep -rhoaE '.{0,60}(interceptors\.response|axios|request\.use).{0,120}' js | head
grep -rhoaE '.{0,40}(response_code|errcode|errno|\bcode\b|\bret\b|\bstatus\b)\s*[=!]==?\s*[\-0-9]{1,4}.{0,60}' js | head -20
grep -rhoaE '.{0,40}(not logged in|please log in again|login expired|unauthorized|login invalid|authorization|token.{0,10}invalid).{0,40}' js | head
grep -rhoaE '.{0,30}(location\.href|router\.(push|replace)|navigate)\([^)]*login[^)]*\)' js | head
```

Determine the **field name**, **success value** (usually `0` or `200`), and **failure values that trigger redirects**. Verify with a junk session:

```bash
curl -sk -X POST -H 'Cookie: <fakekey>=junk' https://target/api/<protected> -d '{}' -H 'Content-Type: application/json'
```

→ Write to `neutralize.fields` + `neutralize.success`.

### A3. Content gate — “Where do menus/permissions come from?”

```bash
grep -rhoaE '"/api[^"]*(permission|perm|role|menu|acl|resource|nav)[^"]*"' js | sort -u
grep -rhoaE '.{0,30}(menus|permissions|menuList|routeList|authList|role_permissions)\b.{0,120}' js | head
grep -rhoaE 'userRouteAuth|getResultTree|routeMap|routeLink|hasPermission|checkAuth' js | head
grep -rhoaE '([A-Z_][A-Z0-9_]*):\{name:"[^"]*",link:"/[^"]+"\}' js | head
```

**Two data layers** (common in enterprise admin systems):

| API | Typical payload | Consumer |
|---|---|---|
| `.../role_permissions` | `{ permissions: string[], role_type }` | Route guard, button-level ACL |
| `.../permissions/all` | `tree[{ code, position, children }]` | Sidebar menu rendering |
| `userRouteAuth` in bundle | `{ CODE: { url, name? } }` | code → frontend path |
| `routeMap` in bundle | `{ KEY: { name, link } }` | Alias resolution (webpack `o.DASHBOARD`) |

Inspect consumer code to confirm how `getResultTree(tree, permissions)` filters and which field `v-if` / `hasAuth(code)` checks.

**Manual forge** (small sites): build a permissive payload → `stubs`.

**Full permission-tree reconstruction** (large sites where the sidebar/submodules are still blank): see **section I**.

---

## B. `config.json` template

```json
{
  "baseUrl": "https://target/",
  "runtimeMode": "both",
  "chromium": "/usr/bin/chromium",

  "cookies": [
    { "name": "auth", "value": "b64json:{\"id\":1,\"username\":\"admin\",\"role\":\"admin\",\"func\":{},\"permissions\":[\"*\"]}" }
  ],
  "localStorage": { "token": "faketoken", "isLogin": "1" },

  "neutralize": {
    "fields": ["response_code", "code", "errno", "ret", "status"],
    "success": 0,
    "flags": { "success": true, "message": "ok" }
  },
  "forward": true,
  "loginUrlPattern": "/login",
  "apiPattern": "/api/|/rest/|/graphql",

  "mockTier": "L1+L2",
  "recordDetail": true,
  "observe": {
    "storageReads": false,
    "cookieReads": false,
    "xhrHeaders": true
  },
  "neutralizeVueRouter": true,
  "stubs": [
    {
      "match": "permissions/all|/menu|role_permissions",
      "body": {
        "response_code": 0, "code": 0,
        "data": {
          "permissions": ["*"],
          "menus": [
            { "name": "dashboard", "path": "/dashboard", "show": true, "children": [] },
            { "name": "alert", "path": "/alert", "show": true, "children": [] }
          ]
        }
      }
    }
  ],

  "explore": {
    "clickTabs": true,
    "clickTables": true,
    "pushStateFallback": true,
    "maxMenuItems": 50
  },

  "routes": ["/dashboard", "/alert", "/asset", "/device", "/report", "/config", "/system"],
  "waitMs": 1500, "perRouteMs": 900, "headless": true,
  "waitUntil": "domcontentloaded",
  "routeTimeout": 12000,
  "proxy": "",

  "captureResponses": true, "recordWs": true, "respMax": 600
}
```

Field descriptions:
- `runtimeMode`: `depth` (Puppeteer), `coverage` (browser MCP), or `both`.
- `cookies[].value` prefixes: `b64json:` → base64(JSON); `json:` → raw JSON; no prefix → literal value.
- `forward: true` forwards real requests and rewrites code fields; `false` uses fully offline stubs.
- `mockTier`: layers enabled by preload in coverage mode, such as `L1+L2` or `L1+L2+L3`.
- `routes` comes from `routes.txt`; after forging menus, the harness automatically appends `<a href>` entries.
- `captureResponses` / `recordWs` are effective only in depth mode.
- `waitUntil`: use `domcontentloaded` for large SPAs to avoid `networkidle2` hanging.
- `routeTimeout`: `page.goto` timeout per route (milliseconds).
- `proxy`: Puppeteer `--proxy-server`; alternatively, set `HTTP_PROXY` / `HTTPS_PROXY`.

### B1. Dual-stub template (`role_permissions` + `permissions/all`)

```json
"stubs": [
  {
    "match": "role_permissions",
    "body": {
      "response_code": 0,
      "data": {
        "permissions": ["MONITOR", "MONITOR_ALERT", "THREAT", "ASSETS_RISK"],
        "role_type": "SUPER_ADMIN"
      }
    }
  },
  {
    "match": "permissions/all",
    "body": {
      "response_code": 0,
      "data": [
        {
          "code": "MONITOR",
          "position": 1,
          "children": [
            { "code": "MONITOR_ALERT", "position": 1, "children": [] }
          ]
        }
      ]
    }
  }
]
```

The outer field names (`response_code` / `code` / `data`) must match the Phase A2 interceptor gate; `permissions` must include every leaf code in the tree.

---

## C. Coverage mode: preload configuration

Edit the `CONFIG` object at the top of `scripts/preload.js`, or replace it before injection through CDP:

```javascript
const CONFIG = {
  loginPathRe: /\/(login|signin)(\/|$|\?)/i,
  mockTier: 'L1+L2',
  forward: true,
  recordDetail: true,
  extractUrlsFromResponse: true,
  neutralizeVueRouter: true,
  observe: { storageReads: false, cookieReads: false, xhrHeaders: true },
  neutralize: { fields: ['response_code', 'code'], success: 0 },
  stubs: [ /* same stubs as in config.json */ ],
  apiPattern: /\/(api|apis|v\d+|dev|internal|graphql)\//i,
};
```

Verify that `window.__API_RECON_PRELOAD__ === true` and the pathname is stable.

Export the recorded results:

```javascript
JSON.stringify({
  apis: [...window.__API_RECON_LOG__],
  detail: window.__API_RECON_DETAIL__,
  routes: [...(window.__API_RECON_ROUTES__ || [])],
  observe: window.__API_RECON_OBSERVE__,
}, null, 2)
```

---

## D. preload / runtime hook capabilities

Browser hook capabilities built into preload (coverage) and runtime_harvest (depth), and their coverage:

| Hook capability | Value for API discovery | Coverage |
|---|---|---|
| Hook fetch / XHR.open | Record request URL/method | ✅ `recordDetail` + `__API_RECON_LOG__` |
| Hook XHR.setRequestHeader | Discover headers such as Authorization | ✅ `observe.xhrHeaders` |
| Hook localStorage/cookie reads | Confirm session key names | ⚠️ Optional `observe.storageReads/cookieReads` |
| Read Vue routes | Complete frontendRoutes | ✅ `__API_RECON_ROUTES__` (loaded routes) |
| Neutralize Vue route guards / block login redirects | Expose modules so they trigger APIs | ✅ `neutralizeVueRouter` + native navigation neutralization |
| Read React routes | Add routes | ⚠️ Static analysis + clicks; no dedicated hook |
| Block page navigation (login path) | Stay on the page for analysis | ⚠️ Blocks login paths only to avoid blocking business navigation |
| Hook encryption libraries (CryptoJS/SM, etc.) | Encrypted parameters → plaintext API body | ❌ Manually hook encryption function arguments; record findings in config |
| Anti-debugging bypass | Otherwise runtime may not record APIs | ❌ Requires manual handling; static analysis remains available |

---

## E. Endpoint extraction regex (if static results are sparse)

Broaden `extract_endpoints` in `harvest_static.py`, or run manually:

```bash
grep -rhoaE '"/[a-z][A-Za-z0-9_/\-]{3,}"' js | sort -u
grep -rhoaE '/api/[a-zA-Z0-9_./-]+' js | sort -u
```

---

## F. Troubleshooting

| Symptom | Cause → resolution |
|---|---|
| Few static APIs | Endpoint dialect mismatch → broaden regex (section D) |
| Chunk count ≪ manifest | CSS-only or undeployed chunks; 404s have been retried |
| Runtime still shows login page | Render-gate error → recheck A1: key, container, encoding, domain |
| Shell loads but module is blank | Content gate → forge menus (A3); `routes` paths may be wrong |
| Only bootstrap/locale calls on each route | Incomplete permission codes → reconstruct permission tree (section I); check both `role_permissions` and `permissions/all` stubs |
| Sidebar has entries but subpages are blank | Tree lacks intermediate nodes or codes do not match `userRouteAuth` |
| Every API redirects to login | Interceptor gate → verify `neutralize`; nested fields may require extending walk logic |
| Zero WS frames | Subscription may occur only after user interaction; increase `perRouteMs` |
| Empty response bodies | Real responses are available only when `forward: true` |
| Chromium missing | Install Chromium or set `config.chromium` / `CHROMIUM` |
| Many mocks but still redirected to login | Hook ran too late or lacks a `location.href` setter → use document-start + preload |
| Lists are all empty | Empty L3 arrays are normal; continue clicking tabs/settings/details |
| Redux action mistaken for a route | Filter internal paths containing get/set/change/clear/toggle/upload |
| Vue still redirects to login | Preload was not injected at document-start → change injection timing; or, with `neutralizeVueRouter: false`, clear the guard manually |
| URLs in responses do not appear in the log | Enable `extractUrlsFromResponse`, or extract them manually from `__API_RECON_DETAIL__` |
| Authorization header name unknown | Enable `observe.xhrHeaders` or inspect request headers in DevTools |
| Runtime is very slow / times out | Set `waitUntil: domcontentloaded`, lower `routeTimeout`, and avoid `networkidle2` |
| Proxy connection fails | Check `proxy` / environment variables; use the same proxy port for Puppeteer and curl |

---

## G. Hardened targets

When the server progressively validates sessions (for example, signed cookies that cannot be forged or server-rendered menus that cannot be stubbed), runtime analysis may stall at the shell. Expected behavior:

- **Static analysis is sufficient for endpoint enumeration**—module paths are in the code.
- If authorized, run the same harness with a **real session**: `forward: true`, no neutralization, and capture real methods/params/responses.

---

## H. Single-task checklist

1. Confirm the authorized scope.
2. **Read** `scripts/harvest_static.py` → adapt to the target → run → review `api_static.txt` and `routes.txt`.
3. **Phase 1b**: Expand path anchors + trace binding layer → `param_candidates.json` (section J).
4. Reverse-engineer A1/A2/A3 → write site-specific `config.json`.
5. **Read and adapt** `runtime_harvest.js` / `preload.js` before execution.
6. `runtimeMode=depth`: `npm install` → run the adapted harvest script.
7. `runtimeMode=coverage/both`: inject the adapted preload at document-start → use browser MCP for dynamic enumeration + **parameter-trigger matrix**.
8. If modules do not render → **reconstruct the permission tree (section I)** → patch stubs → rerun.
9. Diff multiple parameter samples + infer from errors → `params_merged.json`.
10. Merge → `site_map.json` + `api_merged.txt`; report coverage, gaps, and script changes honestly.

---

## I. Permission-tree reconstruction (deeper Phase 4)

Use this when a simple forged `menus: [{ path, show: true }]` is ineffective and submodules still do not mount.

### I1. Locate the auth module

```bash
grep -l 'userRouteAuth' js/*.js
grep -l 'routeMap\|routeLink' js/*.js
grep -rhoaE 'getResultTree|role_permissions|permissions/all' js | head
```

Record the **permission API path**, **response field names**, and **consumer chunk filename**.

### I2. Extract `routeMap`

```bash
python3 scripts/extract_route_map.py recon/js recon/
# Produces recon/route_map.json
```

If `[!] no routeMap pattern found`, broaden the regex in `extract_route_map.py` or grep manually:

```bash
grep -rhoaE '([A-Z_][A-Z0-9_]*):\{name:"[^"]*",link:"/[^"]+"\}' js | head -20
```

### I3. Build permission tree + stub

```bash
python3 scripts/build_perm_tree.py recon/js recon/ --config recon/config.json
```

Script logic:
1. Parse `userRouteAuth={MONITOR:{url:...},...}` (including webpack aliases such as `He=o.DASHBOARD`).
2. Resolve aliases to real paths using `route_map.json`.
3. Infer parents from code prefixes (`MONITOR_ALERT` → `MONITOR`).
4. Output `permissions_tree.json`, `permissions_all_stub.json`, and `role_permissions_stub.json`.
5. With `--config`, automatically write stubs into `config.json` and extend `routes`.

**Adapt to the target** (at the top of the script):
- `DEFAULT_ROOTS`: top-level module code list.
- `DEFAULT_PREFIX_PARENT`: `PREFIX_` → parent mapping.
- `DEFAULT_EXTRA_PARENT`: orphan nodes whose parent is not indicated by a prefix.

### I4. Validate stub consistency

```bash
# Permission count should be approximately equal to the number of userRouteAuth entries
wc -l recon/perm_codes_all.txt
# routes should cover every link in route_map
python3 -c "import json; m=json.load(open('recon/route_map.json')); r=set(json.load(open('recon/config.json'))['routes']); print('missing', [v['link'] for v in m.values() if v['link'] not in r])"
```

### I5. Rerun runtime and compare

```bash
node recon/runtime_harvest.js recon/config.json
# Compare runtime_api.json counts before and after forging; check whether module APIs such as /attack and /asset appear
```

| Before forging | After successful forging |
|---|---|
| Same 3–5 bootstrap calls on every route | Different routes trigger different module APIs |
| Only `/api/locale/language` | Module endpoints such as `/api/web/...` appear |
| `routes.txt` has only a few routes | `routes` contains 80–110+ routes from route_map |

### I6. If it still fails

- **Coverage mode**: click the sidebar + tabs; permission gating may request data only after interaction.
- **Stub fields**: compare real API (curl + real session) and stub nesting.
- **Additional guards**: grep for button-level checks such as `hasPermission|checkRole|func.` and extend `role_permissions.permissions`.
- **Static fallback**: module API paths remain in `api_static.txt`; runtime only supplements METHOD/body. Retain `param_candidates.json` and recorded samples for parameters.

---

## J. Parameter reverse engineering (Phases 1b / 5b / 5c)

**Methodology, not a universal script.** Find paths with regex; find parameters through anchor-window expansion + UI binding-chain tracing + multi-sample diffs + error-based inference.

### J1. Anchor-window expansion — find the request-building object from a path

```bash
# Use a path identified in Phase 1 as the anchor
grep -n '\"/api/user/list\"' js/*.js
grep -rhoaE '.{0,120}("/api[^"]+").{0,200}' js | head
grep -rhoaE '(params|data|body|payload)\s*:\s*\{' js | head
grep -rhoaE '(get|post|put|delete|patch)\([^,]+,\s*\{' js | head
```

### J2. Wrapper layers and transport shapes

```bash
# axios / shared request
grep -rhoaE '(axios|request)\.(get|post|put|delete|patch)\(' js | head
grep -rhoaE 'interceptors\.(request|response)' js | head

# GraphQL
grep -rhoaE '(query|mutation)\s+\w+|gql`|graphql\(' js | head
grep -rhoaE '\$[a-zA-Z_]+\s*:\s*(Int|String|Boolean|\[)' js | head

# FormData / multipart
grep -rhoaE 'FormData|\.append\(' js | head

# Path parameters
grep -rhoaE 'path:\s*"/[^"]*:[^"]+"' js | head
grep -rhoaE 'useParams|route\.params|\$route\.params' js | head
```

### J3. Validation gate — required fields / format / enums

```bash
grep -rhoaE '(required|message|pattern|enum|validator)\s*:' js | head
grep -rhoaE 'yup\.|zod\.|async-validator|Form\.Item|a-form-item|el-form-item' js | head
grep -rhoaE 'rules\s*:\s*\[|name:\s*["\'][a-zA-Z_]+["\']' js | head
grep -rhoaE 'label.*value|options\s*:\s*\[' js | head
```

### J4. Binding layer — form → API

```bash
grep -rhoaE 'onFinish|handleSubmit|getFieldsValue|validateFields' js | head
grep -rhoaE '(pick|omit|transform|dayjs|moment)\(' js | head
```

Runtime follow-up: DevTools → Network → request → **Initiator** (call stack); trace upward from `fetch`/`send` to the request-building function.

### J5. Encrypted parameters

```bash
grep -rhoaE 'encrypt|decrypt|sign|CryptoJS|sm2|sm3|sm4|RSA|AES' js | head
```

**Do not guess fields from ciphertext**—hook the encryption function's **arguments** and record the plaintext payload before encryption; write findings to `config.json` / `param_candidates.json`.

### J6. Parameter-trigger matrix (required in Phase 3)

Record each operation once per module and diff request body/query:

| Operation | Inspect |
|---|---|
| Initial list view | Default pagination values |
| Search | keyword, filters |
| Advanced filters | Optional fields |
| Create/edit | Complete entity |
| Bulk/export | `ids[]`, `exportType` |
| Sort/page | `sortField`, `order` |

Output `param_samples.json`: `[{ "path", "method", "action": "search", "body", "query", "headers" }]`

### J7. Confidence rules

| Confidence | Condition |
|---|---|
| **High** | Static callsite + at least 2 consistent runtime samples |
| **Medium** | Static only, or only 1 runtime sample |
| **Low** | Inferred from response/error and not independently verified |
| **Not yet triggered** | Field found statically, but the UI/permission path has not been exercised |

### J8. Quick workflows by scenario

| Scenario | Sequence |
|---|---|
| REST list page | J1 request-building object → four J6 diffs → J3 rules |
| Create/edit form | J3 Form name → J4 submit chain → runtime submit + intentionally leave blank to inspect 400 |
| GraphQL | J2 variables declaration → record variables for each runtime operation |
| Encrypted body | Hook arguments in J5 → pre-encryption fields are the actual params |

### J9. Mapping to api-recon phases

| api-recon | Parameter recon |
|---|---|
| Phase 1 static | J1 anchor-window expansion |
| Phase 2 A2 interceptor | Globally injected fields (`tenantId`, `sign`) |
| Phase 3 runtime | J6 trigger matrix + `param_samples.json` |
| Phase 4 permission tree | Forms differ by module → sufficient permissions are needed to trigger all fields |
| Phase 5 merge | `params_merged.json` + confidence; do not infer required status from a single sample |

### J10. Troubleshooting

| Symptom | Resolution |
|---|---|
| Field name appears statically but never at runtime | Mark “not yet triggered”; complete permission tree / click advanced filters / exercise each linked select option |
| Same path has different body shapes | Normal — record separate entries by `action`; do not force them into one schema |
| Stub response is fake but you need params | **Inspect outbound request** body/headers; do not infer from the stub response |
| 400 reports nested field | Check outer wrappers such as `data`/`bizData`/`variables` |
| GraphQL shows only operation name | Expand `variables` JSON; look for `$var: Type` statically |

---
