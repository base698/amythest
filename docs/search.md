# Search

Amythest has one search. The web Command-K, the Strand endpoint, `amy find`,
`amy search`, MCP `search_notes` and the Herdr Strand mod all ask the same
engine (`internal/search`), so a query returns the same results, in the same
order, wherever it is typed.

## What it covers

| Kind | What | Source |
|---|---|---|
| `note`, `job` | vault notes and filed job notes, by path, file name, title, alias and body | vault snapshot (names) + FTS5 retrieval index (body) |
| `task` | task lines inside notes | FTS5 retrieval index |
| `card` | legacy Markdown board cards, by card ID, title and body | FTS5 retrieval index |
| `file` | non-Markdown vault files (images, PDFs, STL…), by path and file name; contents are not indexed | vault snapshot |
| `bead` | Strand beads: ID, legacy card aliases, title, description, acceptance, labels | the caller's verified Strand publications, and the snapshot views in `AMYTHEST_STRAND_VIEWS` (for a project the live library serves, ID and title only) |
| `work` | agent Work: chats, commits, artifacts (by path) and observations, plus Work documents published to a Strand project | `work.db` FTS5 + Strand publications |
| `message` | Messages published to a Strand project; **only when asked for** (`type:message` or `kind=message`) | the caller's Strand publications |

## Ranking

Every candidate gets one match reason, the same way for every source:

1. `id`: exact ID: bead or card ID, alias, Work key, full vault path or slug
2. `filename`: exact file name, with or without its extension
3. `title`: exact title
4. `title_words`: every query word starts a word in the title or file name
5. `content`: the source matched the body text

Within a reason, live results come before archived ones, then each source's
own relevance order, then newer dates, then title. Scores from different
sources (vault BM25, `work.db` BM25) are never compared with each other. Two
candidates for the same object (a note found by name and by body, a Work
document in both `work.db` and a publication) are merged and keep the best
reason. Comparison is case-insensitive with whitespace collapsed; punctuation
is kept, so `wg-2d55fa937b0912ea` or `Fitness/Garmin Workouts.md` match only
exactly.

Each result carries `match` so a client can say why it is there.

## Query syntax and parameters

`GET /api/search?q=…` (and the same parameters on the Strand endpoint):

| Parameter | In the query text | Meaning |
|---|---|---|
| `kind` | `type:bead` | one kind from the table above |
| `project` | `project:Lab-Rover` | Strand project (view name or ID) or Work project |
| `start_date`, `end_date` | `after:2026-12-01`, `before:2026-12-31` | inclusive absolute dates |
| `include_archived=1` | | archived notes, done cards, archived beads |
| `limit` | | page size, default 10, at most 50 |
| `offset` | | skip this many, at most 200 |
| `scope_slugs` | | JSON list restricting vault results to these notes (used by workspace-scoped clients) |

`#tag` words match tags in the vault index.

## Who sees what

A result is something the caller can open. Search never grants a download,
edit or attach permission.

- **Browser session:** the signed-in user. Vault notes, tasks, cards and
  files, and Work from `work.db`, as `/api/search` and `/api/work/search`
  always allowed; beads, published Work and messages only per that user's
  Strand grants.
- **Reader token (amy, MCP):** a reader token has no user of its own. In
  private mode there is one login user, the owner (`AMYTHEST_USERNAME`), and a
  reader token searches with the owner's read grants. Outside private mode a
  reader token sees no Strand records.
- Snapshot views (`AMYTHEST_STRAND_VIEWS`) are readable by the private-mode
  login user, as on the Strand page, so their beads are searchable by a
  session and by a reader token acting as the owner. Every client reads the
  same snapshot file, so results match; a bead newer than the snapshot
  appears once the snapshot is refreshed. Board views are not a bead source:
  their cards are already in the vault index.
- Grants are applied by each source **before** ranking, counting and limiting,
  so a forbidden result can never take a place on the page.
- Strand records are rebuilt from verified publications under the vault lock.
  Each identity's readable records are cached for 2 seconds so a search box
  does not rebuild them per keystroke; a revoked grant stops appearing within
  that window.

## Surfaces

- **Web Command-K** (`web/src/search.ts`): `/api/search`, shows kind,
  project/ID, date and match reason.
- **Strand endpoint** (`/kanban/api/strand/notes?q=`): the same engine over the
  Strand snapshot that request already loaded and checked, so `If-Match`
  snapshot checks still apply. The message picker (`for_project`) keeps its
  project-scoped message search.
- **`amy find`**: one `/api/search` call, in the server's order, alongside the
  local extras only a terminal can see (open terminal screens, tickets from
  configured trackers, and Messages when configured).
- **`amy search [-json] [-limit N] [-archived] QUERY`**: the engine from a
  shell; `-json` adds an absolute `href` per hit.
- **MCP `search_notes`**: the engine, as the owner in private mode.
- **Herdr Strand mod**: runs `amy search -json`, so it always searches the
  server `cli.yaml` names, whether that is a remote host or `127.0.0.1`. It
  keeps no search index of its own. Server Work results that name a file in
  the open graph light up that artifact. `strand-herdr search` also uses
  `amy search`.

## Not yet

- Artifact **contents** are not indexed (only names and paths, and Work
  document text). Indexing readable text/PDF of authorized artifacts is a
  later, opt-in phase.
- Strand artifact manifests (`AMYTHEST_STRAND_ARTIFACTS`) are not yet a source;
  their names reach search only as Work artifacts.
- Unicode normalization is case folding only (no NFKC).
