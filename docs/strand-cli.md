# Local Strand CLI

`strand` and `st` run the same Go binary. Use `make build-strand` for
`bin/strand` and the relative symlink `bin/st`. To build outside the checkout
and run the focused checks, use the following commands from the module root.

```sh
out=$(mktemp -d)
go build -mod=readonly -buildvcs=false -o "$out/strand" ./cmd/strand
ln -s strand "$out/st"
export PATH="$out:$PATH"
go test -mod=readonly -short ./cmd/strand
go test -mod=readonly -race -count=1 ./cmd/strand
go vet -mod=readonly ./cmd/strand
```

The integration test needs `bd` 1.4 on PATH. It creates a disposable embedded
project and runs native commands with a temporary home and an environment
allowlist. Short mode skips it.

## Read a project

Choose exactly one source. `--repo` takes the directory containing `.beads`.
There is no default project. `--snapshot` takes a JSONL export or split backup
directory. It cannot supply live readiness, a project guard or a revision.
All writes, including recovery, reject snapshots.

```sh
st --repo "$repo" graph --json
st tasks "$epic" --repo "$repo"
st --repo "$repo" status "$epic" --json
st --repo "$repo" ready "$epic"
st --repo "$repo" show "$id"
st --repo "$repo" revision --json
st --snapshot "$export_path" graph
```

`query` is an alias for `graph`. Omit the ID for the whole project except on
`show`, which takes one ID. Exact Herdr graph IDs work for navigation. See
[the read commands](strand.md) for hierarchy, progress and session fields.
`ready` reports native candidates. `status` evaluates the whole graph before
filtering and leaves unverifiable approvals pending. Neither grants permission
to start work or bypass a review.

The five views return a `nodes` array with `--json`. For a supported local
store they also return `project_id` and `revision`. The compact `revision`
command returns just those two fields. Older projects without embedded store
identity retain the original inspection path, without a write revision.
A failed store operation never falls back to a different reader.

## Edit a disposable project

The examples use `jq` and a fresh, disposable bd 1.4 embedded project at
`$repo`. Keep the project ID fixed. Each edit needs the whole-project revision
from the read that informed it, including creates. Inspect the next view
before continuing. An unrelated edit, link or readiness change can invalidate
the previous revision. The value from `bd show` is a different guard.

```sh
view=$(st --repo "$repo" --json graph)
project=$(printf '%s\n' "$view" | jq -er .project_id)
printf '%s\n' "$view" | jq .

inspect_project() {
    view=$(st --repo "$repo" --project "$project" --json graph) || return
    printf '%s\n' "$view" | jq .
}
edit_bead() {
    rev=$(printf '%s\n' "$view" | jq -er .revision) || return
    st --repo "$repo" --project "$project" --if-revision "$rev" --json "$@"
}

epic=$(edit_bead create "Release" --type epic | jq -er .id)
inspect_project
first=$(edit_bead create "Run checks" --parent "$epic" | jq -er .id)
inspect_project
task=$(edit_bead create --title "Publish" --description "Draft" | jq -er .id)
inspect_project
edit_bead nest "$task" "$epic"
inspect_project
edit_bead update "$task" --title "Publish notes" --description= --priority 0
inspect_project
edit_bead link "$task" "$first" --type blocks
st --repo "$repo" status "$epic"
inspect_project
edit_bead close "$first"
inspect_project
edit_bead close "$task"
(cd "$repo" && bd --readonly --json show "$task")
inspect_project
edit_bead reopen "$task"
st --repo "$repo" query "$epic" --json
```

- **Identity.** Use full local bead IDs for every write, including targets.
  The prefix alone identifies neither a project nor an issue. Successful
  edits return `operation`, `project_id` and `id`. Re-read for the next revision.
- **Fields.** Create defaults to an open task at priority 2. It accepts core
  issue types, `--parent` and `--external-ref`. Both create and update accept
  `--title`, `--description`, `--acceptance`, `--assignee` and `--priority`
  (0–4). Omitted fields survive an update. An empty description, acceptance
  or assignee clears that field. Assigning a name does not claim a task.
- **Hierarchy.** `nest CHILD EPIC` moves a bead or subtree under an existing
  open or in-progress epic. Only a parent-child edge changes containment.
- **Links.** `link ID TARGET --type TYPE` adds a directed edge. With `blocks`,
  ID waits for TARGET. With `discovered-from`, TARGET is the origin. Other
  store types include `related`, `tracks`, `until`, `caused-by`, `validates`,
  `relates-to` and `supersedes`. Use one type per ordered pair.
- **Status.** `close` requires unfinished work with no holds or unfinished
  descendants. `reopen` returns a closed bead to open. There is no general
  status setter, unlink, force, approval or controller command.

## Errors and recovery

Failures exit nonzero. Put `--json` first to get a JSON error on stderr even
for later flag errors. Read `code` and `error`. On `stale`, compare a fresh
view with the intended change. On `project`, check the selected directory
and identity. On `held`, inspect the bead, ancestors and prerequisites.

An interrupted write can leave the project pending. Keep other writers out.
Use the original project ID. Recovery needs no new revision because a pending
journal blocks store reads. It can finish an already planned edge transaction.

```sh
st --repo "$repo" --project "$project" --json recover
st --repo "$repo" --project "$project" --json graph
```

The `recovery` field is `none` when no journal existed, `applied` when the
change took effect or `unapplied` when the original state survived. The last
two include the subject ID. Check before retrying a create. On `conflict`,
preserve the journal and inspect with read-only bd. There is no automatic
overwrite, discard or rollback. See [store recovery](strand-store.md).

## Local trust boundary

Use only trusted local directories, project configuration and executables.
The [store](strand-store.md) pins the embedded database, checks bd context,
isolates the bd environment and rechecks the revision under its writer lock.
Reads can create a lock and refresh Dolt files. Independent bd writers ignore
the Strand lock. Keep them out during edits and recovery. The CLI provides
neither an OS network sandbox nor access control for other local processes.

The CLI opens an ordinary store handle without review authority. Enrolled
projects require their trusted service for edits. The CLI supplies no verdicts
and refuses gated, blocked, detached or Strand-managed subjects and paths.
It also holds edits on unverified review or Strand metadata. Moves check the
old path, descendants and new parent. A store refusal is final. No direct bd
write retries it. Only use these commands for plain local work where the OS
user already has authority. Keep untrusted clients behind the
[access and review checks](strand-access.md).

## Choosing between amy and st

`amy strand` reads the viewer configured in `~/.config/amythest/cli.yaml`.
With the Amythest viewer it uses the signed-in server account.
`amy workspace strand` reads the private workspace selection.
Both are read-only. Neither forwards arbitrary arguments to `st`.

For a local database or export, run `st` or `strand` with an explicit
source. These commands use a separate [remote configuration](strand-push.md)
for optional field sync. See the [command guide](strand-commands.md) for the
Herdr session commands and the two different queues.
