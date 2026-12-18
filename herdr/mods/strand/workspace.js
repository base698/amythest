// The pairing comes from amy for an exact machine and workspace ID. Herdr's
// own space has no verified machine ID, so never match it by ID or name.
import { hierarchy } from "./server.js";

export const spaceLabel = s => s.id + " on " + s.machine;

// Local observations only. A missing timestamp after restart says nothing
// about age. Never settle, move or close a tab on the basis of this hint.
export function workspaceReviews(spaces, now = Date.now()) {
  const week = 7 * 24 * 60 * 60 * 1000;
  return spaces.flatMap(space => {
    const tabs = space.tabs.filter(tab => !tab.settled);
    const stale = tabs.length && !space.active && tabs.every(tab =>
      tab.status === "idle" && tab.changed_at > 0 && now - tab.changed_at >= week);
    if (tabs.length <= 8 && !stale) return [];
    return [space.name + (stale ? " idle for a week" : " has " + tabs.length + " open tabs")];
  });
}

export const samePairing = (a, b) => ["state", "project", "projectId", "graph"].every(k => a?.[k] === b?.[k]) &&
  a?.bead?.id === b?.bead?.id;

export const pairingURL = (base, p) => base + "/_strand?" +
  Object.entries({ project: p.project, view: "graph", scope: p.graph, bead: p.bead.id })
    .map(([k,v]) => k + "=" + encodeURIComponent(v)).join("&");

// Find the level that shows this bead. The project can change after the
// picker answered, so check that the bead is still inside the paired graph.
export function pairingPlace(data, base, p) {
  if (data?.viewer !== "amythest" || data.base !== base || data.project !== p.project || !Array.isArray(data.nodes))
    throw new Error("Amythest changed while opening. Refresh the pairing.");
  const { byID, root } = hierarchy(data, "");
  const bead = byID.get(p.bead.id), seen = new Set();
  let at = bead;
  while (at && at.id !== p.graph && !seen.has(at.id)) {
    seen.add(at.id);
    at = byID.get(at.parent);
  }
  if (at?.id !== p.graph) throw new Error("The bead is no longer in this Strand. Refresh the pairing.");
  const level = data.nodes.some(n => n.parent === bead.id) ? bead.id : byID.has(bead.parent) ? bead.parent : "";
  return { scope: level === root?.id ? "" : level, bead: bead.id, done: bead.column === "done" };
}

// Use only projects present in the signed-in catalog. Areas can share links,
// but each project and its chips should appear just once.
export function browseAreas(data, activity) {
  const remaining = new Set(data.projects || []);
  const groups = [];
  for (const area of data.areas || []) {
    const projects = (area.projects || []).filter(name => remaining.delete(name));
    const items = area.items || [];
    if (!projects.length && !items.length) continue;
    const highlights = items.filter(i => i.pinned || i.placement === "decision" || i.placement === "followup");
    const parked = items.length > 0 && items.every(i => i.placement === "parked" && !i.pinned);
    // An open workspace or a large backlog alone does not make work active.
    const states = projects.map(activity).filter(Boolean);
    const working = states.some(s => s.working);
    const review = states.some(s => s.blocked || s.counts?.review);
    const progress = states.some(s => s.progress || s.counts?.progress);
    const rank = working ? 5 : parked ? 0 : review || items.some(i => i.placement === "decision") ? 4 :
      highlights.some(i => i.pinned) ? 3 : progress ? 2 : highlights.length ? 1 : 0;
    groups.push({name:area.name, projects, items, highlights, rank, parked});
  }
  return { groups:groups.sort((a,b) => b.rank - a.rank), other:[...remaining] };
}

export function areaURL(base, key) {
  return base.slice(0,-7) + "/strand/?tab=browse&item=" + encodeURIComponent(key);
}
