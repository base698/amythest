# Strand artifact Raw and Preview

Amythest serves selected files from a private [object store](strand-storage.md).
Web and Herdr open the same authenticated URLs. Only the server needs storage
access. Neither the project snapshot nor the link grants permission.

## Group goals

An administrator can designate one reviewed, self-contained HTML report
as a group's goal. Set the optional `goal` field on that group's grant to
the exact selected path, such as `results/summary.html`. The file must be
a selected `.html` input of the pinned manifest and at most 12 MiB. A bad
path invalidates the registry. Only the matching authenticated reader sees
the goal link in the group header. No URL in the report or snapshot can
choose the goal.

The separate `view=goal` link opens a sandboxed document with an opaque
origin. It allows inline scripts and styles and embedded data images.
It blocks access to the parent site, network fetches, downloads, popups
and persistent browser storage. Review any navigation links before pinning
and serve supporting files through their own authorized artifact links.
Raw and Preview keep their usual restrictions even for this path.

## Server opt-in

The two routes require private authentication, Kanban credentials and an
explicit `AMYTHEST_STRAND_ARTIFACTS` setting. Leave it unset to disable them.
The value is a JSON array of server-owned grants. This example shows the
shape with a placeholder manifest pin.

```json
[
  {
    "project": "lab",
    "bead": "wg-test",
    "reader": "owner",
    "oid": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "size": 1024
  }
]
```

1. Provision `<data_dir>/strand-objects` as a private `storage.Local` store
   outside the served vault. A publisher can use `gcs.Publish` with that
   local destination to write the files and their [manifest](strand-artifacts.md).
   For shared storage, [copy the payloads](strand-storage.md#server-storage) before enabling a grant. Keep the directory and its ancestors stable. The server never publishes
   files through these routes.
2. Supply the manifest pointer's exact OID and byte size from a trusted
   publication record. Set `project` to the inspector's verified project ID
   when available, otherwise to the operator-approved view key. Set `bead`
   to the full ID and `reader` to the exact private username.
   Verify the project binding independently. A snapshot alias or
   the manifest's optional graph metadata cannot establish identity.
3. On startup the server checks every manifest pin against local bytes,
   requires the matching `bead` field and a nonempty `inputs` selection, and
   validates the complete manifest. The maximum manifest size is 4 MiB.
   Each project and bead pair may appear once. A missing or invalid manifest,
   invalid grant or duplicate binding disables the whole registry.
4. Only the selected inputs and their transitive declared assets enter the
   read policy. The catalog lists just the inputs, in order. Another bead
   in the same project gets its own [access policy](strand-access.md).
   Changing the setting or replacing a publication requires a server restart.

`AMYTHEST_STRAND_SNAPSHOT` and `AMYTHEST_STRAND_VIEWS` do not opt into this
feature. The server reads no artifact paths, grants or endpoints from issue
data. Manifest `stores` metadata is ignored. A missing media object affects
its own request and leaves the document available.

## Web entry

Select a bead in Board or Graph and open its details. **Artifacts** lists
the published inputs. Choose **Raw** to inspect the source or **Preview**
to read the rendered document. The inspector refreshes the catalog when
the snapshot changes and removes it on a conflict or loss of access.

The named export in `web/kanban-ui/StrandArtifacts.tsx` takes two strings.

```tsx
import { StrandArtifacts } from './StrandArtifacts'

<StrandArtifacts project={project} bead={node.id} />
```

It fetches the private catalog, cancels stale reads, hides a missing or empty
catalog, and offers retry after an error. To render a single already-listed
file, use the same module's `StrandArtifact` with `project`, `bead`, `path`
and numeric byte `size`. Both use the existing Kanban mount prefix. Raw and
Preview open as ordinary top-level browser tabs without an opener or referrer.
The private guard retains its frame denial.

## HTTP and Herdr

Prefix these paths with the configured Amythest base path, such as `/notes`.
Use `GET` or `HEAD` and encode query fields once with `URLSearchParams`.
The plural route returns an array of `{path, size}` objects. The singular
route serves a file. A file request can also include `asset` for a declared
asset or `publication` to pin the version used in a review.

```http
GET /kanban/api/strand/artifacts?project=lab&bead=wg-test
GET /kanban/api/strand/artifact?project=lab&bead=wg-test&path=guide%2Fresults.md&view=raw
GET /kanban/api/strand/artifact?project=lab&bead=wg-test&path=guide%2Fresults.md&view=preview
GET /kanban/api/strand/artifact?project=lab&bead=wg-test&path=guide%2Fresults.md&asset=fig%2Fone+chart.png&view=preview
```

In **Herdr**, select a session in the Strand. Copy the direct HTTPS link from
**Raw**, **Preview** or a group goal in Amythest and click **Paste link** in
the session sidebar. The attachment shows its host, project and bead.
Select the row to open the file in your signed-in browser. A group goal
opens the interactive report. An ordinary HTML preview shows the static
version. **Raw** opens the source. **Copy link** on an HTML output lets
you paste the web address into a browser if another app intercepts clicks.
Links from a review keep the publication identifier, so a changed report
cannot silently replace the one you were asked to review.
The attachment stores a link. Herdr never receives the browser session.
If no session exists, sign in at Amythest in that browser and reopen the
link. The API returns 401 on expiry. Keep cookies, tokens, NAS addresses,
object hashes and local paths out of links. Do not inject the document into
a native view with a privileged bridge.

The mounted routes use the existing private session cookie. The private
guard denies reader and collector bearer access here, including requests
with a valid cookie alongside the bearer. The reusable preview package
also supports bearer proofs for other integrations. This mount grants
none. No request falls back from a rejected bearer to a session.

## Shared resolution and integrity

For `![Chart](./fig/one%20chart.png)` in `guide/results.md`, the source
pointer must list `fig/one chart.png` in `Assets`. The target must have its
own pointer at `guide/fig/one chart.png`.

- The renderer accepts a single leading `./` and decodes each destination
  component once. It rejects encoded separators, absolute paths, empty or
  dot components, parent traversal, schemes, backslashes, controls, query
  strings, fragments and residual escapes. Literal `%`, `?` and `#` in names
  are outside this viewer's subset. Matching is case-sensitive.
- Only declared references produce query-only URLs. Rejected Markdown
  references show “Unavailable asset”. Rendering never prefetches media.
- Each asset request calls `Policy.Artifact` for the parent, checks current
  membership in `Assets` and calls it again for the resolved target in the
  same project and bead. Nested documents use their own directories.
- Only the authorized pointer goes to `Store.Get`. The built-in stores check
  size and SHA-256 before returning a descriptor. Raw and media stream from
  it and support byte ranges. Even HEAD or a range may require verifying
  the entire file. Other injected adapters are verified in a private
  temporary file. Revocation takes effect on the next request and does
  not stop a stream already in progress.

## Rendering and errors

| Content | Raw | Preview |
| --- | --- | --- |
| Markdown | Exact bytes as plain text | Static HTML with headings, simple lists, quotes, emphasis, inline and fenced code, links, images and `![[path\|label]]` embeds |
| HTML reports | Plain text | Rebuilt structural elements, escaped text and checked references. No supplied scripts, styles, event handlers, forms or frames |
| PNG, JPEG, GIF, WebP, MP3, WAV, MP4, WebM | Media when extension and signature agree | Same verified media, with controls for audio and video embeds |
| SVG, XML, JS, CSS, JSON, CSV, logs and text | Plain text | Plain text |
| Other formats or mismatched media signatures | Binary attachment | 415 |

The Markdown dialect is deliberately small and escapes inline HTML.
Report rendering uses a tolerant XML tokenizer with a fixed output vocabulary.
Some malformed reports have only a Raw view. Rendering requires UTF-8
without NUL, up to 1 MiB of source and 8 MiB of generated HTML. Media
signature checks do not guarantee codec support or playback.

**Only successfully regenerated documents** get CSP `sandbox allow-same-origin`
and same-origin image and media sources. This preserves the SameSite=Lax
session on relative requests. Scripts, forms and base URLs remain disabled.
Raw bytes, media and preview errors keep the strict sandbox. File responses
are private, non-cacheable and marked `nosniff`. There are no redirects to
storage or downstream store diagnostics.

| Status | Meaning |
| --- | --- |
| 400 / 405 | Invalid query or unsupported method |
| 401 / 403 | Missing or invalid session, denied identity, origin or credential type |
| 404 | No configured publication, unknown file, undeclared asset or confirmed missing object |
| 413 / 415 / 416 | Rendering limit, unsupported preview or invalid byte range |
| 502 / 503 | Integrity failure or unavailable store |

## Isolated checks

```sh
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
go test -mod=readonly -race ./internal/strand/preview
go test -mod=readonly -race -run '^TestStrandArtifact' ./internal/server
STRAND_ARTIFACT_REPLAY=1 node --experimental-strip-types --test web/kanban-ui/StrandArtifacts.test.ts
```

The web replay runs the Go route fixture and passes only synthetic responses
to the in-memory component test. To exercise actual browser navigation, set
`STRAND_ARTIFACT_BROWSER` to an existing local `playwright-core` module path.
This also enables replay. Chromium must already be available to Playwright.

```sh
STRAND_ARTIFACT_BROWSER=/path/to/playwright-core node --experimental-strip-types --test web/kanban-ui/StrandArtifacts.test.ts
```

The browser fixture intercepts requests offline and uses a temporary context
and synthetic Lax cookie. No listener or real account is needed. The package
also tests an in-memory [GCS](strand-gcs.md) transport and offline cache
reads. The private server uses local storage by default and supports an
explicit encrypted shared directory. Provisioning the share and refreshing
publication grants remain operator actions.
