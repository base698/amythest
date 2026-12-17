// The pairing comes from amy for an exact machine and workspace ID. Herdr's
// own space has no verified machine ID, so never match it by ID or name.
import { hierarchy } from "./server.js";

export const spaceLabel = s => s.id + " on " + s.machine;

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
