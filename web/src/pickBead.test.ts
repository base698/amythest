import assert from "node:assert/strict"
import test from "node:test"
import { beadHref, pickBead, projectRows, searchBeads } from "./pickBead.ts"

// The dialog itself is covered in a real browser by pickBead.browser.mjs.
const node = (id: string, column = "ready", fields = {}) => ({ id, title: "Task " + id, column, priority: 2, ...fields })
const rows = projectRows("lab", { project: "lab", nodes: [
  node("wg-10"), node("wg-2"), node("wg-3", "backlog"), node("wg-4", "in_progress"), node("wg-5", "done"),
  node("wg-6", "ready", { archived: true }), node("wg-7", "ready", { priority: 0 }), node("wg-8", "ready", { title: "  Ship\nthe  docs " }),
] })
const ids = (query: string, done = false) => searchBeads(rows, query, done).found.map(r => r.bead)

test("links go to the exact bead on the board under the Notes mount", () => {
  const project = "Studio / A&B+é", bead = "gt.1+&#2 (x)"
  for (const [base, path] of [["/notes/", "/notes/kanban/_strand"], ["/notes", "/notes/kanban/_strand"], ["/", "/kanban/_strand"]]) {
    const href = beadHref(base, project, bead)
    const url = new URL(href, "https://fixture.invalid")
    assert.equal(url.pathname, path)
    assert.deepEqual(Object.fromEntries(url.searchParams), { project, view: "board", bead })
    assert.equal(url.hash, "")
    assert.doesNotMatch(href, /[()<>\s"]/) // safe as a Markdown link target
  }
})

test("open beads come first and done or archived ones are opt-in", () => {
  assert.deepEqual(ids(""), ["wg-4", "wg-7", "wg-2", "wg-8", "wg-10", "wg-3"])
  assert.equal(searchBeads(rows, "", false).hidden, 2)
  assert.deepEqual(ids("", true).slice(-2).sort(), ["wg-5", "wg-6"])
  assert.equal(searchBeads(rows, "", true).hidden, 0)
  assert.deepEqual(rows.filter(r => r.done).map(r => r.state), ["Done", "Archived"])
})

test("search matches every word in the title or ID, with an exact ID first", () => {
  assert.deepEqual(ids("DOCS ship"), ["wg-8"])
  assert.deepEqual(ids("docs wg-8"), ["wg-8"])
  assert.deepEqual(ids("docs wg-2"), [])
  assert.equal(rows.find(r => r.bead === "wg-8")?.title, "Ship the docs")
  const more = [...rows, ...projectRows("other", { project: "other", nodes: [node("wg-1", "backlog"), node("wg-11", "in_progress")] })]
  assert.deepEqual(searchBeads(more, " wg-1 ", false).found.map(r => r.bead), ["wg-1", "wg-11", "wg-10"])
  assert.deepEqual(searchBeads(rows, "wg-5", false), { found: [], hidden: 1 })
})

test("another project's response or a malformed one is refused", () => {
  for (const data of [null, [], "x", { project: "other", nodes: [] }, { project: "lab" }]) assert.throws(() => projectRows("lab", data))
  const [row, ...rest] = projectRows("lab", { project: "lab", nodes: [null, { title: "No ID" }, { id: "wg-1" }] })
  assert.deepEqual([row.bead, row.title, row.state, rest.length], ["wg-1", "wg-1", "", 0])
})

test("a foreign mount is rejected and an aborted call resolves to null, both without a request", async t => {
  const request = t.mock.method(globalThis, "fetch", async () => assert.fail("Unexpected request"))
  for (const base of ["//outside/", "https://outside/", "notes/", "/notes/?x"]) await assert.rejects(pickBead({ base }), /Invalid Notes mount/)
  assert.equal(await pickBead({ base: "/notes/", signal: AbortSignal.abort() }), null)
  assert.equal(request.mock.callCount(), 0)
})
