# Strand access policy

`internal/strand/access` decides what a browser or an agent may do in one Beads
project. It reuses the [private login](authentication.md) and its revocable
credentials, and applies the [review policy](strand-review.md).

The private [artifact routes](strand-preview.md) use this policy to check
read grants. The [versioned writer](strand-gates.md) enforces permissions
and reviews in enrolled Beads projects. These integrations require explicit
configuration. They do not grant agents access to the running service.

## Who is asking

| Credential | Identity | Most it can ever do |
| --- | --- | --- |
| Browser session | `user:<username>` | Read, edit, run, review |
| `agent` token (not issued yet) | `client:<ClientID>` | Read, edit, run |
| `reader` token | `client:<ClientID>` | Read |
| `collector` token, legacy MCP token, anything else | – | Nothing |

Each identity also needs a grant for the project. The owner does too. A grant
lists capabilities, and none implies another. Adding a grant never turns an
existing reader token into a writer.

- **Revocation.** Every call looks the secret up again, so a revoked or expired
  one fails on the next request. A replacement token keeps its `ClientID`, and so
  its grants.
- **Wrong project.** An unknown project gets the same error as one without a
  grant. The same bead ID can exist in two projects, so use a `strand.BeadRef`.
- **Precedence.** A bad bearer never falls back to a cookie. `/mcp` takes only a
  bearer. A cookie needs its CSRF token for everything except reading.

## What each action needs

| Action | Capability | Review checkpoint |
| --- | --- | --- |
| `View`, and `Artifact` for one published file | Read | – |
| `Change`: fields, comments, adding a review requirement | Edit | – |
| Status to `in_progress` or `hooked` | Run | Start |
| `Spawn` | Run | Spawn |
| `Handoff`, checked on the receiving bead | Edit | Handoff |
| Status to `closed` | Edit | Complete |
| `Decide`, and `Approve` for one gate | Review, with confirmation | – |

**Status writes** go through `AuthorizeStatus`, which compares the new status with
the server's recorded one. Moving an unstarted bead to `verify` or `closed` also
crosses Start, so it needs Run as well. Unknown statuses are refused. So is
`pinned`, which bd treats as a finished prerequisite.

**`Decide`** covers anything that could loosen a review: waivers, takeovers and
removed requirements, but also moving, unlinking, archiving or deleting a bead.
Moving a bead out of a reviewed subtree would drop the review it inherits.

## Why a direct request can't skip a review

- **Nothing in a body counts.** `Proof` holds only what the server read from
  headers and the route. Gates, revisions, status and manifests come from the
  server's `Project`.
- **No token can review**, whatever its grants say.
- **A session isn't enough.** `amy` signs in with the owner's password and caches
  the cookie and CSRF token, so any agent that can run it has a valid session.
  `Decide` also needs `Proof.Confirmed`: a fresh human step for that exact
  decision, which the server has just verified.
- **Reviews hold everyone**, including the owner's browser. Approve first, then
  act. A takeover stops everyone except its holder, who must confirm.
- **Approvals expire.** Each covers one gate at one bead revision. It stops
  counting when the revision changes or the approver loses Review.

## Connecting it

Mount Strand routes only when `auth_mode` is `private`, as `mountWork` does. The
other modes don't identify a client.

| Where | Change |
| --- | --- |
| `internal/kanban/auth/persistent.go` | Allow the `agent` kind in `CreateCredential`, `Register` and `ReplaceCredential`. Store grants by `ClientID` and project in `auth.db`, with audit rows. |
| `privateSettings` in `internal/server/private.go` | Offer `agent`, and edit grants here only. `SetGrant` checks no caller. |
| `privateGuard` in `internal/server/private.go` | It refuses every kind but `reader` and `collector`. Add a Strand route allowlist for `agent` and `reader`, then pass a `Proof` in the request context, as `collectorRequest` does. |
| `internal/mcp/mcp.go` | Build the `Proof` for each tool call from `req.Extra.Header`. Keep the transport stateless. `addTool` filters tools only when `ReadOnly` is set, so agents need their own allowlist. |
| Strand CLI | Send a bearer for remote commands. Don't use the `amy` session. |
| `internal/strand/store` | See below. |
| `internal/strand/storage` | Pass `Get` the pointer that `Policy.Artifact` returned. Never take a digest from the client. |
| `internal/strand/routing` | Fill `Override.By` from a `Decide` result. |

**Store writes.** Use a request-scoped handle for a gate-enrolled project.
One `store.Edit` can mix several actions. Each part needs authorization.

- `Status` needs `AuthorizeStatus`. So does `Claim`, with `in_progress`.
- `Parent` and `Remove` need `Decide`. So should `Controller`, because the
  controller's verdict opens workgraph approval gates.
- Everything else needs `Change`.
- For `Create`, check `Change` on the parent and refuse any status that counts as
  started. A new bead has no recorded status to compare.

Authorize and write under one lock against the same snapshot. `Policy` has no lock
of its own. Return 401 for `ErrUnauthenticated`, 403 for `ErrForbidden` and
`ErrUnconfirmed`, 404 for `ErrUnknown`, and 409 for `ErrStale` and `HeldError`.

**HTML reports.** An agent's report must not run as the app. On the same origin,
its script could read the CSRF token from `/api/auth/session` and act as the owner.
Serve it with a `sandbox` CSP and no `allow-same-origin`, as Work media does, or
from a separate origin.

## Gaps

1. **Human confirmation needs a trusted verifier.** The store requires a
   confirmation bound to the specific operation. The web editing route
   has no confirmation callback and cannot approve or waive a review.
2. **Direct access bypasses all of this.** A process that can run `bd` on the
   project, reach its SQL port or read a `bd serve` token can write anything. Run
   agents as another OS user or on another machine, with only their own token.
3. **Enrollment is explicit.** The writer checks a project revision for each
   write and a bead version for each decision. It ignores caller-supplied
   claim verdicts. Enroll the project before serving edits.
4. **Open issues include** withdrawing an approval, handoffs between projects,
   links that reveal IDs from another project, and streams that outlive a revoked token.
5. **Card progress has no project check.** `AMYTHEST_STRAND_SNAPSHOT` shows child
   counts to anyone who can read the board.

Run `go test ./internal/strand/access` for the model tests.
