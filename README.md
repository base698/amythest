# Amythest 🔮

Amythest brings notes, tasks, drawings and agent work together in an
Obsidian-style vault. Open **Now** to see decisions, pinned projects and
follow-ups. Use **Browse** to organize work by area or **Focus** for a
daily review of your overall priority, daily notes, Open Loops and vault tasks.

![Amythest Now with a field recording project, linked notes and live card statuses](docs/images/amythest-now.png)

**Notes** opens the vault with its existing Tasks, Bases and Share tools.
**Canvas** opens the drawing library. Use **Settings → Access** on a private
server to manage sessions and agent access.

A **Strand** is a project graph. Its beads represent work and can contain
other Strands. In **Browse**, use **+ Add** beside an area to link an
existing note or a web page, then **Pin in Now** to keep it on the home
page. Areas stay available when you close a workspace.

On a project or campaign with a board, choose **+ Add task** to create a
Ready card or link an existing task. Open a board card in Strand and choose
**Comment** to reply. Commenting on a completed card keeps it in the archive.

On a live bead, open **Canvas → New canvas** or **Link existing**. From the
library or editor, choose **Attach to bead** and search by project, title or
ID. Active work appears first, followed by recent changes. Linking a drawing
leaves its workspace intact. Sharing a saved revision as evidence is a
separate action. **More → Notify waiting agent** still reaches `amy canvas wait`.

For a [next-turn drawing notice in Herdr](docs/strand.md#canvas-notices-in-herdr),
use the optional local prompt hook.

In the [Herdr App panel](docs/strand.md#boards-and-their-strands), press
**⌘⇧G** to browse by area. Select a project's status chip to see its
matching beads or a workspace button to switch to its open tabs.

The Go server ships as one binary. Its reading experience draws on
[Quartz](https://github.com/jackyzha0/quartz). The terminal and Strand
clients ship separately.

## What's inside

- **Live server, not a build step.** Pages render from an mmap'd SQLite
  index (FTS5) that reconciles with the vault on a fixed interval — the
  rescan *is* the freshness guarantee, so there is no file watcher to die.
  Unchanged notes do not need to be rendered again.
- **Obsidian-flavored markdown**, AST-based (goldmark): `[[wikilinks]]` with
  `#heading` and `|alias`, transclusions with cycle guards, callouts
  (including unknown types), `==highlights==`, `#tags`, `[Key:: value]`
  inline fields, checkboxes, chroma-highlighted code, lazy-loaded mermaid.
  Frontmatter parsing **never fails the page** — malformed legacy YAML is
  preserved raw instead of crashing the renderer.
- **Shared canvases** ([docs/canvas.md](docs/canvas.md)): draw with an agent
  in Excalidraw or a native Herdr pane; agents read what changed and push
  Mermaid back, and canvas links render as live drawings in notes and cards.
- **Graph view**: d3-force on canvas. Local BFS neighbourhood on every page,
  global graph in a modal, drag/zoom/pan, visited-node tinting.
- **Search**: server-side SQLite FTS5 with snippet highlighting behind a
  ⌘K modal — the full corpus never ships to the browser. Archived notes
  (frontmatter `archived: true`/`status: archived`, or an `archive`/`archived`
  tag — which covers kanban `done.md` boards) are excluded by default; the
  modal's "Include archived" checkbox or `GET /api/search?include_archived=1`
  brings them back, each result flagged with its archived provenance.
- **Amythest home.** With boards enabled, `/` opens Now, `/?tab=browse`
  opens Browse, `/strand/focus` opens Focus and `/notes` opens the vault.
  With Work enabled, [Agents](docs/work.md#agents) at `/?tab=agents`
  shows collector status, live slots and session history.
  Focus shows collected work beside each daily note. Today and Yesterday
  also work without a note. Each vault task has a shortcut to its source
  line. [Map local checkouts](docs/collector.md#routing-herdr-work-and-indexing-commits)
  to include Herdr tabs, bead links and commit history in Focus and search.
  A server mounted at `/amythest` serves the same pages below that prefix.
  A vault without boards keeps its homepage at `/`.
  Existing `/kanban/` links and API clients still work. By default, boards are
  human-readable Markdown files inside the vault, managed by a locked,
  journaled store. An **opt-in**, separately migrated
  [managed Beads backend](docs/strand-boardstore.md) can serve existing board
  clients from one store; it does not switch on merely by building Amythest.
- **Strand** ([overview](docs/strand.md), [Board and Graph](docs/strand-views.md)):
  explore nested Beads, dependencies, handoffs, controllers, published outputs
  and session history alongside boards and Focus. Published task status is
  distinct from live Herdr agent activity. Use `amy strand` for the configured
  viewer, `strand`/`st` for a local Beads project or export, and the optional
  Herdr panel for connected work. Views, editing, reviews and remote sync have
  separate private configuration and permissions; a snapshot is not a live
  writer or an approval. See the [command guide](docs/strand-commands.md).
- **Tasks**: Obsidian Tasks emoji syntax (📅 ⏳ 🔁 ⏫ ✅) indexed vault-wide;
  ```` ```tasks ```` blocks in notes render live results (filters, relative
  dates, sort/group/limit); `/tasks` dashboard; file-first `/tasks/triage`
  workflow for undated work (intentional `#backlog`, real due date, reference
  bullet, or cancellation); `/api/tasks`.
- **Bases**: `.base` YAML views over your frontmatter with the Obsidian
  Bases expression language (`note.*`, `file.*`, `formula.*`, `if()`,
  string/number/date/list methods, `file.hasTag()` …) rendered as
  table / list / cards / board views at `/bases/{name}` and inline via
  ```` ```base ```` blocks. Unsupported expressions degrade to per-cell
  errors, never broken pages.
- **Share to notes** (`/share`): record a voice memo in the browser or drop
  any file; it lands in `Assets/Share/` with a wrapping note in `_Inbox/`.
  Processor **plugins** (any executable, declared in `share_plugins:`)
  enrich the note asynchronously — each is probed at startup and activates
  only when its own configuration is present. `examples/plugins/`
  `openai-transcribe` appends a transcript when `OPENAI_API_KEY` is set.
  The full upload lifecycle and plugin contract are documented in
  `internal/share/share.go`.
- **MCP endpoint** (`/mcp`, streamable HTTP, bearer token): agents get
  `search_notes` (with an `include_archived` flag), `get_note`, `list_notes`,
  `get_graph`, `query_tasks`, `query_base`, and full `kanban_*`
  actions — in-process, same locks as the UI.

For one application login, persistent 90-day browser sessions, and individually
revocable agent/collector credentials, see [Authentication](docs/authentication.md).

For Herdr, Hermes and opt-in Codex lifecycle reporting, see [Amythest Collector](docs/collector.md).
For the board, graph, session and migration commands, see the
[Strand command guide](docs/strand-commands.md).

## Quick start

Requires Go ≥ 1.25.5 (per `go.mod`) and Node (dev-time only, for esbuild).

```sh
make build
./bin/amythest -vault ~/notes
# open http://127.0.0.1:8639
```

Configuration: `amythest.example.yaml` (vault, listen address, data dir,
rescan interval). Keep secrets in the environment, not the repository:

| Variable | Purpose |
|---|---|
| `AMYTHEST_USERNAME` / `AMYTHEST_PASSWORD` / `AMYTHEST_SESSION_SECRET` | private application login; legacy `KANBAN_*` names are also accepted |
| `AMYTHEST_MCP_TOKEN` | legacy MCP bearer access when configured; private-mode readers use revocable credentials |

Set `auth_mode: private` and the canonical HTTPS `auth_public_url` to
protect the whole application; see [Authentication](docs/authentication.md)
for sessions, token scopes and migration from older Kanban login. Strand
views and the managed board backend are **off by default**; follow their
separate [view](docs/strand-views.md) and [board-store](docs/strand-boardstore.md)
guides before enabling either.

Amythest binds loopback by default; put Tailscale Serve or any
TLS-terminating proxy in front.

### One-step Mac setup

```sh
scripts/setup-mac.sh                        # local server + amy + Herdr shortcuts + collector
scripts/setup-mac.sh --remote https://host/amythest   # use an existing server instead
scripts/setup-mac.sh --dry-run              # see what it would do
```

The default build installs `~/bin/amythest`, `~/bin/amy` and `~/bin/strand`.
Remote mode skips the local server. If Herdr App is installed, setup links
the Strand mod and adds `~/bin/st` if that name is free. The optional
**Agents hierarchy and Finished tabs** use a separate `strand-active` Herdr
layout: run the compatibility check and explicit installer in
[Strand's layout guide](docs/strand.md#optional-agents-hierarchy-and-finished-tabs).
Setup does not enable that layout or replace custom Herdr bindings. The
mod's source lives in this repository, not in dotfiles; an install symlink
may point here.

The script creates missing files in `~/.config/amythest/{amythest.yaml,env,cli.yaml}`.
The default local server uses a private login on loopback with a generated
password and Work enabled. The `dev.amythest.server` launchd agent writes
logs to `~/Library/Logs/amythest.log`. Setup installs Herdr App shortcuts
and the Claude lifecycle integration, then registers the Work collector
with browser approval and installs its service. Re-running refreshes
binaries and services and keeps config and secrets.

### Running as a managed service

Three opt-in capabilities support container/orchestrator deployments; all
defaults preserve plain local behavior. Every setting is available as a flag
(`-log-format`) and an env var (`AMYTHEST_LOG_FORMAT`); flags > env > defaults.

**Health probes** — `/probes/liveness` (process up; never touches
dependencies) and `/probes/readiness` (200 only when the vault + index are
ready, else 503 naming the failing checks). Paths configurable via
`AMYTHEST_LIVENESS_PATH` / `AMYTHEST_READINESS_PATH`; the legacy `/health`
stays as a readiness alias. Probes are always unauthenticated.

**Structured logging** — `AMYTHEST_LOG_FORMAT` (`text`|`json`),
`AMYTHEST_LOG_LEVEL` (`debug|info|warn|error`), `AMYTHEST_LOG_OUTPUT`
(`stdout`|`stderr`), `AMYTHEST_LOG_SOURCE`. One access-log line per request
(method, path, status, duration, bytes, correlation id) with probe requests
demoted to debug; tokens/cookies are never logged. Each request carries a
correlation id (`AMYTHEST_REQUEST_ID_HEADER`, default `X-Request-Id` —
honored inbound, generated otherwise, always echoed). Downstream builds can
wrap the handler via `logging.Wrap`.

**Auth** — `AMYTHEST_AUTH_MODE`: `off` (default), `static` (the existing
`AMYTHEST_MCP_TOKEN` bearer check), or `jwt` (JWKS-validated bearer tokens:
`AMYTHEST_AUTH_JWKS_URI`, optional `_ISSUER`/`_AUDIENCE` enforced when set,
`_ALGS` allowlist defaulting to `RS256,ES256`, `_LEEWAY`, `_JWKS_REFRESH`
with unknown-`kid` refresh for key rotation, optional `_REQUIRED_SCOPE` →
403). `AMYTHEST_AUTH_PROTECT` selects the surface: `mcp` (default), `ui`, or
`all`. jwt mode fails startup fast on missing/unreachable JWKS.

Example — JSON logs, JWT protecting only the API/MCP surface:

```sh
AMYTHEST_LOG_FORMAT=json \
AMYTHEST_AUTH_MODE=jwt \
AMYTHEST_AUTH_JWKS_URI=https://issuer.example/.well-known/jwks.json \
AMYTHEST_AUTH_ISSUER=https://issuer.example \
AMYTHEST_AUTH_AUDIENCE=amythest \
./amythest -vault ~/notes
```

Prometheus metrics are exposed at `/metrics`, including HTTP request counts
and duration histograms, vault note/asset gauges, rescan health, heap usage,
and goroutine count. The HTTP series use only method and status-code labels
to avoid unbounded path cardinality.

### Optional messaging POC

`amy messages demo` opens a terminal attention queue with sample conversations,
direct replies, attachment selection, and an IRC interface for Irssi. In `amy wall`,
**Shift+S** opens the reply picker with the selected artifact attached. Demo
delivery is simulated; optional [Telegram](docs/telegram.md), [Signal](docs/signal.md), and
[iMessage](docs/imessage.md) connectors add live messages, replies, and attachments after account login. See [Messaging POC](docs/messages-poc.md)
for the persistent gateway, herdr action, agent grants, and private configuration.

### amy — terminal client

On a [Strand 2.1 workspace](docs/strand-areas.md), `amy` opens Focus.
Questions awaiting your decision come first. Tab filters the list.
Browse and Find open the same inspector, with comments, dependencies,
linked notes and the next actions. The [interactive guide](examples/amy-field-guide.html)
includes a practice decision. See the [2.1 release notes](docs/releases/v2.1.0.md)
for installation, upgrade and migration instructions.

```sh
make install-amy          # builds and installs to ~/bin/amy
amy                       # 1 Focus, 2 Tasks, 3 Browse, 4 Notes, / Find, ? help
amy areas                 # same Browse view as amy boards and the Herdr pane
amy legacy                # original Today and Boards client for earlier servers
amy report -open lab.html # publish to the private server and open in a browser
amy tasks                 # open the general vault task list directly
amy add "Water seedlings" # append a task to today's daily note
amy workspace -workspace Garden # workspace dashboard with the wall beside it
amy -check                # non-interactive login + connectivity smoke
```

The endpoint comes from `-endpoint`, `AMYTHEST_ENDPOINT`, or
`~/.config/amythest/cli.yaml` (`endpoint: https://host/amythest`); credentials
come from `KANBAN_USERNAME`/`KANBAN_PASSWORD` or `~/.config/amythest/env`.
Sessions are cached in `~/.cache/amythest-kanban/session.json`, shared with
the kanban.py skill client.

For **Cmd+Shift+A** (workspace dashboard) and **Ctrl+B, a** (quick add) in
Herdr App, see [Workspace dashboard](docs/workspace-dashboard.md). The dashboard
keeps Focus, Tasks, Boards, Notes and Search beside the workspace's wall, with
an explicit workspace/All toggle. Workspace mappings live in private `cli.yaml`.

amy can also aggregate external ticketing sources (Jira today, Azure DevOps
planned) behind `internal/source`: issues merge into the Today view tagged
`[jira]` and get their own view on `5` (open in browser, comment, pull onto
a board as a card, send to an agent — never writing state back). Run
`amy source init jira` to scaffold the `sources:` config (starts in stub
mode with demo data; real credentials are env-only: `JIRA_EMAIL`,
`JIRA_API_TOKEN`). `0` shows each source's health.

`amy wall` is a feed of what agents produced for one Work project, newest
first: commits (Enter shows the captured diff) and images drawn inline
(Enter enlarges). It is meant for a pane beside the work and needs the Work
module enabled on the server.

```sh
amy wall                  # the current herdr workspace's project
amy wall -project robot   # a named project; p switches inside the wall
amy wall -list            # print the feed as text and exit
```

`amy find` shows the server's global search, the same results and order as
the web Command-K and Strand: notes, tasks, cards, vault files, Strand beads
and what agents made (see [Search](docs/search.md)). Alongside it, it lists
what only a terminal can see: tickets from the configured trackers (Jira,
Azure Boards) and, in the Herdr App, the text on screen in open terminals.

```sh
amy find                  # open the search
amy find gait timing      # open it with a query
amy search gait timing    # the same global search, printed (-json for programs)
```

- **Enter** opens the result: a commit's diff or an image right there in the
  wall, the pane for text on screen, the browser for notes, cards, tasks and
  tickets.
- **Tab** goes to the pane a result came from, when that pane is still open
  on this machine. **Ctrl+O** opens the browser for anything with a page.

Going to a pane needs the collector registered on this machine, which is how
`amy find` tells this machine's panes from another's. Tickets come from the
same `sources:` config as the main screen; any source that can list its items
is searched. In terminal herdr the plugin's `find` action opens the search as
a popup; in the Herdr App bind a key to `terminal.open` with `argv`
`["/path/to/amy", "find", "-pane"]`. Pressing that key again closes Find
in the current tab; quitting the search also closes its pane.

- **Terminal herdr:** the plugin in `herdr/` has a `toggle-wall` action that
  opens the wall in a split on the right and closes it again. Bind it with
  `type = "plugin_action"`, `command = "amythest.toggle-wall"`.
- **Herdr App:** bind a key in `keys.json` to
  `{"command": "terminal.open", "args": {"place": "right", "argv": ["/path/to/amy", "wall", "-pane"]}}`.
  With `-pane` the same key closes an open wall and quitting closes the pane.
  The App does not search your shell's PATH, so give the full path.
- **Images:** real pixels through Kitty graphics where the terminal draws
  Unicode image placeholders: the Herdr App, kitty, Ghostty, and terminal
  herdr when the terminal it runs in answers a graphics query. Coloured half
  blocks elsewhere. `-images kitty|blocks|off` overrides the choice.

## Layout

```
internal/vault      walker (symlink-safe), slugs, never-fail frontmatter
internal/markdown   goldmark pipeline + obsidian extensions
internal/index      SQLite: notes, links, tags, tasks, FTS5, render cache
internal/tasks      emoji parser + tasks query language
internal/bases      expression engine, .base views
internal/kanban     default Markdown board store, HTTP API, auth
internal/strand     Beads reader, store, views, migration and optional managed boards
cmd/strand          local Beads CLI (installed as strand, optionally st)
herdr/mods/strand   optional Herdr App panel; strand-layout is separate
internal/mcp        MCP tools over the same stores
web/                templates, TS islands (graph/search/popover/spa), SCSS
deploy/             systemd unit, staging script, cutover guide
```

The notes index and render cache can be rebuilt, but **the entire `-data`
directory is not disposable**. In private mode it also holds authoritative
`auth.db`; other enabled services can hold persistent state there. Back up
those databases (including live SQLite WAL state) before any cleanup. See
[Authentication](docs/authentication.md#deployment-and-recovery).

## Testing

```sh
make test-short # quick feedback without the long external integration tests
make test       # full Go suite, including real Beads workflows when bd 1.4 is installed
make compat    # boots the server and drives the bundled kanban.py client
               # (.claude/skills/kanban) through the full card lifecycle
               # (wire compatibility gate)
make compat-beads # same client contract on a disposable managed Beads store
make build-strand # build strand, strand-boards and the st alias
AMYTHEST_SMOKE_VAULT=~/notes go test ./internal/markdown -run Smoke  # full-vault render
```

Go applies its timeout to a whole package. The Strand CLI and server suites
create temporary repositories and run many real `bd` commands. `make test`
allows 30 minutes per package. Override it with `GO_TEST_TIMEOUT=45m make test`
on slower machines.

## Security model

Amythest is designed for a **single user or small trusted group behind a
private network** (a tailnet, VPN, or reverse proxy with its own auth):

- The server binds loopback by default and refuses nothing at the network
  layer beyond that — put TLS and network access control in front.
- In `auth_mode: private`, notes and application APIs require login;
  authenticated browser mutations also require CSRF. The older modes have
  different read boundaries: do not expose an unprotected server to an
  untrusted network. Private browser sessions use Secure, HttpOnly,
  SameSite=Lax cookies; revocable reader, collector and Strand sync
  credentials have separate scopes. See [Authentication](docs/authentication.md).
- The legacy MCP bearer can be enabled for compatibility. In private mode
  it is read-only; obtain scoped credentials for new clients instead.
- Strand browser views require explicit project allowlists and private
  authentication. Editable projects and human review need further grants
  and verification; a published snapshot alone grants neither writes nor
  approvals.
- Vault writes are confined: path-traversal guarded, kanban board files
  excluded from the generic write paths, atomic temp+rename writes.
- Share plugins are arbitrary executables **you** configure; they run with
  the server's privileges. Only list plugins you trust.

## License

MIT — see LICENSE. Visual design derived from Quartz v4 (MIT); see NOTICE.
