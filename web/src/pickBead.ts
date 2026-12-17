// A modal picker for linking a note to a bead. It only reads Strand. The
// caller decides what to do with the choice. Styles are in pickBead.css.
import { strandHref } from "./strandNotes.ts"

export type PickedBead = { project: string; bead: string; title: string; href: string }
export type PickBeadOptions = {
  base: string // the Notes mount, such as "/notes/"
  initial?: string // first search text
  title?: string // dialog heading
  signal?: AbortSignal // closes the dialog, which resolves to null
}

const columns: Record<string, string> = {
  in_progress: "In progress", verify: "Verify", ready: "Ready", triage: "Triage", backlog: "Backlog", done: "Done",
}
const order = Object.keys(columns)
const names = new Intl.Collator(undefined, { numeric: true })
const limit = 50
const privateRequest = { mode: "same-origin", credentials: "same-origin", cache: "no-store", redirect: "error" } as const

export type Row = { project: string; bead: string; title: string; state: string; done: boolean; rank: number; priority: number }

export function beadHref(base: string, project: string, bead: string) {
  return strandHref(base, "kanban/_strand?" + new URLSearchParams({ project, view: "board", bead }))
}

export function projectRows(project: string, data: unknown): Row[] {
  const view = data as { project?: unknown; nodes?: unknown } | null
  if (view?.project !== project || !Array.isArray(view.nodes)) throw new Error("Unexpected project response")
  return view.nodes.filter(n => typeof n?.id === "string" && n.id).map(n => {
    const rank = order.indexOf(n.column)
    return {
      project, bead: n.id, title: String(n.title || "").replace(/\s+/g, " ").trim() || n.id,
      state: n.archived ? "Archived" : columns[n.column] || "", done: !!n.archived || n.column === "done",
      rank: rank < 0 ? order.length : rank, priority: Number(n.priority) || 0,
    }
  })
}

// Every word must appear in the title or ID. Open beads come first, then an
// exact ID, then a leading match. `hidden` counts the done beads left out.
export function searchBeads(rows: Row[], query: string, includeDone: boolean) {
  const q = query.trim().toLowerCase()
  const words = q.split(/\s+/)
  const found: { row: Row; match: number }[] = []
  let hidden = 0
  for (const row of rows) {
    const id = row.bead.toLowerCase(), title = row.title.toLowerCase()
    if (!words.every(w => id.includes(w) || title.includes(w))) continue
    if (row.done && !includeDone) hidden++
    else found.push({ row, match: id === q ? 0 : id.startsWith(q) || title.startsWith(q) ? 1 : 2 })
  }
  found.sort((a, b) => Number(a.row.done) - Number(b.row.done) || a.match - b.match || a.row.rank - b.row.rank ||
    a.row.priority - b.row.priority || names.compare(a.row.project, b.row.project) || names.compare(a.row.bead, b.row.bead))
  return { found: found.map(f => f.row), hidden }
}

function el<K extends keyof HTMLElementTagNameMap>(tag: K, props: Partial<HTMLElementTagNameMap[K]>, ...children: (Node | string)[]) {
  const node = document.createElement(tag)
  Object.assign(node as object, props)
  node.append(...children)
  return node
}

class SignedOut extends Error {}
let dismiss: (() => void) | undefined

// Resolves to null when the dialog is dismissed, replaced by another picker,
// aborted, or left through browser navigation.
export async function pickBead({ base, initial = "", title = "Link a bead", signal }: PickBeadOptions): Promise<PickedBead | null> {
  const api = strandHref(base, "kanban/api/strand")
  if (signal?.aborted) return null
  dismiss?.()

  return new Promise(resolve => {
    const close = el("button", { type: "button", className: "pick-bead-close", ariaLabel: "Close" }, "×")
    const input = el("input", { type: "text", value: initial, placeholder: "Search by title or ID", autocomplete: "off", spellcheck: false, ariaLabel: "Search beads by title or ID" })
    const project = el("select", { ariaLabel: "Project" }, new Option("All projects", ""))
    const done = el("input", { type: "checkbox" })
    const list = el("ul", { id: "pick-bead-list", ariaLabel: "Beads" })
    const status = el("p", { className: "pick-bead-status" })
    const problem = el("span", {})
    const retry = el("button", { type: "button" }, "Try again")
    const alert = el("div", { className: "pick-bead-error", hidden: true }, problem, retry)
    const dialog = el("dialog", { className: "pick-bead" },
      el("header", {}, el("h2", { id: "pick-bead-title" }, title), close), input,
      el("div", { className: "pick-bead-options" }, project, el("label", {}, done, "Show done")), list, alert, status)
    dialog.setAttribute("aria-labelledby", "pick-bead-title")
    input.setAttribute("role", "combobox")
    input.setAttribute("aria-autocomplete", "list")
    input.setAttribute("aria-controls", list.id)
    list.setAttribute("role", "listbox")
    status.setAttribute("role", "status")
    alert.setAttribute("role", "alert")

    let projects: string[] | undefined
    let queue: string[] = []
    let failed: string[] = []
    let rows: Row[] = []
    let shown: Row[] = []
    let loaded = 0
    let active: Row | undefined
    let error = ""
    let request: AbortController | undefined // set while loading
    let closed = false

    function finish(row?: Row) {
      if (closed) return
      closed = true
      request?.abort()
      signal?.removeEventListener("abort", cancel)
      window.removeEventListener("popstate", cancel)
      dismiss = undefined
      dialog.close() // also returns focus to the element that had it
      dialog.remove()
      resolve(row ? { project: row.project, bead: row.bead, title: row.title, href: beadHref(base, row.project, row.bead) } : null)
    }
    const cancel = () => finish()

    function activate(row?: Row) {
      active = row
      const index = row ? shown.indexOf(row) : -1
      Array.from(list.children).forEach((option, i) => option.setAttribute("aria-selected", String(i === index)))
      if (index < 0) input.removeAttribute("aria-activedescendant")
      else input.setAttribute("aria-activedescendant", list.children[index].id)
      list.children[index]?.scrollIntoView({ block: "nearest" })
    }

    function render() {
      if (closed) return
      const { found, hidden } = searchBeads(project.value ? rows.filter(r => r.project === project.value) : rows, input.value, done.checked)
      shown = found.slice(0, limit)
      list.replaceChildren(...shown.map((row, i) => {
        const option = el("li", { id: "pick-bead-" + i }, el("strong", {}, row.title),
          el("span", {}, [row.project, row.bead, row.state].filter(Boolean).join(" · ")))
        option.setAttribute("role", "option")
        return option
      }))
      list.hidden = !shown.length
      input.setAttribute("aria-expanded", String(!!shown.length))
      // Projects arrive one by one. Keep the highlighted bead so that Enter
      // never picks one that has just moved to the top.
      activate(active && shown.includes(active) ? active : shown[0])

      const count = !projects ? "" : !projects.length ? "No Strand projects are available."
        : found.length > limit ? `Showing ${limit} of ${found.length} beads. Type more to narrow the list.`
        : found.length ? found.length + (found.length === 1 ? " bead." : " beads.")
        : request ? "" : done.checked ? "No beads match." : "No open beads match."
      status.textContent = [request && (projects ? `Loading projects (${loaded} of ${projects.length})…` : "Loading projects…"),
        count, hidden > 0 && `${hidden} done ${hidden === 1 ? "bead is" : "beads are"} hidden.`].filter(Boolean).join(" ")
      problem.textContent = error || (failed.length ? "Could not load " + failed.join(", ") + "." : "")
      alert.hidden = !problem.textContent
      retry.disabled = !!request
    }

    async function load() {
      const current = request = new AbortController()
      async function get(url: string) {
        const response = await fetch(url, { ...privateRequest, signal: current.signal })
        if (response.status === 401 || response.status === 403) throw new SignedOut()
        if (!response.ok) throw new Error("Strand unavailable")
        const data: unknown = await response.json()
        current.signal.throwIfAborted()
        return data
      }
      async function worker() {
        while (queue.length) {
          // A project chosen while others are loading goes next.
          const [name] = queue.splice(Math.max(0, queue.indexOf(project.value)), 1)
          try {
            // Read `rows` after the wait. Other workers add to it meanwhile.
            const data = await get(api + "?" + new URLSearchParams({ project: name }))
            rows = rows.concat(projectRows(name, data))
            loaded++
          } catch (e) {
            if (e instanceof SignedOut || current.signal.aborted) throw e
            failed.push(name)
          }
          render()
        }
      }
      error = ""
      queue = failed
      failed = []
      render()
      try {
        if (!projects) {
          const data = await get(api)
          if (!Array.isArray(data) || !data.every(name => name && typeof name === "string")) throw new Error("Unexpected projects response")
          projects = data
          queue = [...data]
          project.replaceChildren(new Option("All projects", ""), ...data.map(name => new Option(name, name)))
          render()
        }
        await Promise.all([worker(), worker(), worker(), worker()])
      } catch (e) {
        if (closed) return
        // Do not leave private names on screen after the session ends.
        current.abort()
        projects = undefined
        loaded = 0
        rows = []
        queue = []
        failed = []
        project.length = 1
        error = e instanceof SignedOut ? "Sign in again to read Strand." : "Could not load Strand projects."
      }
      request = undefined
      render()
    }

    const search = () => { active = undefined; render() }
    input.addEventListener("input", search)
    project.addEventListener("change", search)
    done.addEventListener("change", render)
    retry.addEventListener("click", () => { input.focus(); void load() })
    close.addEventListener("click", cancel)
    input.addEventListener("keydown", e => {
      if (e.isComposing) return
      const step = e.key === "ArrowDown" ? 1 : e.key === "ArrowUp" ? -1 : 0
      if (!step && e.key !== "Enter") return
      e.preventDefault()
      if (!step) active && finish(active)
      else if (active) activate(shown[Math.min(shown.length - 1, Math.max(0, shown.indexOf(active) + step))])
    })
    list.addEventListener("mousedown", e => e.preventDefault()) // keep focus in the search field
    list.addEventListener("click", e => {
      const option = (e.target as Element).closest("li")
      if (option) finish(shown[Array.from(list.children).indexOf(option)])
    })
    // Only a press that starts on the backdrop closes the dialog, not a text
    // selection that ends there.
    let backdrop = false
    dialog.addEventListener("pointerdown", e => { backdrop = e.target === dialog })
    dialog.addEventListener("click", e => { if (backdrop && e.target === dialog) finish() })
    dialog.addEventListener("keydown", e => e.stopPropagation()) // page shortcuts listen on document
    dialog.addEventListener("close", cancel) // Escape or the back gesture
    signal?.addEventListener("abort", cancel)
    window.addEventListener("popstate", cancel)
    dismiss = cancel

    // Stay outside <body>, which client-side navigation morphs in place.
    document.documentElement.append(dialog)
    dialog.showModal()
    input.focus()
    input.select()
    void load()
  })
}
