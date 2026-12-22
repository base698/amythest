# Amythest 2.1 review plan

Open the [27-check review sheet](../examples/amy-21-review.html) in a browser.
Each check has an action, an expected result and room for evidence. Mark
Pass, Issue or Blocked. Click a selected result again to clear it. **Review
results** produces a text summary. Copy that summary before closing the
page. The checklist has no account access or persistent storage.

Start with the first three groups for the new work. Run the rest before
a release. The [area guide](strand-areas.md) describes the commands,
approval rules and recovery steps.

## What to check by hand

Give the CLI work, destructive cases, timing runs and recovery checks to
the agent. Use disposable tasks and notes for these checks.

1. In the installed Herdr panel, find the next task on a busy board. Look
   up a completed prerequisite and return to the list. Check whether long
   titles, selection and arrow direction make sense at your usual width.
2. On a phone, change a task's column and add a prerequisite using Requires.
   Check whether the project scope is obvious and whether you can reach
   the Canvas preview controls without losing your place.
3. Edit a description while another window has the same task open. Check
   whether you can tell when the save finishes and recover the second
   draft after a conflict. Preview deletion of a held task and check whether
   the explanation tells you what to do next. Cancel the preview.
4. In Focus, check a test task on the second Open Loops tab. It should
   disappear from Open vault tasks. Uncheck it and verify it returns.
   Repeat in a daily note with two identically named tasks. Reload and
   check that only the intended line changed.
5. From Focus, open an imported Triage card and change its priority from
   P1 to P3. Save, reopen it and use **Open on board**. Confirm both views
   show P3 and the original status, description and labels are intact.

## Set up

- Record the build, OS, browser, Herdr version and Beads version. Use the
  same build of the web assets, server, `amy`, `st` and Herdr mod. Sign in to
  a **disposable private workspace** in two windows. Keep live agent dispatch
  off. Check navigation on a phone-sized screen and a desktop.
- Create a test area containing Reader and Writer. Under Reader, create a
  strand with two tasks and a direct task. Add an outside dependent in Writer.
  Add one related link, a note link, a comment and an attachment. Record all
  original IDs. Create a second area for move tests. Use fresh branches for
  each destructive test.
- Prepare two temporary bd 1.4 checkouts with distinct prefixes. Use one for
  references and one for imports. In the import checkout, give task A two
  labels, a comment and acceptance criteria. Make B require A. Record the
  original revision, status, author and comment time. Link both projects to
  this repository. Record the revision after each write.
- For read-only visual checks, compare Platform with Done shown and hidden.
  For reproducible counts use the synthetic 72-task, 600-completed-task
  and 15-task chain tests. Current live counts can change.
- To replay those cases on a copy of Test Area, save the output of
  `amy strand -project 'Area · Test Area'` in a private temporary file.
  Set `STRAND_TEST_AREA` to its path for the Node tests below, then
  remove the file. The tests add tasks in memory under the first two
  empty projects. They leave the server unchanged.

## Automated checks

Run from the checkout with Go, Node 24, web dependencies and bd 1.4 installed.
The native tests use temporary stores. Confirm they actually ran by checking
the verbose output for skipped tests. The short suite alone omits them.

```sh
go test -short ./...
go test -count=1 -v ./internal/server -run 'TestFocusPriorityOnImportedCard|TestAreaIDSearch'
go test -count=1 -timeout 30m -v ./internal/strand/area
npm run typecheck
npm run test:web
node --test herdr/mods/strand/*.test.mjs
herdr-app check herdr/mods/strand
npm run build
for testfile in web/kanban-ui/*.browser.mjs web/src/pickBead.browser.mjs; do
  node "$testfile" "${PLAYWRIGHT_CORE:-playwright-core}" || exit 1
done
git diff --check
```

The browser checks use Playwright and synthetic data. Set `PLAYWRIGHT_CORE`
to the absolute directory of a separate `playwright-core` install if needed.
Use a matching Playwright Chromium installation. The area workspace check
also accepts `CHROMIUM_PATH` and an optional `AMY_REVIEW_SHOTS` directory.
For a release candidate, also run `make test` for the full Go suite.

## Compare save times

Use the same server build and a separate loopback-only copy of the catalog
on the target machine. Keep dispatch off. Record the initial revision and
the sizes of the catalog and the two test areas. Add disposable tasks to a
small project and a busy one. Time creates, title changes and description
changes separately. Submit unchanged values once and check the revision.
Compare area creation after an idle period with two immediate repeats.

Measure from submit to visible confirmation, split at the first and last
response byte, then compare with direct requests on the host. Record command
names and durations only. Keep instrumented runs separate from medians.
Overlap saves in different areas using one revision and verify that a stale
write cannot silently overwrite the winner. Check reads during the write.
Afterward verify the live catalog stayed untouched and remove the copy.

## Review order and pass conditions

| Review | Expected evidence |
| --- | --- |
| Manual actions | Close preserves history. Reopen restores the previous parking state. A pending decision stays unanswered. Cancel and stale confirmation change nothing. Single delete keeps children. Cascade removes only the previewed IDs. Check the external dependency and related bead in both areas. |
| Answer awaiting delivery | Ask on an open prerequisite. After acknowledgment, check that Close and Delete are hidden. Submit a choice and move the prerequisite to Done. Claim the dependent task. Verify the preview names both the missing receipt and the active claim. Collect the answer, reload, and verify only the claim remains. Release the claim, preview again and cancel. |
| Completed prerequisite | In a two-task project verify the same Done bead and dependency arrow in both graphs. Toggle Hide done and Show done in Herdr. Check that a large project still starts with completed beads hidden. |
| Herdr boards | Show 14 outstanding tasks out of 72. Find the one active task and the first ready task. Inspect a blocker. Reveal completed work and look up a hidden ID. Return to the original page and graph position. Check that a dependency chain opens as a graph. |
| Repository associations | Inspect both project paths and both repositories for the same canonical bead. A reference leaves the source writable. A transfer preserves links, labels, comments, acceptance criteria, schedule and aliases. The original becomes deferred. Unlinking one association leaves the others intact. |
| Import recovery | Run `TestImportLinkedRetry` with its simulated lost reply. Confirm both incomplete selections fail before publication, a changed retry fails, and an unchanged retry finishes forwarding without duplication. Check a conflicting repository mode, stale source and custom metadata separately. |
| Archived area | On a disposable migration, inspect a task in an archived area's open General project. New is disabled and the explanation names the area. Notes and Herdr exclude it from creation. View the area without a write. Set it to Ready, select the original task and create a sibling. The new task belongs to General. Deferred tasks keep their status. Run `TestCreateInArchivedArea` for the native regression. |
| Create and move cards | Time area creation just after boot and again once the spare is ready. Confirm distinct database IDs. Drag a Ready task through Working, Blocked, Open, Working, Review, Done and Open. Check the claim and parent after each move and reload. Repeat using Column on a phone. Test a rejected drop, a drop onto another task and a drop onto a strand. Run `TestPreparedAreaAndColumnMoves` for the native regression. |
| Hierarchy and scheduling | Check direct tasks, No strand, assignment, cross-area aliases, discarded prerequisites, mixed active and blocked counts and the separate Review and Done steps. Backlog and Triage stay unclaimable. |
| Bead links | Open a ready task. Verify Requires starts in This project and includes tasks under sibling strands. Search by title, old ID and path. Widen to This area and All areas without losing the query. Confirm Enter only selects. Link an open prerequisite and check that the original task waits until the target is Done. Check self, duplicate and cycle filtering. Repeat with Related and verify readiness stays unchanged. |
| Clients and decisions | Compare web, Herdr and terminal IDs. Verify Focus, Browse, Find, note capture, backlinks and report isolation. Check stale choices, request changes, wrong session, reconnection and one receipt. A receipt alone does not prove execution. |
| Access and release | Exercise a stale revision, missing CSRF and an ungranted agent. On a private migration copy check aliases, counts, attachments, restart and rollback. Test queued handoffs with a fake launcher, including zero orders, a missing approval, a duplicate and a stale claim. |

## Record the decision

Record the build and date, the affected IDs and revisions, the actual result,
the expected result and the shortest reproduction. Mark unavailable checks
Blocked. Keep evidence private. Treat silent data loss, an unintended delete,
two writable copies, a skipped gate or an unauthorized launch as a release
blocker. Repeat failed cases after fixes and rerun related regression checks.
Publication and deployment are separate decisions.
