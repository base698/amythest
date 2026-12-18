// Client-side navigation: fetch + DOM-diff via micromorph, so the graph
// simulation, theme, and explorer state survive page changes.
import morph from "micromorph"

let bound = false
let onNavCb: () => void = () => {}

// refreshCurrent re-fetches the current page and morphs it in place —
// used after server-side mutations (e.g. task toggles) so new content
// appears without losing scroll position or client state.
export async function refreshCurrent() {
  await go(new URL(location.href), false, onNavCb, true)
}

export function setupSPA(onNav: () => void) {
  if (bound) return
  bound = true
  onNavCb = onNav

  document.addEventListener("click", (e) => {
    if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    const a = (e.target as Element).closest?.("a") as HTMLAnchorElement | null
    if (!a || !a.href || a.target === "_blank" || a.hasAttribute("download") || a.hasAttribute("data-no-spa")) return
    const url = new URL(a.href)
    if (url.origin !== location.origin) return
    const base = document.body.dataset.base || "/"
    const prefix = base.endsWith("/") ? base : base + "/"
    // Pages with their own app shell (Strand, the canvas editor) need a real
    // page load: morphing only <body> leaves their stylesheets and scripts out.
    if (url.pathname === prefix) return
    if (url.pathname === prefix + "strand" || url.pathname.startsWith(prefix + "strand/")) return
    if (url.pathname.startsWith(prefix + "assets/") || url.pathname.startsWith("/kanban") || url.pathname.startsWith(prefix + "kanban") || url.pathname.startsWith(prefix + "canvas")) return
    if (url.pathname === location.pathname && url.hash) return // in-page anchor
    e.preventDefault()
    void go(url, true, onNav)
  })

  window.addEventListener("popstate", () => {
    void go(new URL(location.href), false, onNav)
  })
}

let navController: AbortController | null = null
let navGeneration = 0

async function go(url: URL, push: boolean, onNav: () => void, keepScroll = false) {
  navController?.abort()
  const controller = new AbortController()
  navController = controller
  const generation = ++navGeneration
  try {
    const res = await fetch(url.pathname + url.search, { signal: controller.signal })
    if (generation !== navGeneration) return
    if (res.redirected) {
      location.href = res.url
      return
    }
    if (!res.ok) {
      location.href = url.href
      return
    }
    const html = await res.text()
    if (generation !== navGeneration) return
    const next = new DOMParser().parseFromString(html, "text/html")
    if (push) history.pushState({}, "", url.href)
    document.title = next.title
    // Morph the body only. Every page shares one base-template head (only
    // the title differs, synced above), and morphing the live head is
    // actively harmful: libraries inject <style> nodes into it at runtime
    // (mermaid does), which shifts the positional diff and re-creates the
    // stylesheet <link>s — a visible unstyled flicker on task toggles.
    // Skipping the document node also leaves the <html> theme/palette
    // attributes untouched, so dark mode and the active theme survive
    // without hand-carrying them onto the fetched document.
    await morph(document.body, next.body)
    if (generation !== navGeneration) return
    if (!keepScroll) {
      if (url.hash) {
        // Not querySelector: heading ids can start with a digit ("2026-plan"),
        // which is an invalid CSS selector.
        document.getElementById(decodeURIComponent(url.hash.slice(1)))?.scrollIntoView()
      } else {
        window.scrollTo(0, 0)
      }
    }
    onNav()
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") return
    if (generation !== navGeneration) return
    location.href = url.href
  }
}
