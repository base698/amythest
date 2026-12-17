// Agent trees are local to Herdr. A terminal address alone can be reused.
// A launcher can identify an extra helper with a strand.controller label
// containing its parent's complete hc:<address>:<created_ms> key.
export function teamModel(links, live, agents, spaces, panes) {
  const byKey = new Map(), tabs = new Map(), owners = new Map(), parents = new Map();
  const visible = new Map(agents.map(a => [a.address, a]));
  for (const t of live) {
    if (t.state !== "live" || !t.created_ms || !visible.has(t.address)) continue;
    byKey.set("hc:" + t.address + ":" + t.created_ms, t);
  }
  for (const s of spaces) for (const tab of s.tabs) tabs.set(tab.id, tab);
  for (const link of links) {
    if (!byKey.has(link.key)) continue;
    const old = owners.get(link.key);
    if (!old) owners.set(link.key, {...link});
    else {
      if (old.parent !== link.parent) old.parent = null;
      old.closed = old.closed && link.closed;
    }
  }
  for (const [key,t] of byKey) {
    const parent = byKey.get(owners.has(key) ? owners.get(key).parent : t.labels?.["strand.controller"]);
    if (!parent || parent === t || visible.get(t.address).pinned) continue;
    parents.set(t.address, parent.address);
  }
  // Refuse ambiguous cyclic relationships instead of dropping all their rows.
  for (const id of [...parents.keys()]) {
    const path = new Set();
    for (let at = id; parents.has(at); at = parents.get(at)) {
      if (path.has(at)) { for (const member of path) parents.delete(member); break; }
      path.add(at);
    }
  }
  const leads = new Set(parents.values());
  // Pinning one of its helpers must not turn a controller into a leaf.
  for (const link of links) {
    const lead = byKey.get(link.parent);
    if (lead) leads.add(lead.address);
  }
  const finished = [];
  for (const [key, link] of owners) {
    const t = byKey.get(key), a = visible.get(t.address), tab = tabs.get(a.tab);
    // Park only quiet dedicated helper tabs after their bead closes. A
    // completed turn may still need attention, so "done" alone isn't enough.
    if (!link.closed || !parents.has(t.address) || leads.has(t.address) ||
        a.status !== "idle" || a.pinned || a.focused || !tab || tab.active ||
        live.some(other => other.parent === t.address && other.state === "live")) continue;
    const cells = panes.filter(p => p.tab === tab.id);
    if (cells.length === 1 && cells[0].terminal === t.address) finished.push({key, tab:tab.id});
  }
  return { parents, leads, finished };
}
