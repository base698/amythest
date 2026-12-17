// Keep layout independent of scale: zoom should change the view, not the graph.
export function graphColumns(width: number) {
  return Math.max(1, Math.floor((width - 20) / 270))
}

export function graphScale(zoom: number, viewport: { width: number; height: number }, graph: { right: number; bottom: number }) {
  if (zoom) return zoom / 100
  if (!viewport.width || !viewport.height || !graph.right || !graph.bottom) return 1
  return Math.min(1, viewport.width / graph.right, viewport.height / graph.bottom)
}

export function gestureZoom(zoom: number, fitScale: number, factor: number) {
  const current = zoom || fitScale * 100
  const next = Math.max(Math.min(5, current), Math.min(400, current * factor))
  if (!zoom && current < 5 && next <= current) return 0 // Tiny Fit is already the widest view.
  // A two-decimal percent rounds sub-percent wheel movements back to the
  // same value (e.g. 0.25% -> 0.2525% -> 0.25%). Round only display labels.
  return Math.round(next * 1_000_000) / 1_000_000
}

export function zoomScroll(scroll: { x: number; y: number }, pointer: { x: number; y: number }, from: number, to: number,
  before = { x: 0, y: 0 }, after = { x: 0, y: 0 }) {
  const ratio = to / from
  return { x: (scroll.x + pointer.x - before.x) * ratio + after.x - pointer.x,
    y: (scroll.y + pointer.y - before.y) * ratio + after.y - pointer.y }
}
