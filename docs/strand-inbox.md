# Reviewing Strand decisions

The inbox lists the [reviews](strand-gates.md) in a project that wait for a person.
Each entry says what is asked, what changed since the last decision, the exact
version, and which beads an approval would release.

The inbox API is off by default. On an enrolled project with the inbox
enabled, open **Details** on a card to see **Needs you** and the decisions
waiting for review. Approving, rejecting, requesting changes and taking
over require [human confirmation](#human-confirmation).
Published snapshots cannot authorize a decision.

## Turning it on

1. [Enroll](strand-gates.md) the project and configure it in
   [`AMYTHEST_STRAND_EDITS`](strand-views.md#private-configuration). Give the reviewer
   both `read` and `review`. Taking over also needs `edit`, and `run` for a bead
   that hasn't started.
2. Make a private folder for the decision log, and put its absolute path in
   `AMYTHEST_STRAND_INBOX`. It can't overlap the vault, a repository, an export or
   the picker's folder.

   ```sh
   mkdir -m 700 ~/strand-inbox
   ```

3. Restart the private server. The default mount supports listing reviews.

It mounts only with private sign-in. If the configuration is wrong, the server logs
a warning and leaves the routes out.

## Human confirmation

The inbox is read-only by default. An agent can hold the owner's cookie
and password. To let a person decide, the administrator can pin an existing
WebAuthn registration to the exact private login name. The inbox has no
self-registration route. Provision the passkey separately with a trusted
registration flow for this hostname, and verify the account holder there.

Set `AMYTHEST_STRAND_PASSKEYS` to a private JSON configuration and restart
the server. Use the exact HTTPS origin, including a nondefault port if
needed, without a path or trailing slash. The relying party ID is that
origin's hostname. For local testing, HTTP works only on `localhost` with
HTTP explicitly enabled.

```json
{
  "origin": "https://review.example.invalid",
  "reviewers": [{
    "user": "reviewer",
    "handle": "<registered user handle>",
    "credential_id": "<credential ID>",
    "public_key": "<COSE public key>",
    "backup_eligible": false,
    "sign_count": 0
  }]
}
```

Encode the three binary fields using standard padded Base64. Use the
original registration's opaque user handle, credential ID, CBOR-encoded
COSE public key, backup eligibility flag and latest signature counter.
Never supply a private key. Allow one distinct passkey per reviewer.
The server still checks each project's grants and contributor rules.
Reviewers without a registration can read only. Malformed registrations or
damaged counter records at startup leave decisions disabled.

The server uses [go-webauthn](https://pkg.go.dev/github.com/go-webauthn/webauthn/webauthn)
to require presence and user verification. Each prompt expires after a
minute and applies to one exact review, version, action, note and reviewer.
An answer can succeed only once. Restarting clears all pending prompts.
The server saves counter and backup state as `passkey-*.json` in the private
inbox directory. Use a single server process for that directory and include
it in backups. To revoke a key, remove its registration and restart.

A custom host can supply its own ceremony and a separate starter.

```go
s.mountStrandInbox(sources, strandInboxOptions{Ceremony: passkeys, Start: start})
```

| Method | Job |
| --- | --- |
| `Begin(ctx, challenge)` | Return a prompt for the browser. It confirms nothing |
| `Finish(ctx, challenge, response)` | Check the response and use it up. Refuse another challenge, a second use or an expired prompt |

The challenge names the person, bead, project revision, gate, version and verdict. Its
`Digest` covers the action and note. `Finish` runs under the project's write lock, so it
must not wait for anyone or call the store.

## The four actions

| Action | What it does |
| --- | --- |
| **Approve** | Passes this gate for this version. It can release beads and start one |
| **Reject** | Keeps the gate closed for this version |
| **Request changes** | Same as reject, with a required note |
| **Take over** | Assigns the bead to you. Every review stays open |

Each version gets one decision per gate. A new version can be decided again.

- **Notes stay in the inbox.** They aren't written to the bead, because that edit would
  make you a contributor, who can't approve the next version. Agents don't see them.
- **Taking over never interrupts anyone.** `bd` refuses to reassign a claimed bead, so it
  has to be unassigned or in `verify`. It also needs somebody else who can
  review the bead and what depends on it, because you no longer can. With one reviewer it
  is therefore unavailable. Agents that have Edit can still change the bead.
- **Looking isn't deciding.** Opening the inbox, asking for a prompt, a finished turn and
  old `review` or `approval` metadata never approve anything.

## Entries

`GET /kanban/api/strand/inbox?project=KEY` returns the `revision`, `items` and `history`.

| Field | Meaning |
| --- | --- |
| `review` | Identifies the project, gate and version. Send it back to decide |
| `request` | `start`, `spawn`, `handoff` or `complete`: the step an approval allows |
| `source`, `required_by` | Whose result is handed over, and the epic whose rule applies |
| `version` | Digest of everything reviewed |
| `evidence` | The beads and published files that the version covers |
| `changes` | What differs from the last version that got a decision on this gate |
| `impact` | What an approval would do |
| `actions`, `unavailable` | What you can do, and a reason for the rest |

**`state`**

| State | Meaning |
| --- | --- |
| `needs_you` | Ready for a decision |
| `early` | Nothing to review yet. `waiting_on` lists the beads to finish or publish first |
| `rejected`, `changes_requested` | Waiting for a new version |
| `void` | Approved, but the reviewer has since lost Review or worked on it. Needs a new version |

**`changes`** names the fields and files that differ on each bead. `basis` is `first` if
the gate was never decided, and `unavailable` if it was decided outside the inbox.
`unexplained` means that the version moved with no visible difference, for example after
work was reopened.

**`impact`**

- `releases` are the beads whose last review hold goes away. `ready` means nothing
  else is known to hold them. `may_stay_blocked` is set because the store won't
  reopen a bead that someone also blocked by hand, and doesn't say which those are.
- `held` are this bead and the ones right after it, if they stay held, with the reasons.
- `starts` is the one bead that this approval would start.
- `lapses_when_closed` are open beads that the version covers. When one closes, the
  version changes and the approval stops counting.
- `cannot_review_after_take_over` are the beads you could no longer review.

Show the work at the same `revision` you send back. The
[edit route](strand-views.md#adapter-and-save-control) accepts it in `If-Match`.

## Deciding

1. `POST /kanban/api/strand/inbox/confirm?project=KEY` runs the store's checks and
   returns a `prompt`. It records nothing.
2. `POST /kanban/api/strand/inbox?project=KEY` sends the same body, plus the person's
   response as a string in `confirmation`.

```json
{"project_id": "…", "revision": "…", "review": "…", "action": "request_changes", "note": "Show the totals"}
```

Both need the session's `X-CSRF-Token`. The result has the recorded `decision`, the beads
`released`, what was `started`, and the new `revision`, all read back after the write.

| Code | Meaning |
| --- | --- |
| 400, 415 | Unknown, missing, repeated or null fields, or not JSON |
| 401 | Signed out, even if that happened while you were confirming |
| 403 | No grant, bad CSRF token, not confirmed, or your own work. Bearer tokens never work here |
| 409 | The project or version changed, it is too early, or this version is already decided |
| 503 | Couldn't verify the outcome. Send the same request again |

**Sending it again is safe.** A recorded decision comes back with `replayed` set and isn't
confirmed, recorded or started twice. A different action, note or person gets 409.

## Starting the next bead

By default nothing starts. An approved bead just becomes ready. With `Start`, the inbox
asks for at most one agent per decision, on the approved bead itself, and only if:

- the request was to start, spawn or hand over, not to complete
- the approval still counts, and no other review of those steps is open
- the store reads the bead back as claimable and unassigned

An approval can also release a bead further on that was approved earlier. That one is
listed but not started.

The log records each start before asking, once per bead and version. If the call fails,
`state` is `unknown` and it isn't repeated, because an agent might be running. Check, then
start it yourself.

`Start` must use its own identity and check the bead again with `store.Dispatch`, since
reviewers can't dispatch work on their own approval. It has 20 seconds and should queue
the work, not wait for it. The [runner](strand-runner.md) can't fill this role yet. Its
command refuses projects with enforced reviews, and `Sweep` starts everything that is ready.

## The log

The store's signed state alone decides whether a review passed. The log adds the action,
note, time, predicted releases and fingerprints of what was reviewed, without issue
text. It is written after the person confirms and before the store records, so no inbox
decision lacks an entry. An entry without a matching store record is ignored.

Files are signed with the project's gate key. If one is damaged, the inbox stops for that
project until the file is restored. Back the folder up with the project. Losing it
loses notes and comparisons, and the memory of what was started, but no approvals.

## Limits

- The list can't show earlier contributors, because the store doesn't expose them. The
  confirm step refuses them.
- If the store records a decision but fails to reopen the bead, the bead stays blocked
  until the next store write or `SyncGates`. Then send the request again.
- Each request runs `bd` several times and can take seconds.
- Decisions can't be withdrawn.

## Reviewing a file

A preview requires a publication for this reviewer that matches the selected
inputs and their assets, including every content hash. The file name and size
alone cannot establish a match. If a publication changes, an old review link
returns a conflict. Refresh and check the new evidence before deciding.

## Checks

```sh
go test -mod=readonly -race ./internal/strand/inbox
go test -mod=readonly -race -run TestStrandInbox ./internal/server
```

The first compares the predictions with the real gates engine on 300 generated projects.
The second uses a temporary bd 1.4 project and takes about two minutes. `-short` skips it.

The browser integration uses a temporary project, two signed-in sessions,
the production verifier, a virtual passkey and a simulated agent start. It exercises the private
HTTP routes over loopback. Set the path to an installed Playwright package
with Chromium available.

```sh
STRAND_DECISIONS_TEST_PLAYWRIGHT=/path/to/playwright-core \
  go test -mod=readonly -count=1 -timeout 12m -run '^TestStrandDecisionCard$' ./internal/server
```

## Remote handoffs

In Herdr open **Strand → Handoffs → Edit in Amythest**. In the browser
open **Graph → Handoffs**. Choose an existing handoff from a child Strand
and choose approval, completion of all tasks, or specific milestones.
Only an unstarted receiver can change. Review the proposed change and
confirm with your passkey. This changes the condition for one receiver.
A separate decision in the receiving bead's **Overview** approves the work.
An approval only applies to the version you inspected.

Set `strand.viewer: amythest` and `strand.remote_only: true` in the client's
private YAML to keep Herdr on the signed-in source. Local chat jumps still
use verified terminal bindings on this computer. A retired Herdr library
can keep just those bindings in a private `remote-sessions.json` beside
`server-links.json`. Its presence disables the old library and local
queue writer. Back up the original library before retiring it. Inspect the
remote list with `amy strand -project "$project" -routes`.

For an existing, enrolled Herdr library with several independent roots,
set `AMYTHEST_STRAND_LIBRARY` in private service configuration. Its JSON
object has a `source` containing one [edit source](strand-views.md) and
a `roots` array of objects with `alias` and `root`. Supply exact configured
view names and full top-level epic IDs. All these roots share the same
private grants. Keep separate trust domains in separate libraries. Never
expose this library through another writer or set an edit alias for the
same project. Set `AMYTHEST_STRAND_INBOX` as above. The live view includes
project titles, statuses, links and published outputs. Private session
metadata stays in the service. Regular snapshot bindings stay read-only.

As an alternative to pinning a previously registered reviewer, a server
operator may enable **first registration** for one owner with
`AMYTHEST_STRAND_ENROLL`. Supply an object with the exact HTTPS `origin`,
private login `user` and `code_sha256`, the lowercase hex SHA-256 of an
independently generated high-entropy one-time code (32 random bytes encoded
as base64url, hashed as the displayed text without whitespace). Give the
code to the owner privately. In Handoffs the owner enters the code, clicks
Continue and creates a passkey with user verification. Remove the code
after setup. Retain the configuration and back up the inbox including
`enrolled-passkey.json` and counter files. A registration survives restart
and cannot be replaced through the browser. Setup does not approve any
work. Pinned passkeys take precedence and disable setup.
