// The Notes and Kanban shells share this private endpoint. All destinations
// returned by it are relative to the Notes mount.
export type BeadRef = { project_id: string; bead: string }
export type InspectorRef = BeadRef & { project: string; revision: string }
export type Source = { slug: string; version?: string } | BeadRef | InspectorRef | { run_id: string; key: string } | { conversation: string; message: string }
export type Item = {
  kind: "note" | "bead" | "work" | "message" | "task" | "job"
  title: string
  url: string
  archived: boolean
  can_attach?: boolean
  slug?: string
  project_id?: string
  bead?: string
  key?: string
  run_id?: string
  conversation?: string
  message?: string
}
export type Links = {
  self: Item
  forward: Item[]
  backlinks: Item[]
  inline?: { position: number; label: string; url: string }[]
  wikilinks?: number
  version?: string
  project?: string
  revision?: string
  view_hash?: string
  etag?: string
}
export type Hit = Item & { excerpt: string; date?: string; slug: string }

function mount(base: string) {
  if (!/^\/(?!\/)/.test(base) || /[?#\\]/.test(base)) throw new Error("Invalid Notes mount")
  return base.endsWith("/") ? base : base + "/"
}

export function strandHref(base: string, relative: string) {
  if (typeof relative !== "string" || /^[a-z][\w+.-]*:|^\/|\\|[\u0000-\u0020]/i.test(relative)) throw new Error("Invalid link")
  const path = relative.split(/[?#]/, 1)[0]
  if (path.split("/").some(segment => {
    const decoded = decodeURIComponent(segment)
    return decoded === "." || decoded === ".." || /[\\/]/.test(decoded)
  })) throw new Error("Invalid link")
  return mount(base) + relative
}

function endpoint(base: string, params: Record<string, string>) {
  return mount(base) + "kanban/api/strand/notes?" + new URLSearchParams(params)
}

const privateRequest = { mode: "same-origin", credentials: "same-origin", cache: "no-store", redirect: "error" } as const

async function read(base: string, params: Record<string, string>, signal?: AbortSignal, etag?: string) {
  const response = await fetch(endpoint(base, params), { ...privateRequest, signal, headers: etag ? { "If-Match": etag } : {} })
  if (!response.ok) throw new Error("Links unavailable")
  return response
}

function matches(item: Item, ref: Source) {
  if ("slug" in ref) return item.kind === "note" && (item.slug ?? "") === ref.slug
  if ("bead" in ref) return item.kind === "bead" && item.project_id === ref.project_id && item.bead === ref.bead
  if ("key" in ref) return item.kind === "work" && item.run_id === ref.run_id && item.key === ref.key
  return item.kind === "message" && item.conversation === ref.conversation && item.message === ref.message
}

async function linksPage(base: string, params: Record<string, string>, signal?: AbortSignal) {
  const response = await read(base, params, signal)
  const page = await response.json() as Links
  page.etag = response.headers.get("ETag") ?? undefined
  for (const item of [...page.forward, ...page.backlinks, ...(page.inline ?? [])]) strandHref(base, item.url)
  return page
}

export async function strandLinks(base: string, ref: Source, signal?: AbortSignal) {
  const page = await linksPage(base, ref, signal)
  if (!matches(page.self, ref)) throw new Error("Wrong link source")
  return page
}

export type BoardSnapshot = { project: string; nodes: unknown[]; project_id?: string; revision?: string }

// Reproduce the server's HTML-unescaped JSON encoding with a final newline.
// The digest establishes freshness only. The server independently checks the
// project ID, exact snapshot bytes, membership and grants.
export async function inspectorLinks(base: string, current: BoardSnapshot, bead: string, signal: AbortSignal) {
  const { project, project_id, revision } = current
  let page: Links
  if (project_id !== undefined || revision !== undefined) {
    if (!project_id || !revision) throw new Error("Incomplete project binding")
    page = await strandLinks(base, { project, project_id, revision, bead }, signal)
    if (page.revision !== revision) throw new Error("Stale revision")
  } else {
    const text = JSON.stringify({ project, nodes: current.nodes }).replace(/\u2028/g, "\\u2028").replace(/\u2029/g, "\\u2029") + "\n"
    const hash = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text))
    const view_hash = Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, "0")).join("")
    signal.throwIfAborted()
    page = await linksPage(base, { project, view_hash, bead }, signal)
    if (page.view_hash !== view_hash) throw new Error("Stale view")
  }
  if (page.project !== project || !page.revision || page.self.kind !== "bead" || !page.self.project_id ||
      page.self.bead !== bead || !page.etag) throw new Error("Incomplete link response")
  return page
}

// Compatible with search.ts. The server applies the native snippetHTML
// escaping to all sources. Preserve the archive switch on every request.
export async function strandSearch(base: string, q: string, archived: boolean, signal?: AbortSignal, picker?: { project_id: string; etag: string }) {
  const params: Record<string, string> = { q, include_archived: archived ? "1" : "0" }
  if (picker) { params.kind = "message"; params.for_project = picker.project_id }
  const response = await read(base, params, signal, picker?.etag)
  const results = await response.json() as Hit[]
  return results.map(hit => {
    strandHref(base, hit.url)
    return { ...hit, slug: hit.slug ?? "" }
  })
}

// Only a locally mapped legacy ID may replace the original board route.
export async function strandCard(base: string, path: string, hash: string, signal?: AbortSignal) {
  const root = mount(base) + "kanban/"
  if (!path.startsWith(root)) return null
  const board = /^[a-z0-9][a-z0-9-]{0,63}(\/(?:board|done)(?:\.md)?)?$/.exec(path.slice(root.length))
  if (!board) return null
  const id = /^#\^?card-([\w-]+)$/.exec(hash)?.[1] || (board[1] && /^#\^?([\w-]+)$/.exec(hash)?.[1])
  if (!id) return null
  try {
    const result = await (await read(base, { card: id }, signal)).json() as Item
    if (result.kind !== "bead" || !result.project_id || !result.bead || !result.url.startsWith("kanban/_strand?")) return null
    return strandHref(base, result.url)
  } catch {
    return null
  }
}

export async function attachStrandMessage(base: string, ref: InspectorRef, item: Item, csrf: string, etag: string, signal?: AbortSignal) {
  const source = item.kind === "work" && item.run_id && item.key ? { run_id: item.run_id, key: item.key }
    : item.kind === "message" && item.conversation && item.message ? { conversation: item.conversation, message: item.message } : null
  if (!csrf || !etag || !ref.project || !ref.revision || !source || !item.can_attach) throw new Error("Attachment unavailable")
  const response = await fetch(endpoint(base, { project_id: ref.project_id, bead: ref.bead, project: ref.project, revision: ref.revision }), {
    ...privateRequest, method: "POST", signal, body: JSON.stringify(source),
    headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf, "If-Match": etag },
  })
  if (response.status !== 204) throw new Error("Could not attach the message")
}

export function linkLabel(item: Item) {
  const context = item.kind === "bead" ? item.project_id + " / " + item.bead
    : item.kind === "work" ? "Work · " + item.key
    : item.kind === "message" ? "Message · " + item.message : item.kind
  return [item.title, context, item.archived && "Archived"].filter(Boolean).join(" · ")
}

let cleanup: (() => void) | undefined

// Call from main.ts init() on every private note navigation, including SPA
// refreshes. Normal note-to-note links, embeds and backlinks stay native.
export function setupStrandNotes() {
  cleanup?.()
  cleanup = undefined
  const article = document.querySelector<HTMLElement>("main article.note")
  const content = article?.querySelector<HTMLElement>(".note-content")
  const slug = document.getElementById("graph-canvas")?.dataset.slug
  if (article?.dataset.areaLinks && slug && content) {
    const root = mount(document.body.dataset.base || "/")
    void fetch(root+"kanban/api/strand/areas?"+new URLSearchParams({note:slug}), {credentials:"same-origin",redirect:"error"})
      .then(r => r.ok ? r.json() : []).then((items:{id:string;title:string;parent:string}[]) => {
        if (!article.isConnected || !items.length || article.querySelector("[data-area-backlinks]")) return
        const nav=document.createElement("nav")
        nav.className="backlinks"
        nav.dataset.areaBacklinks="true"
        const h=document.createElement("h3")
        h.textContent="Linked beads"
        nav.append(h)
        for(const item of items){
          const a=document.createElement("a")
          a.href=root+"?"+new URLSearchParams({tab:"browse",area:item.parent,bead:item.id})
          a.textContent=item.title
          nav.append(a,document.createElement("br"))
        }
        content.after(nav)
      }).catch(()=>{})
  }
  const version = article?.dataset.strandVersion
  if (!article || !content || slug === undefined || !version) return
  const base = document.body.dataset.base || "/"
  const controller = new AbortController()
  const nav = document.createElement("nav")
  nav.className = "backlinks"
  nav.setAttribute("aria-label", "Strand links")
  const undo: Array<() => void> = []
  cleanup = () => {
    controller.abort()
    nav.remove()
    for (const restore of undo) restore()
  }
  void strandLinks(base, { slug, version }, controller.signal).then(page => {
    if (controller.signal.aborted || !content.isConnected || document.getElementById("graph-canvas")?.dataset.slug !== slug) return
    if (article.dataset.strandVersion !== version || page.version !== version) return
    const anchors = Array.from(content.querySelectorAll<HTMLAnchorElement>("a.internal")).filter(a => !a.closest(".transclude"))
    // A changed render can invalidate ordinals. Leave the links list
    // available even when an inline rewrite cannot be proved safe.
    if (anchors.length === page.wikilinks) {
      for (const { position, label, url } of page.inline ?? []) {
        const a = anchors[position]
        if (!a || a.textContent !== label) continue
        const original = a.getAttribute("href")
        if (original !== null && !original.startsWith(mount(base) + "kanban/")) continue
        const classes = a.className
        const href = strandHref(base, url)
        a.setAttribute("href", href)
        a.classList.remove("internal", "broken")
        a.dataset.strandResolved = href
        undo.push(() => {
          if (a.dataset.strandResolved !== href || a.getAttribute("href") !== href) return
          delete a.dataset.strandResolved
          if (original === null) a.removeAttribute("href")
          else a.setAttribute("href", original)
          a.className = classes
        })
      }
    }
    for (const [heading, items] of [["Links", page.forward], ["Backlinks", page.backlinks]] as const) {
      if (!items.length) continue
      const title = document.createElement("h2")
      title.className = "panel-title"
      title.textContent = heading
      const list = document.createElement("ul")
      for (const item of items) {
        const li = document.createElement("li")
        const link = document.createElement("a")
        link.href = strandHref(base, item.url)
        link.textContent = linkLabel(item)
        li.append(link)
        list.append(li)
      }
      nav.append(title, list)
    }
    if (nav.childElementCount) article.append(nav)
  }).catch(() => { /* A missing grant leaves the original note intact. */ })
}
