// Pure model and layout. All identities are scoped to a provider or a Herdr terminal incarnation.
export const W = 232, H = 102, DX = 294, DY = 128;
export const TYPES = {
  all: "All", pr: "PRs", sim: "Simulations", review: "Reviews", media: "Media", doc: "Documents",
};
export const PR = /^https:\/\/(?:github\.com\/[\w.-]+\/[\w.-]+\/pull\/|gitlab\.com\/(?:[\w.-]+\/)+-\/merge_requests\/)\d+$/i;
export const basename = path => path?.split("/").pop() || "";

// Only accept a direct, credential-free link copied from Strand. No network
// request is made here. The browser authenticates when the user opens it.
export function strandArtifactLink(target) {
  if (typeof target !== "string" || target.length > 8192 || !target.startsWith("https://")) return null;
  const match = /^https:\/\/([a-z0-9.-]+)((?:\/[a-z0-9_~-][a-z0-9._~-]*)*\/kanban\/api\/strand\/artifact)\?([^\s#]+)(#[a-z0-9_.:-]+)?$/i.exec(target);
  if (!match || !match[1].split(".").every(part => /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/i.test(part))) return null;
  const fields = new Map();
  for (const param of match[3].split("&")) {
    const pair = /^([a-z]+)=([^=]+)$/.exec(param);
    if (!pair || fields.has(pair[1]) || !["project", "bead", "path", "view", "publication"].includes(pair[1])) return null;
    let value;
    try { value = decodeURIComponent(pair[2].replace(/\+/g, " ")); } catch { return null; }
    if (!value.trim() || /[\\:%?#\p{Cc}]/u.test(value) ||
        value.split("/").some(part => !part || part === "." || part === "..")) return null;
    fields.set(pair[1], value);
  }
  const keys = ["project", "bead", "path"];
  const view = fields.get("view");
  if (!keys.every(k => fields.has(k)) || !["raw", "preview", "goal"].includes(view)) return null;
  // Only a server-designated goal opens interactively. Keep the reviewed
  // publication pinned on both links, including when reattaching a saved URL.
  if (view === "goal" && !/\.html$/i.test(fields.get("path"))) return null;
  if (fields.has("publication")) {
    if (!/^[0-9a-f]{64}$/.test(fields.get("publication"))) return null;
    keys.push("publication");
  }
  const query = keys.map(k => k + "=" + encodeURIComponent(fields.get(k))).join("&");
  const base = "https://" + match[1] + match[2] + "?" + query + "&view=";
  const fragment = match[4] || "";
  return { preview: base + (view === "goal" ? "goal" : "preview") + fragment,
    raw: base + "raw" + fragment, goal: view === "goal", name: basename(fields.get("path")),
    source: match[1] + " · " + fields.get("project") + " / " + fields.get("bead") };
}
// Manual test beads have instructions and dependencies, never a terminal.
export const isTest = n => n?.provider === "Test" && n.id.startsWith("test:") && !n.queued;
export const testBoard = nodes => nodes.length > 0 && nodes.every(isTest);
const clean = s => (s || "").replace(/^[^\p{L}\p{N}~\/]+/u, "").trim();
const UUID = /^[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}$/i;

export function liveSessions(space, panes, terminals, agents) {
  if (!space) return [];
  const tabs = new Map(space.tabs.map(tab => [tab.id, tab]));
  const visible = new Map(panes.filter(p => p.terminal && tabs.has(p.tab)).map(p => [p.terminal, p]));
  const mine = new Map(agents.filter(a => a.space === space.id).map(a => [a.address, a]));
  const live = new Map(terminals.filter(t => t.state === "live").map(t => [t.address, t]));
  const included = new Set([...visible.keys(), ...mine.keys()]);
  for (const t of live.values()) {
    const visited = new Set();
    let p = t;
    while (p && !visited.has(p.address) && !included.has(p.address)) {
      visited.add(p.address);
      p = live.get(p.parent);
    }
    if (p && included.has(p.address)) included.add(t.address);
  }
  return [...included].map(address => {
    const t = live.get(address) || {}, p = visible.get(address), a = mine.get(address);
    const tab = tabs.get(p?.tab || a?.tab);
    return describeTerminal(space, tab, address, t, p, a);
  });
}

function describeTerminal(space, tab, address, t, p, a) {
  const program = a?.program || p?.program || t.program;
  const name = a?.app || p?.app || t.report?.app || program?.key || "";
  const provider = name.includes("codex") ? "Codex" : name.includes("claude") ? "Claude" : program?.name || "Terminal";
  const argv = t.foreground?.argv || t.argv || [];
  const flag = argv.findIndex(x => ["resume", "--resume", "-r", "--session-id"].includes(x));
  const ref = t.report?.session_id || t.report?.sessionId || (flag >= 0 && argv[flag + 1]);
  const title = clean(a?.title || p?.title || t.title);
  return {
    id: "hc:" + address + ":" + (t.created_ms || p?.pane || ""), address, pane: p?.pane,
    session: UUID.test(ref) ? provider.toLowerCase() + ":" + ref : null,
    parentAddress: t.parent, provider, status: a?.status || p?.status || t.status || "idle",
    cwd: p?.cwd || t.foreground?.cwd || t.cwd || space.folder, branch: p?.branch || "",
    title: p?.name || (tab?.named && tab.name) || t.name || title || provider + " · " + address,
    liveTitle: title.split(" | ")[0], time: t.created_ms || 0, tab: tab?.name,
  };
}

export function wouldCycle(edges, from, to) {
  const stack = [to], visited = new Set();
  while (stack.length) {
    const id = stack.pop();
    if (id === from) return true;
    if (visited.has(id)) continue;
    visited.add(id);
    for (const e of edges) if (e.from === id) stack.push(e.to);
  }
  return false;
}

export function combine(history, live, edits) {
  const sessions = new Map(history.sessions.map(s => [s.id, { ...s }]));
  const addresses = new Map(), aliases = new Map();
  for (const t of live) {
    // No guessing from recency alone. A new CLI often exposes only a title.
    const candidates = t.session ? [sessions.get(t.session)].filter(Boolean) :
      history.sessions.filter(s => s.provider === t.provider && t.liveTitle && s.title === t.liveTitle &&
        (s.cwd === t.cwd || t.title.endsWith(" | " + basename(s.cwd))));
    let s = candidates.length === 1 ? sessions.get(candidates[0].id) : null;
    if (s && !s.address) {
      Object.assign(s, { address: t.address, pane: t.pane, status: t.status, tab: t.tab });
    } else {
      s = { ...t };
      sessions.set(s.id, s);
    }
    s.terminalKey = t.id;
    aliases.set(t.id, s.id);
    addresses.set(t.address, s.id);
  }
  const resolve = id => aliases.get(id) || id;
  for (const m of [...(edits.members || []), ...(edits.priorControllers || []), ...(edits.controller ? [edits.controller] : [])]) {
    if (!sessions.has(resolve(m.id))) sessions.set(m.id, { ...m, unavailable: !m.queued });
  }
  const edges = [];
  function add(from, to, manual) {
    if (!sessions.has(from) || !sessions.has(to) || edges.some(e => e.from === from && e.to === to)) return;
    if (!wouldCycle(edges, from, to)) edges.push({ from, to, manual });
  }
  for (const s of sessions.values()) if (s.parent) add(s.parent, s.id, false);
  for (const t of live) if (t.parentAddress) add(addresses.get(t.parentAddress), addresses.get(t.address), false);
  for (const [from, to] of edits.links) add(resolve(from), resolve(to), true);

  const outputs = new Map(history.artifacts.map(a => [a.target, { ...a, owners: [...a.owners], attached: [] }]));
  for (const entry of [...(edits.outputs || []), ...edits.files]) {
    const owner = resolve(entry.owner);
    if (!sessions.has(owner)) continue;
    const a = outputs.get(entry.target) || { ...entry, owners: [], attached: [] };
    if (!a.owners.includes(owner)) a.owners.push(owner);
    if (edits.files.includes(entry)) a.attached.push(owner);
    outputs.set(a.target, a);
  }
  const priority = a => a.attached.length ? 0 : a.kind === "pr" ? 1 : a.kind === "review" ? 2 : 3;
  const artifacts = [...outputs.values()].sort((a, b) => priority(a) - priority(b) ||
    (b.modified || b.time) - (a.modified || a.time));
  return { sessions, edges, artifacts, resolve };
}

export function filter(model, query, filterKind, owner, hits = new Map()) {
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const kinds = terms.filter(t => /^is:(pr|sim|review|media|doc)$/.test(t)).map(t => t.slice(3));
  const words = terms.filter(t => !kinds.includes(t.slice(3)) || !t.startsWith("is:"));
  const checks = str => words.every(w => str.includes(w));
  const search = new Map([...model.sessions.values()].map(s => [s.id,
    [s.title, s.branch, s.provider, s.cwd, s.nickname, s.status, s.id, s.address, s.tab, s.bead, s.beadStatus, isTest(s) ? s.prompt : ""].join(" ").toLowerCase()]));
  const match = (a, k) => k === "all" || a.kind === k || (k === "sim" && a.sim);
  const counts = Object.fromEntries(Object.keys(TYPES).map(k => [k, 0]));
  const results = [], direct = new Set(), byOwner = new Map();
  for (const a of model.artifacts) {
    if (owner && !a.owners.includes(owner)) continue;
    if (kinds.length && !kinds.some(k => match(a, k))) continue;
    const text = (a.title + " " + a.target + " " + TYPES[a.kind]).toLowerCase();
    const hit = hits.get(a.target);
    if (!a.owners.some(id => words.every(w => (text + " " + search.get(id)).includes(w) || hit?.words.includes(w)))) continue;
    for (const k of Object.keys(counts)) if (match(a, k)) counts[k]++;
    if (!match(a, filterKind)) continue;
    results.push(hit?.snippet ? { ...a, snippet: hit.snippet } : a);
    for (const id of a.owners) {
      if (owner && id !== owner) continue;
      direct.add(id);
      if (!byOwner.has(id)) byOwner.set(id, []);
      byOwner.get(id).push(a);
    }
  }
  if (filterKind === "all" && !kinds.length) {
    for (const [id, text] of search) if (checks(text) && (!owner || owner === id)) direct.add(id);
  }
  // Keep ancestors visible so a matching helper never loses its origin.
  const keep = new Set(direct);
  for (const id of keep) for (const e of model.edges) if (e.to === id) keep.add(e.from);
  const nodes = [...model.sessions.values()].filter(s => keep.has(s.id)).map(s => ({
    ...s, context: !direct.has(s.id), outputs: byOwner.get(s.id) || [],
  }));
  return { nodes, results, direct, counts, edges: model.edges.filter(e => keep.has(e.from) && keep.has(e.to)) };
}

// Rank each connected component independently. All dependencies go left to right,
// even for a join with multiple parents. Group output leaves by their source set.
export function layout({ nodes, edges, results }) {
  const byId = new Map(nodes.map(n => [n.id, n]));
  const parents = new Map(nodes.map(n => [n.id, []])), children = new Map(nodes.map(n => [n.id, []]));
  for (const { from, to } of edges) {
    parents.get(to).push(from);
    children.get(from).push(to);
  }
  const placed = new Map(), wires = [], unseen = new Set(byId.keys());
  const recent = (a, b) => Number(!!b.address) - Number(!!a.address) || b.time - a.time;
  let top = 0, width = 0;
  for (const first of [...nodes].sort(recent)) {
    if (!unseen.has(first.id)) continue;
    const group = new Set([first.id]);
    for (const id of group) {
      unseen.delete(id);
      for (const other of [...parents.get(id), ...children.get(id)]) group.add(other);
    }
    const rows = [...group].map(id => byId.get(id)).sort(recent);
    const rank = new Map(), columns = [];
    const queue = rows.filter(n => !parents.get(n.id).length);
    for (const n of queue) {
      const col = Math.max(0, ...parents.get(n.id).map(p => rank.get(p) + 1));
      rank.set(n.id, col);
      (columns[col] ||= []).push(n);
      for (const id of children.get(n.id)) {
        if (parents.get(id).every(p => rank.has(p))) queue.push(byId.get(id));
      }
    }
    const groups = new Map();
    for (const a of results) {
      const sources = a.owners.filter(id => group.has(id)).sort();
      if (!sources.length) continue;
      const key = JSON.stringify(sources);
      if (!groups.has(key)) groups.set(key, { id: "out:" + key, sources, items: [] });
      groups.get(key).items.push(a);
    }
    if (groups.size) columns.push([...groups.values()]);
    const height = Math.max(...columns.map(c => c.length)) * DY - (DY - H);
    columns.forEach((column, i) => {
      const weight = n => {
        const from = n.sources || parents.get(n.id);
        return from.reduce((sum, id) => sum + placed.get(id).y, 0) / (from.length || 1);
      };
      // Give a nested graph the first slot among the controller's branches.
      column.sort((a, b) => (isTest(a) && isTest(b) ? a.title.localeCompare(b.title) : 0) ||
        weight(a) - weight(b) || Number(!!b.workgraph) - Number(!!a.workgraph));
      const y = top + (height - (column.length - 1) * DY - H) / 2;
      column.forEach((n, j) => {
        placed.set(n.id, { ...n, x: i * DX, y: y + j * DY });
        if (n.sources) for (const from of n.sources) wires.push({ from, to: n.id, output: true });
      });
    });
    width = Math.max(width, (columns.length - 1) * DX + W);
    top += height + 58;
  }
  return { placed, wires: [...edges, ...wires], width, height: Math.max(0, top - 58) };
}

// Navigation spans workspaces on one machine. Keep this lookup out of the
// graph catalog so another workspace's sessions never become graph members.
export function sessionPanes(home, spaces, panes, terminals, agents) {
  if (!home) return [];
  const tabs = new Map();
  for (const s of spaces) if ((s.machine || null) === (home.machine || null)) {
    for (const tab of s.tabs) tabs.set(tab.id, { space: s, tab });
  }
  const live = new Map(terminals.filter(t => t.state === "live").map(t => [t.address, t]));
  const reports = new Map(agents.map(a => [a.address, a]));
  const locations = [];
  for (const p of panes) {
    const target = tabs.get(p.tab), t = live.get(p.terminal);
    if (!target || !t) continue;
    const { space, tab } = target;
    const session = describeTerminal(space, tab, p.terminal, t, p, reports.get(p.terminal));
    locations.push({ ...session, space });
  }
  return locations;
}

export function locateSession(n, home, locations) {
  if (!n || isTest(n) || n.queued) return n;
  const key = n.terminalKey || n.id;
  const same = locations.filter(t => t.provider === n.provider);
  const bound = same.find(t => t.id === key && (!t.session || t.session === n.id || n.id === key));
  const matches = same.filter(t => t.session === n.id);
  const hit = bound || matches.find(t => t.space.id === home && t.pane === n.pane) ||
    (matches.length === 1 && matches[0]);
  if (hit) return { ...n, address: hit.address, pane: hit.pane, status: hit.status,
    jumpSpace: hit.space.id === home ? null : hit.space.name, jumpProblem: null };
  // A bare CLI can lack a session ID. A title is a hint, never proof.
  const possible = matches.length ? matches : same.filter(t => !t.session && t.space.id !== home &&
    t.liveTitle && t.liveTitle === n.title && t.cwd === n.cwd);
  if (possible.length) {
    const names = [...new Set(possible.map(t => t.space.name))].join(", ");
    return { ...n, jumpProblem: "Check for an existing session in " + names + " before resuming." };
  }
  if (n.pane) return { ...n, jumpProblem: "The session moved or closed. Refresh the Strand." };
  return n;
}

// A bead can outlive an agent turn. Use the same exact pane match as
// Jump to chat, and require a current report from the Agents list.
export function linkedSessions(members, spaces, locations, reports) {
  const sessions = new Map();
  for (const m of members) {
    const home = spaces.find(s => s.id === m.space);
    if (!home) continue;
    const hit = locateSession(m, home.id, locations(home));
    const report = hit.address && reports.get(hit.address);
    if (!report || hit.jumpProblem) continue;
    if (sessions.get(m.bead)?.status !== "working")
      sessions.set(m.bead, {provider:m.provider, status:report.status});
  }
  return sessions;
}

export function jumpLabel(n) {
  if (n.jumpProblem) return "Check session";
  if (n.jumpSpace) return "Jump to " + n.jumpSpace;
  if (n.address) return "Jump to session";
  return n.helper || n.missing ? "Read replies" : "Open session";
}

export function openAction(n, space) {
  if (isTest(n) || n.jumpProblem) return null;
  if (n.pane) return ["pane.focus", { pane: n.pane }];
  if (n.address) return ["terminal.peek", { terminal: n.address }];
  if (n.helper || n.missing || n.unavailable) return null;
  const [provider, id] = n.id.split(":");
  if (!UUID.test(id) || !["codex", "claude"].includes(provider)) return null;
  const argv = provider === "codex" ? ["codex", "resume", id, "-C", n.cwd] : ["claude", "--resume", id];
  return ["tab.new", { space, folder: n.cwd, name: n.title.slice(0, 50), argv }];
}

// A workgraph is an explicit selection. Its library entry remains usable while
// history is loading, and after a terminal or an entire space has gone away.
export function member(s) {
  const { id, title, cwd, provider, time, terminalKey, helper, parent } = s;
  const result = { id, title, cwd, provider, time, terminalKey, helper, parent };
  for (const k of ["bead", "beadStatus", "queued", "delivered", "prompt", "problem", "review", "tabTitle"]) {
    if (s[k] !== undefined) result[k] = s[k];
  }
  return result;
}

export function statusOf(nodes) {
  const counts = { working: 0, blocked: 0 };
  let queued = 0, total = 0, tests = 0, complete = 0;
  for (const n of nodes) {
    total++;
    if (isTest(n)) {
      tests++;
      if (n.beadStatus === "closed") complete++;
    }
    if (n.address && n.status in counts) counts[n.status]++;
    if (n.problem) counts.blocked++;
    else if (n.queued) queued++;
  }
  if (tests && tests === total) return { ...counts, label: complete + " of " + tests + " done" };
  return { ...counts, label: counts.working ? "Working" : counts.blocked ? "Needs you" : queued ? "Queued" : "Idle" };
}

// Provider "done" is a turn ending. Only a closed bead is completed work.
export function beadActivity(n) {
  if (n.beadStatus === "closed") return ["done", "Bead closed"];
  if (n.problem) return ["review", "Check inputs · " + n.problem];
  if (n.address && n.status === "blocked") return ["review", "Session needs input"];
  if (n.address && n.status === "working") return ["working", "Session running"];
  if (n.beadStatus === "verify" || n.beadStatus === "review") return ["review", "Ready for review"];
  if (n.beadStatus === "blocked") return ["review", "Blocked · check dependencies"];
  if (n.queued) return ["queued", n.waiting ? "Waiting on " + n.waiting : "Queued to start"];
  if (!isTest(n) && n.bead && n.status === "done") return ["review", "Turn finished · bead open"];
  if (!isTest(n) && n.beadStatus === "in_progress" && n.terminalKey)
    return ["review", n.address ? "Session idle · check result" : "Session unavailable · check progress"];
  if (n.waiting) return ["waiting", "Waiting on " + n.waiting];
  return ["open", n.beadStatus === "in_progress" ? "In progress" : "Open"];
}

// Keep each handoff together even when it requires multiple milestones.
function waitingOn(parents, handoffs) {
  const pending = parents.filter(n => n && n.beadStatus !== "closed").map(n => n.title || n.bead || n.id);
  for (const f of handoffs) {
    if (f.ready) continue;
    pending.push(f.pendingTitles?.length ? f.pendingTitles.join(", ") :
      f.reason === "Controller approval" ? f.label + " approval" : f.label || f.reason || "Handoff");
  }
  return pending;
}

// Traverse containment only. Cache the direct sessions for one render, and
// use stable bead IDs so a terminal shared by two tasks cannot merge them.
export function branchActivity(graphs, sessionsFor) {
  const children = new Map(), direct = new Map(), approvals = new Set();
  for (const g of graphs) {
    if (!children.has(g.parentId)) children.set(g.parentId, []);
    children.get(g.parentId).push(g);
    for (const [i, f] of (g.flows || []).entries()) {
      if ((f.gate || "approval") === "approval" && f.from.startsWith("workgraph:") &&
          g._flowStates?.[i]?.ready === false) approvals.add(f.from.slice(10));
    }
  }
  return root => {
    const visited = new Set(), seen = new Set(), pending = [{ g: root, trail: [] }];
    const buckets = { working: [], review: [], done: [], queued: [], waiting: [], open: [], outstanding: [] };
    let offline = false, total = 0;
    for (const { g, trail } of pending) {
      if (visited.has(g.id)) continue;
      visited.add(g.id);
      const path = [...trail, g.name];
      for (const child of children.get(g.id) || []) pending.push({ g: child, trail: path });
      if (!direct.has(g.id)) {
        const rows = sessionsFor(g);
        direct.set(g.id, rows ? [...rows] : null);
      }
      const rows = direct.get(g.id);
      if (!rows) offline = true;
      for (const row of rows || g.members || []) {
        // Manual checklists and offline branches have no live projection.
        const pending = row.waitingOn ?? waitingOn((g.links || []).filter(([, to]) => to === row.id)
          .map(([from]) => g.members.find(m => m.id === from)), g._incoming?.[row.id] || []);
        const n = pending.length ? { ...row, waiting: pending.length } : row;
        const key = n.bead || n.terminalKey || n.id;
        if (seen.has(key)) continue;
        seen.add(key);
        total++;
        const [kind, reason] = beadActivity(n);
        const title = n.title || n.bead || n.id;
        buckets[kind].push({ graph: g.id, path, id: n.id, bead: n.bead, provider: n.provider, title, reason, key, kind, pending,
          urgent: !!n.problem || n.status === "blocked" || n.beadStatus === "blocked" });
      }
      if (approvals.has(g.id) && !g._approved && g.controller &&
          !Object.values(g._incoming || {}).some(rows => rows.some(f => !f.ready))) {
        buckets.review.push({ graph: g.id, path, key: "approval-" + g.id, approval: true,
          title: "Review handoff", reason: "Controller approval pending" });
      }
    }
    // Put interruptions and launch errors before ordinary completed turns.
    const rank = item => item.urgent ? 0 : item.approval ? 1 : 2;
    buckets.review.sort((a, b) => rank(a) - rank(b));
    // An approval is an action on a graph, never an extra unfinished bead.
    buckets.outstanding = [...buckets.review.filter(item => !item.approval), ...buckets.working,
      ...buckets.open, ...buckets.queued, ...buckets.waiting];
    const working = buckets.working.length, blocked = buckets.review.length, done = buckets.done.length;
    const label = blocked ? "Needs review" : working ? "Working" : buckets.queued.length ? "Queued" :
      offline ? "Offline" : done && done === total ? "Done" : done ? done + "/" + total + " done" :
      buckets.open.length ? "Open" : buckets.waiting.length ? "Waiting" : "Idle";
    return { label, working, blocked, done, total, buckets, offline };
  };
}

export function descendants(edges, id) {
  const result = new Set([id]);
  for (const from of result) for (const e of edges) if (e.from === from && !e.manual) result.add(e.to);
  return result;
}

export function project(graph, catalog, locations = null) {
  const sessions = new Map(), aliases = new Map();
  for (const m of graph.members) {
    if (isTest(m)) {
      sessions.set(m.id, { ...m, unavailable: false });
      aliases.set(m.id, m.id);
      continue;
    }
    const id = catalog.resolve(m.id);
    const saved = catalog.sessions.get(id);
    const active = m.terminalKey && catalog.sessions.get(catalog.resolve(m.terminalKey));
    // An address can host a different conversation later. Do not substitute
    // another known conversation for a previously saved provider ID.
    const liveMatch = active?.address && (!active.session || active.session === m.id) &&
      (m.id.startsWith("hc:") || active.id.startsWith("hc:")) ? active : null;
    const n = saved?.address ? saved : liveMatch || (saved?.unavailable ? null : saved);
    const node = n ? { ...m, ...n, terminalKey: n.terminalKey || m.terminalKey } : { ...m, unavailable: !m.queued };
    if (n && !m.id.startsWith("hc:") && n.id.startsWith("hc:")) {
      node.id = m.id;
      node.title = m.title;
      node.cwd = m.cwd;
      aliases.set(n.id, m.id);
    }
    // Keep the bead label stable while the provider updates its tab title.
    if (m.bead && m.title) node.title = m.title;
    sessions.set(node.id, locations ? locateSession(node, graph.space, locations) : node);
    aliases.set(m.id, node.id);
  }
  const resolve = id => aliases.get(id) || catalog.resolve(id);
  const edges = catalog.edges.filter(e => !e.manual && sessions.has(e.from) && sessions.has(e.to));
  for (const [a, b, targets = null] of graph.links) {
    const from = resolve(a), to = resolve(b);
    const existing = edges.find(e => e.from === from && e.to === to);
    if (existing) Object.assign(existing, { manual: true, targets });
    else if (sessions.has(from) && sessions.has(to) && !wouldCycle(edges, from, to))
      edges.push({ from, to, manual: true, targets });
  }
  const rootIds = new Set((graph.priorControllers || []).map(m => resolve(m.id)));
  if (graph.controller) rootIds.add(resolve(graph.controller.id));
  // A controller can belong to another graph. Only its explicit local
  // attachments belong to a checklist that it oversees from outside.
  const artifacts = catalog.artifacts.map(a => ({ ...a, owners: a.owners.filter(id => sessions.has(id) ||
    (rootIds.has(id) && a.attached.includes(id))) }))
    .filter(a => a.owners.length);
  for (const n of sessions.values()) {
    n.parents = edges.filter(e => e.to === n.id);
    const incoming = n.parents.filter(e => e.manual);
    n.handoffs = graph._incoming?.[n.id] || graph._incoming?.[graph.members.find(m => resolve(m.id) === n.id)?.id] || [];
    n.waitingOn = waitingOn(incoming.map(e => sessions.get(e.from)), n.handoffs);
    n.waiting = n.waitingOn.length;
    const local = artifacts.filter(a => incoming.some(e =>
      a.owners.includes(e.from) && (e.targets === null || e.targets.includes(a.target))));
    const shared = n.handoffs.filter(f => f.ready).flatMap(f => f.items);
    n.inputs = n.delivered || [...new Map([...local, ...shared].map(a => [a.target, a])).values()];
  }
  return { sessions, artifacts, edges, resolve };
}

export function snapshot(graph, model) {
  const prior = (graph.priorControllers || []).map(m => ({ ...m, id: model.resolve(m.id) }));
  return { ...graph, members: [...model.sessions.values()].map(member),
    links: model.edges.filter(e => e.manual).map(e => [e.from, e.to, e.targets]),
    outputs: (graph.outputs || []).map(f => ({ ...f, owner: model.resolve(f.owner) })).filter(f => model.sessions.has(f.owner)),
    files: graph.files.map(f => ({ ...f, owner: model.resolve(f.owner) }))
      .filter(f => model.sessions.has(f.owner) || f.owner === model.resolve(graph.controller?.id) || prior.some(m => m.id === f.owner)),
    flows: (graph.flows || []).map(f => ({ ...f, from: model.resolve(f.from), to: model.resolve(f.to) })),
    priorControllers: prior,
    controller: graph.controller ? { ...graph.controller, id: model.resolve(graph.controller.id) } : undefined,
    count: model.artifacts.length };
}

// A newly launched terminal has no provider session ID yet. Use its incarnation,
// then migrate to the recorded provider ID when that conversation becomes known.
export async function startSession(hc, space, provider, cwd) {
  if (!["Codex", "Claude"].includes(provider)) throw new Error("Choose Codex or Claude.");
  const args = ["run", "--bg", "--json", "--no-parent", "--label", "herdr.space=" + space.id.split("/").pop()];
  if (space.machine) args.push("--on", space.machine);
  if (cwd) args.push("--cwd", cwd);
  const result = await hc([...args, "--", provider.toLowerCase()]);
  if (result.code) throw new Error(result.stderr || "Herdr could not start the session.");
  const { address } = JSON.parse(result.stdout);
  if (!address) throw new Error("Missing new terminal address.");
  const details = await hc(["get", address, "--json"]);
  if (details.code) throw new Error("The new terminal exited before it could be added.");
  const terminal = JSON.parse(details.stdout);
  if (terminal.state !== "live" || !terminal.created_ms) throw new Error("Check the new tab. The agent did not start.");
  const id = "hc:" + address + ":" + terminal.created_ms;
  return { address, node: { id, terminalKey: id, title: provider + " · " + address,
    cwd, provider, time: terminal.created_ms } };
}

// Trace upstream from every sink. A prerequisite shared with an unfolded path
// stays visible, even when a second consumer is collapsed.
export function fold(view, folded) {
  if (!folded.size) return view;
  const sources = new Set(view.edges.map(e => e.from));
  const keep = new Set(view.nodes.filter(n => !sources.has(n.id)).map(n => n.id));
  for (const to of keep) if (!folded.has(to)) {
    for (const e of view.edges) if (e.to === to) keep.add(e.from);
  }
  return { ...view, nodes: view.nodes.filter(n => keep.has(n.id)),
    edges: view.edges.filter(e => keep.has(e.from) && keep.has(e.to) && !folded.has(e.to)),
    results: view.results.filter(a => a.owners.some(id => keep.has(id))) };
}

export function connect(graph, target, choices) {
  const links = graph.links.filter(([, to]) => to !== target);
  for (const [id, rule] of choices) links.push([id, target, rule === null ? null : [...rule]]);
  return { ...graph, links };
}

// A controller may oversee a checklist without becoming one of its tests.
export const canControl = n => n && !n.helper && !isTest(n) && !n.queued;
export function controllingSession(g, catalog, model) {
  const root = g.controller;
  if (!root) return [...model.sessions.values()].find(canControl);
  const saved = model.sessions.get(model.resolve(root.id)) || (root.bead &&
    [...model.sessions.values()].find(s => s.bead === root.bead));
  if (saved) return saved;
  const external = project({ members: [root], links: [], files: [] }, catalog);
  return { ...external.sessions.values().next().value, external: true, bead: undefined, beadStatus: undefined };
}

export function ancestors(graphs, g) {
  const path = [], seen = new Set([g.id]);
  for (let id = g.parentId; id && !seen.has(id);) {
    const parent = graphs.find(p => p.id === id);
    if (!parent) break;
    path.push(parent);
    seen.add(id);
    id = parent.parentId;
  }
  return path;
}

export function hierarchy(graphs, parentId = null, depth = 0, seen = new Set()) {
  const rows = [];
  for (const g of graphs) {
    if ((g.parentId || null) !== parentId || seen.has(g.id)) continue;
    seen.add(g.id);
    rows.push({ graph: g, depth }, ...hierarchy(graphs, g.id, depth + 1, seen));
  }
  return rows;
}

// Add navigation cards only to the drawing. They are never sessions, inputs,
// blockers, or output groups, and cannot make a folded prerequisite reappear.
export function withStrands(view, cards, resolve, query, flows = [], states = []) {
  const terms = query.toLowerCase().split(/\s+/).filter(Boolean);
  const matches = cards.filter(n => {
    const text = ["strand", n.title, n.workgraph.controller?.title, n.workgraph.id].join(" ").toLowerCase();
    return terms.every(term => text.includes(term));
  });
  if (!matches.length) return view;
  const visible = new Set(view.nodes.map(n => n.id));
  for (const n of matches) visible.add(n.id);
  const edges = [...view.edges];
  for (const [i, f] of flows.entries()) {
    const from = resolve(f.from), to = resolve(f.to);
    if (!visible.has(from) || !visible.has(to) || wouldCycle(edges, from, to)) continue;
    const prior = edges.find(e => e.from === from && e.to === to);
    if (prior) prior.ready &&= !!states[i]?.ready;
    else edges.push({from, to, handoff:true, ready:!!states[i]?.ready});
  }
  for (const n of matches) {
    const root = n.workgraph.controller;
    if (!root) continue;
    const from = resolve(root.id);
    if (visible.has(from) && !edges.some(e => e.from === from && e.to === n.id) && !wouldCycle(edges, from, n.id))
      edges.push({ from, to: n.id, containment: true });
  }
  return { ...view, nodes: [...view.nodes, ...matches], edges };
}

// A large number of distinct owner sets can make the output column several
// screens high. In that case default to the session DAG and the full sidebar.
export function boardScene(view, preference, tests, size) {
  const expanded = preference ?? !tests;
  const full = expanded ? layout(view) : null;
  const tooTall = full && full.height > Math.max(530, size.height * 1.28);
  if (full && (preference || !tooTall)) return { scene: full, showOutputs: true };
  return { scene: layout({ ...view, results: [] }), showOutputs: false };
}

export function gateReady(g, rule) {
  if (rule.gate === "complete") return g.members.length > 0 && g.members.every(m => m.beadStatus === "closed");
  if (rule.gate === "milestone") return rule.beads.length > 0 && rule.beads.every(b =>
    g.members.some(m => m.bead === b && m.beadStatus === "closed"));
  return !!g._approved;
}

export function wireInputs(g, key, choices, gates, entry) {
  const child = key.startsWith("workgraph:");
  const direct = new Map();
  const flows = (g.flows || []).filter(f => f.to !== key || (f.entry || null) !== (entry || null));
  for (const [from, targets] of choices) {
    if (!child && !from.startsWith("workgraph:")) direct.set(from, targets);
    else flows.push({ from, to:key, entry:entry || null, targets: targets === null ? null : [...targets],
      ...(gates.get(from) || {gate:"approval", beads:[]}) });
  }
  return { ...(child ? g : connect(g, key, direct)), flows };
}
