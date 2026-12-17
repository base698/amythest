import assert from "node:assert/strict"
import test from "node:test"
import { setImmediate as tick } from "node:timers/promises"
import { attachStrandMessage, inspectorLinks, setupStrandNotes, strandCard, strandHref, strandLinks, strandSearch } from "./strandNotes.ts"

const bead = {
  kind: "bead", project_id: "verified", bead: "wg-1", title: "<img src=x>",
  archived: false, url: "kanban/_strand?bead=wg-1&project=local&view=board",
} as const
const ref = { project: "local", revision: "v1", project_id: bead.project_id, bead: bead.bead }
const doc = {
  kind: "work", run_id: "r", key: "lab:1", title: "User", archived: false, can_attach: true,
  url: "kanban/api/strand/notes?key=lab%3A1&run_id=r&open=1", excerpt: "private",
} as const
const endpoint = "/notes/kanban/api/strand/notes"

test("mounted links and old card locations use only the exact, granted mapping", async t => {
  for (const bad of ["//outside", "https://outside", "\\outside", "../x", "a/%2e%2e/x", "%2fx", "javascript:alert(1)"]) {
    assert.throws(() => strandHref("/notes/", bad))
  }
  assert.equal(strandHref("/notes", "A/B%20C"), "/notes/A/B%20C")
  const urls: string[] = []
  t.mock.method(globalThis, "fetch", async (url: string, options: RequestInit) => {
    urls.push(url)
    assert.equal(options.credentials, "same-origin")
    assert.equal(options.cache, "no-store")
    return url.endsWith("k_missing") ? new Response(null, { status: 404 }) : Response.json(bead)
  })
  for (const [board, hash] of [["old", "#card-k_old"], ["new/board", "#^card-k_old"], ["old/done", "#k_old"]]) {
    assert.equal(await strandCard("/notes/", "/notes/kanban/" + board, hash), "/notes/" + bead.url)
  }
  assert.deepEqual(urls, Array(3).fill(endpoint + "?card=k_old"))
  assert.equal(await strandCard("/notes/", "/kanban/b", "#card-k_old"), null)
  assert.equal(await strandCard("/notes/", "/notes/kanban/b", "#card-k_missing"), null)
  assert.equal(urls.length, 4)
})

test("attachment sends only pinned identities with CSRF, never the search excerpt", async t => {
  const bodies: string[] = []
  t.mock.method(globalThis, "fetch", async (url: string, options: RequestInit) => {
    assert.equal(url, endpoint + "?project_id=verified&bead=wg-1&project=local&revision=v1")
    assert.equal(options.method, "POST")
    assert.equal(new Headers(options.headers).get("X-CSRF-Token"), "test-csrf")
    assert.equal(new Headers(options.headers).get("If-Match"), '"snapshot"')
    bodies.push(String(options.body))
    return new Response(null, { status: 204 })
  })
  await attachStrandMessage("/notes/", ref, doc, "test-csrf", '"snapshot"')
  await attachStrandMessage("/notes/", ref, { ...doc, kind: "message", message: "m", conversation: "room" }, "test-csrf", '"snapshot"')
  await assert.rejects(attachStrandMessage("/notes/", ref, { ...doc, can_attach: false }, "test-csrf", '"snapshot"'))
  await assert.rejects(attachStrandMessage("/notes/", ref, doc, "", '"snapshot"'))
  assert.deepEqual(bodies.map(s => JSON.parse(s)), [{ run_id: "r", key: "lab:1" }, { conversation: "room", message: "m" }])
})

test("search keeps the archive switch, rejects foreign targets and verifies the project", async t => {
  t.mock.method(globalThis, "fetch", async (url: string) => {
    const q = new URL(url, "https://fixture.invalid").searchParams
    if (q.has("bead")) return Response.json({ self: bead, forward: [doc], backlinks: [] })
    if (q.get("q") !== "a & b") return Response.json([{ ...doc, url: "//outside" }])
    return Response.json(q.get("include_archived") === "1" ? [{ ...doc, archived: true }] : [])
  })
  assert.deepEqual(await strandSearch("/notes", "a & b", false), [])
  assert.equal((await strandSearch("/notes", "a & b", true))[0].archived, true)
  await assert.rejects(strandSearch("/notes", "bad", false))
  assert.equal((await strandLinks("/notes", ref)).forward[0].key, doc.key)
  await assert.rejects(strandLinks("/notes", { ...ref, project_id: "other" }))
})

// Only the DOM methods used by the note island. This exercises the real
// navigation and cleanup code without a browser, socket or live vault.
class ElementFixture {
  dataset: Record<string, string> = {}
  children: ElementFixture[] = []
  attrs = new Map<string, string>()
  className = ""
  textContent = ""
  isConnected = true
  href = ""
  classList = { remove: () => { this.className = "" } }
  get childElementCount() { return this.children.length }
  append(...children: ElementFixture[]) { this.children.push(...children) }
  remove() { this.isConnected = false }
  getAttribute(k: string) { return this.attrs.get(k) ?? null }
  setAttribute(k: string, v: string) { this.attrs.set(k, v) }
  removeAttribute(k: string) { this.attrs.delete(k) }
  closest() { return null }
}

test("same-label wikilinks, native backlinks, changed versions and stale SPA responses", async t => {
  const anchors = [new ElementFixture(), new ElementFixture()]
  for (const a of anchors) { a.textContent = "Launch"; a.className = "internal broken" }
  const content = { querySelectorAll: () => anchors, isConnected: true }
  const article = Object.assign(new ElementFixture(), { querySelector: () => content })
  article.dataset.strandVersion = "hash"
  const graph = { dataset: { slug: "Plan" } }
  Object.defineProperty(globalThis, "document", { configurable: true, value: {
    body: { dataset: { base: "/notes/" } }, getElementById: () => graph, querySelector: () => article,
    createElement: () => new ElementFixture(),
  } })
  t.after(() => { Reflect.deleteProperty(globalThis, "document") })
  const data = {
    self: { kind: "note", slug: "Plan" }, forward: [bead], backlinks: [doc], version: "hash",
    wikilinks: 2, inline: [{ position: 1, label: "Launch", url: bead.url }],
  }
  const pending = Promise.withResolvers<Response>()
  let calls = 0
  t.mock.method(globalThis, "fetch", async () => ++calls === 1 ? pending.promise : Response.json(data))
  setupStrandNotes()
  setupStrandNotes()
  await tick()
  pending.resolve(Response.json(data))
  await tick()
  assert.equal(anchors[0].getAttribute("href"), null)
  assert.equal(anchors[1].getAttribute("href"), "/notes/" + bead.url)
  assert.equal(article.children.length, 1)
  const nav = article.children[0]
  assert.equal(nav.children[1].children[0].children[0].textContent, "<img src=x> · verified / wg-1")
  assert.equal(nav.children[3].children[0].children[0].href, "/notes/" + doc.url)
  article.dataset.strandVersion = "changed"
  setupStrandNotes()
  await tick()
  assert.equal(nav.isConnected, false)
  assert.equal(anchors[1].getAttribute("href"), null)
  assert.equal(article.children.length, 1)
})

test("inspector pins the displayed board, rejects stale revisions and reuses the matching token", async t => {
  const current = { project: "local", nodes: [{ id: "wg-1", title: "A & B" }] }
  const signal = new AbortController().signal
  let stale = false
  t.mock.method(globalThis, "fetch", async (url: string, options: RequestInit) => {
    const q = new URL(url, "https://fixture.invalid").searchParams
    if (q.has("for_project")) {
      assert.equal(q.get("for_project"), "verified")
      assert.equal(new Headers(options.headers).get("If-Match"), '"v1"')
      return Response.json([doc])
    }
    if (!q.has("project_id")) {
      assert.equal(q.get("view_hash")?.length, 64)
      assert.equal(q.get("project"), "local")
    }
    return Response.json({
      project: "local", revision: stale ? "v2" : "v1", view_hash: stale ? "wrong" : q.get("view_hash"),
      self: bead, forward: [], backlinks: [],
    }, { headers: { ETag: '"v1"' } })
  })
  const page = await inspectorLinks("/notes/", current, "wg-1", signal)
  assert.equal(page.self.project_id, "verified")
  assert.equal(page.etag, '"v1"')
  await strandSearch("/notes/", "a", false, signal, { project_id: page.self.project_id!, etag: page.etag! })
  const edits = { ...current, project_id: "verified", revision: "v1" }
  await inspectorLinks("/notes/", edits, "wg-1", signal)
  stale = true
  await assert.rejects(inspectorLinks("/notes/", edits, "wg-1", signal))
  await assert.rejects(inspectorLinks("/notes/", current, "wg-1", signal))
  await assert.rejects(inspectorLinks("/notes/", { ...current, revision: "v1" }, "wg-1", signal))
})
