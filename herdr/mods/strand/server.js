import { atLevel, restrictedParent, statusText } from "./levels.js";
// A server view has no local terminal identities, file targets or operations.
// Feed only display fields into the shared renderer. Build every browser link
// from the configured base, never from a URL in the project or its outputs.
import { boardScene, basename, W, H, DX, DY } from "./graph.js";

const enc = encodeURIComponent;
const states = { ready: "Ready", in_progress: "In progress", done: "Done", verify: "Verify", triage: "Triage", backlog: "Backlog" };

export function hierarchy(data, scope) {
  const all = data.nodes || [], byID = new Map(all.map(n => [n.id, n]));
  const roots = all.filter(n => !byID.has(n.parent));
  const root = roots.length === 1 && roots[0].type === "epic" ? roots[0] : null;
  const parent = byID.get(scope) || root;
  return {all, byID, roots, root, parent};
}

function taskKind(n) {
  if (n.column === "done") return "done";
  if (n.request?.state==="pending" || n.column === "verify" || n.waiting?.some(w => w.kind === "review")) return "review";
  if (n.blocked) return "waiting";
  return n.column === "in_progress" ? "progress" : "open";
}

const reasons = { approval: "Approval unconfirmed", prerequisite: "Prerequisite", ancestor: "Parent",
  handoff: "Handoff", cycle: "Handoff cycle", unresolved: "Unresolved handoff", review: "Review pending" };

// Count tasks once along containment, independent of which cards are visible
// and how many handoffs cross the branch. No live session state is inferred.
export function serverActivity(data, scope = "") {
  const {all, byID, root, parent} = hierarchy(data, scope);
  const buckets = {progress: [], working: [], review: [], done: [], queued: [], waiting: [], open: []};
  const title = parent?.title || data.project;
  const seen = new Set();
  for (const n of all) {
    if (n.type === "epic" || n.type === "gate" || seen.has(n.id)) continue;
    const path = [], trail = new Set([n.id]);
    let ancestor = byID.get(n.parent);
    while (ancestor && ancestor !== parent && !trail.has(ancestor.id)) {
      trail.add(ancestor.id);
      path.unshift(ancestor.title || ancestor.id);
      ancestor = byID.get(ancestor.parent);
    }
    if (parent && ancestor !== parent) continue;
    seen.add(n.id);
    const kind = taskKind(n);
    const pending = (n.waiting || []).map(w => [reasons[w.kind] || "Waiting", byID.get(w.bead)?.title].filter(Boolean).join(" · "));
    const reason = { progress: "In progress", review: "Needs review", done: "Done",
      waiting: pending[0] || "Waiting", open: states[n.column] || "Open" }[kind];
    buckets[kind].push({id:n.id, key:n.id, path:[title, ...path], title:n.title || n.id, provider:n.provider,
      scope: n.parent === root?.id ? "" : n.parent || "", reason, kind, pending});
  }
  const outstanding = [...buckets.review, ...buckets.progress, ...buckets.open, ...buckets.waiting];
  return { buckets: {...buckets, outstanding}, progress:buckets.progress.length, working:0, blocked:buckets.review.length,
    total:seen.size, done:buckets.done.length };
}

// Live activity overlaps bead status. Keep totals and the offline cache
// independent of whether any linked pane is currently working.
export function withSessions(activity, sessions) {
  if (!sessions || !activity || activity.cached) return activity;
  const working = [];
  for (const item of activity.buckets.outstanding) {
    const live = sessions.get(item.id);
    if (live?.status === "working") working.push({...item, kind:"working", reason:"Session running", provider:live.provider});
  }
  return {...activity, sessions, working:working.length, buckets:{...activity.buckets, working}};
}

// Last known chip counts. Storage holds only amy's opaque project keys and
// four numbers each, never a project name, title, account or session.
const COUNTS = "strand:counts", kinds = ["review", "progress", "outstanding", "done"];
const validKey = key => typeof key === "string" && /^[0-9a-f]{32}$/.test(key);
const validCounts = v => Array.isArray(v) && v.length === kinds.length && v.every(n => Number.isSafeInteger(n) && n >= 0);

export function countCache(storage) {
  // Read before each write, since another Strand window shares the storage.
  function read() {
    try {
      return new Map(Object.entries(JSON.parse(storage.getItem(COUNTS) || "{}") || {})
        .filter(([key, v]) => validKey(key) && validCounts(v)));
    } catch { return new Map(); }
  }
  function write(entries) {
    try { storage.setItem(COUNTS, JSON.stringify(Object.fromEntries(entries))); } catch { /* Caching is optional. */ }
  }
  return {
    // Call only with a list the server just returned. Entries outside it
    // belong to a removed project or another source, so discard them.
    open(list) {
      const found = new Map(), kept = new Map(), entries = read();
      if (!list.keys) return found;
      for (const name of list.projects || []) {
        const key = list.keys[name], v = entries.get(key);
        if (!v) continue;
        kept.set(key, v);
        found.set(name, {cached: true, counts: Object.fromEntries(kinds.map((kind, i) => [kind, v[i]])), total: v[2] + v[3]});
      }
      if (kept.size !== entries.size) write(kept);
      return found;
    },
    save(key, activity) {
      if (validKey(key)) write(read().set(key, kinds.map(kind => activity.buckets[kind].length)));
    },
    drop(key) {
      const entries = read();
      if (entries.delete(key)) write(entries);
    },
  };
}

// The endpoint or account can change while a list refreshes. An unconfirmed
// account has no key: its authenticated read is shown, but never cached.
export function sameSource(list, name, data) {
  const before = list.keys?.[name], now = data.keys?.[name];
  return data.base === list.base && (!before || !now || before === now);
}

// Share one limiter per view, so quick navigation cannot multiply reads.
export function limiter(max) {
  let active = 0;
  const waiting = [];
  return async task => {
    if (active < max) active++;
    else await new Promise(resolve => waiting.push(resolve));
    try { return await task(); }
    finally {
      // Hand the slot to the next task directly.
      if (waiting.length) waiting.shift()();
      else active--;
    }
  };
}

export function beadFiles(data, node, related = true) {
  const files = (node.outputs || []).map(f => ({...f, project:data.project, bead:node.id}));
  for (const ref of (related && node.related) || []) {
    for (const f of ref.outputs || []) files.push({...f, project:ref.project, bead:ref.bead});
  }
  return files.map(f => ({
    target: f.path, title: basename(f.path), owners: [node.id], goal: f.goal === true,
    kind: /\.(png|gif|jpe?g|mov|mp4|webm)$/i.test(f.path) ? "media" : "doc",
    href: outputURL({base:data.base, project:f.project}, f.bead, f),
  }));
}

function outputURL(data, id, file) {
  return data.base + "/api/strand/artifact?view=" + (file.goal === true ? "goal" : "preview") +
    "&project=" + enc(data.project) + "&bead=" + enc(id) + "&path=" + enc(file.path);
}

// Offer explicit shortcuts inside a project only when the target is unambiguous.
function linkedProject(data, cards = true) {
  const linked = new Set(data.nodes.filter(n => !!n.card === cards).flatMap(n => (n.related || []).map(r => r.project))
    .filter(p => p && p !== data.project));
  return linked.size === 1 ? [...linked][0] : "";
}

function remainingTasks(n) {
  if (n.level === "task" || n.remaining_tasks == null) return "";
  return n.remaining_tasks + (n.remaining_tasks === 1 ? " task left" : " tasks left");
}

const largeLevel = 12;

export function serverScene(data, scope, size, showDone, expanded = false, direct = false) {
  const {all, byID, roots, root, parent} = hierarchy(data, scope);
  const activity = serverActivity(data, scope);
  const controller = byID.get(parent?.controller_bead);
  const children = new Set(all.map(n => n.parent));
  const level = atLevel(all,parent?.id || "",expanded,direct);
  // Small area graphs should keep completed prerequisites and their arrows.
  // An explicit Show/Hide choice takes precedence over the size default.
  showDone ??= !!data.area_root && level.length < largeLevel;
  const completed = n => n.column === "done" && (data.area_root || n.card);
  const archived = level.filter(completed).length;
  const visible = level.filter(n => showDone || !completed(n));
  const ids = new Set(visible.map(n => n.id));
  const href = data.base + "/_strand?view=graph&project=" + enc(data.project);
  const graphURL = data.area_root ? data.base + "/_strand?view=graph&area=" + enc(scope || data.area_root) : href + (scope ? "&scope=" + enc(scope) : "");
  const goal = parent?.outputs?.find(f => f.goal === true);
  const goalURL = goal ? outputURL(data, parent.id, goal) : "";
  const nodes = visible.map(n => ({
    id: n.id, title: n.title || n.id, provider: children.has(n.id) ? "Strand" : n.provider || (n.type === "task" ? "Task" : "Bead"),
    remoteKind: taskKind(n), remoteState: taskKind(n) === "review" ? "Needs review" :
      taskKind(n) === "waiting" ? "Waiting" : states[n.column] || "Open", nickname: n.role || "",
    child: children.has(n.id) || (!!data.area_root && n.type==="epic"), href: graphURL + "&bead=" + enc(n.id), beadStatus: n.column === "done" ? "closed" : n.column,
    approvalPending: n.waiting?.some(w => w.kind === "approval" || w.kind === "review"),
    time: n.outputs?.length && !n.role ? 1 : 0,
  }));
  // Related outputs belong in the card inspector only. They must not
  // introduce graph edges between otherwise independent board cards.
  const results = visible.flatMap(n => beadFiles(data, n, false));
  // Collapse endpoints to their visible branch, including cross-branch
  // handoffs. Skip cyclic context links that cannot be ranked in the DAG.
  const branches = new Map(), outgoing = new Map(), edges = [];
  function branch(id) {
    if (branches.has(id)) return branches.get(id);
    const path = new Set();
    while (id && !ids.has(id) && !path.has(id)) {
      path.add(id);
      id = byID.get(id)?.parent;
    }
    const result = ids.has(id) ? id : null;
    for (const key of path) branches.set(key, result);
    return result;
  }
  function connect(source, to, handoff) {
    const from = branch(source);
    if (!from || !to || from === to || outgoing.get(from)?.has(to)) return;
    const seen = new Set([to]);
    for (const key of seen) for (const next of outgoing.get(key) || []) seen.add(next);
    if (seen.has(from)) return;
    if (!outgoing.has(from)) outgoing.set(from, new Set());
    outgoing.get(from).add(to);
    edges.push({from, to, handoff});
  }
  for (const n of all) {
    const to = branch(n.id);
    for (const from of n.inputs || []) connect(from, to, true);
    for (const d of n.dependencies || []) if (d.type !== "discovered-from" && d.type !== "parent-child") connect(d.depends_on_id, to, false);
  }
  for (const n of all) for (const d of n.dependencies || [])
    if (d.type === "discovered-from") connect(d.depends_on_id, branch(n.id), false);
  for (const n of nodes) {
    const source = byID.get(n.id);
    if (data.area_root && source) {
      n.remoteState = source.request?.state==="pending" ? "Needs a decision" : source.restart ? "Waiting for restart" : statusText(source.blocked ? "blocked" : source.column,source.active,source.blocked_count);
      n.nickname = [remainingTasks(source), source.area_session || source.level].filter(Boolean).join(" · ");
      if (n.child) n.tasks = serverActivity(data,n.id).buckets.outstanding.map(item => item.id);
      continue;
    }
    if (!n.child) continue;
    const count = serverActivity(data, n.id), waiting = count.buckets.waiting.length;
    n.nickname = count.done + "/" + count.total + " done  ›";
    n.tasks = count.buckets.outstanding.map(item => item.id);
    n.remoteKind = count.blocked ? "review" : count.progress ? "progress" :
      count.done && count.done === count.total ? "done" : waiting ? "waiting" : "open";
    n.remoteState = count.blocked ? count.blocked + " to review" : count.progress ? count.progress + " in progress" :
      n.remoteKind === "done" ? "Done" : waiting ? waiting + " waiting" : "Open";
  }
  const view = boardScene({nodes, edges, results}, true, false, size);
  if (!edges.length && !results.length && nodes.length > 1) {
    const cols = Math.ceil(Math.sqrt(nodes.length));
    nodes.forEach((n,i) => Object.assign(view.scene.placed.get(n.id), {x:(i % cols)*DX, y:Math.floor(i/cols)*DY}));
    view.scene.width = (cols-1)*DX+W;
    view.scene.height = (Math.ceil(nodes.length/cols)-1)*DY+H;
  }
  // Judge density on the whole level so toggling completed work never
  // switches renderers. Containment is navigation, not a prerequisite.
  const wires = level.reduce((count,n) => count + (n.inputs?.length || 0) +
    (n.dependencies || []).filter(d => d.type !== "parent-child").length, 0);
  const preferList = level.length >= largeLevel && wires * 4 < level.length && !results.length;
  return { ...view, results, nodes, archived, showDone, preferList, graphURL, goalURL, activity, id:data.project,
    restriction: data.area_revision ? restrictedParent(byID, parent?.id) : undefined,
    linked: linkedProject(data), board: linkedProject(data, false),
    controller: controller && {id:controller.id, title:controller.title, provider:controller.provider,
      scope:controller.parent === root?.id ? "" : controller.parent || ""},
    parent, title: parent?.title || data.project, previous: parent?.parent === root?.id ? "" : parent?.parent || "" };
}

// No supplied command, file path or editor URL crosses the pane boundary.
export function liveDrawings(remote, bead, response) {
  if (!remote || response?.base !== remote.base || response.project !== remote.project ||
      response.bead !== bead || !Array.isArray(response.items) ||
      (response.snapshot !== undefined && (response.snapshot !== true || response.items.length))) throw new Error("Canvas source changed");
  const seen = new Set();
  return response.items.map(({id, title, rev}) => {
    if (typeof id !== "string" || !/^[a-z2-7]{12}$/.test(id) || seen.has(id) ||
        !Number.isSafeInteger(rev) || rev < 0 || typeof title !== "string") throw new Error("Invalid drawing");
    seen.add(id);
    return {id, title, rev, editor: remote.base.slice(0, -"/kanban".length) + "/canvas/" + id};
  });
}

// Handoffs belong to a workgraph. Board cards have none.
export function strandGraph(data) {
  const nodes = data?.nodes || [];
  return !nodes.some(n => n.card) && nodes.some(n => n.type === "epic" && !n.parent);
}

const gates = { approval: "Approval", complete: "All tasks closed", milestone: "Milestones" };

// Show only fields that match this project, and build each link from the
// signed-in base. The response can't supply a URL or an action.
export function handoffRoutes(remote, response) {
  const bad = () => { throw new Error("Invalid handoffs"); };
  const string = s => typeof s === "string" ? s : bad();
  const id = s => string(s) || bad();
  const list = v => v === null ? [] : Array.isArray(v) ? v : bad();
  if (!remote || response?.project !== remote.project || typeof response.revision !== "string" ||
      typeof response.canConfirm !== "boolean" || typeof response.canConfigure !== "boolean") bad();
  const seen = new Set();
  const routes = list(response.routes).map(r => {
    if (!r || seen.has(id(r.id)) || !Object.hasOwn(gates, r.gate) || typeof r.editable !== "boolean") bad();
    seen.add(r.id);
    const beads = list(r.beads).map(id), tasks = new Map();
    for (const t of list(r.tasks)) {
      if (!t || typeof t.done !== "boolean" || tasks.has(id(t.id))) bad();
      tasks.set(t.id, {id:t.id, title:string(t.title) || t.id, done:t.done});
    }
    return { id:r.id, gate:r.gate, label:gates[r.gate], scope:string(r.scope),
      source:string(r.sourceTitle) || id(r.source), receiver:string(r.receiverTitle) || id(r.receiver),
      // A milestone with no matching task is shown as unknown, never as open.
      milestones: r.gate === "milestone" ? beads.map(b => tasks.get(b) || {id:b, title:b, done:null}) : [],
      editable: r.editable && response.canConfigure,
      href: remote.base + "/_strand?view=graph&project=" + enc(remote.project) + "&routes=" + enc(r.id) };
  });
  return { routes, canConfirm:response.canConfirm, canConfigure:response.canConfigure };
}

// Search the underlying scope, including hidden Done rows, without changing
// the visible graph, its viewport, or the inspector. Return a bounded page.
export function boardRows(data, scene, {query="", expanded=false, direct=false, showDone=scene.showDone, sessions, page=0} = {}) {
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const raw = data.nodes, byID = new Map(raw.map(n => [n.id,n]));
  const visible = new Map(scene.nodes.map(n => [n.id,n]));
  // A full ID addresses one bead even outside the current branch. Keep all
  // other queries scoped, and never expand the graph to surface hidden Done.
  const exact = terms.length===1 && (byID.get(terms[0]) || raw.find(n=>n.id.toLowerCase()===terms[0]));
  const level = exact ? [exact] : atLevel(raw, scene.parent?.id || "", expanded || !!terms.length, direct);
  const parents = new Set(raw.map(n => n.parent));
  const groups = ["Working","Needs review","Waiting","Ready","Open","Triage","Backlog","Done"];
  const counts = new Map(), rows = [];
  for (const n of level) {
    if (!terms.length && !showDone && n.column === "done" && (data.area_root || n.card)) continue;
    const parent = byID.get(n.parent)?.title || "";
    const title = n.title || n.id;
    const haystack = [title,n.id,parent,n.area_session,n.provider].join(" ").toLowerCase();
    if (!terms.every(t => haystack.includes(t))) continue;
    const kind = taskKind(n);
    const node = visible.get(n.id) || {
      id:n.id, title, provider:n.provider || n.level || "Bead", child:parents.has(n.id) || n.type==="epic",
      remoteKind:kind, remoteState:n.blocked ? "Waiting" : statusText(n.column,n.active,n.blocked_count),
      href:scene.graphURL + "&bead=" + enc(n.id), approvalPending:n.waiting?.some(w=>w.kind==="approval"||w.kind==="review"),
    };
    const live = (node.tasks || [n.id]).some(id=>sessions?.get(id)?.status==="working");
    const group = kind==="done" ? "Done" : kind==="review" ? "Needs review" :
      kind==="waiting" || n.restart ? "Waiting" : live || kind==="progress" ? "Working" :
      n.column==="ready" && (!data.area_root || n.claimable) ? "Ready" :
      n.column==="triage" ? "Triage" : n.column==="backlog" ? "Backlog" : "Open";
    const prereq = (n.dependencies || []).find(d=>d.type==="blocks" && byID.get(d.depends_on_id)?.column!=="done");
    const detail = n.request?.state==="pending" ? n.request.question : n.restart ? "Waiting for restart" :
      prereq ? "Requires " + (byID.get(prereq.depends_on_id)?.title || prereq.depends_on_id) :
      n.blocked_count ? n.blocked_count + " blocked" : n.area_session || "";
    counts.set(group,(counts.get(group)||0)+1);
    rows.push({node,group,detail:[remainingTasks(n),detail].filter(Boolean).join(" · "),parent:parent!==scene.parent?.title ? parent : "",rank:n.rank || 0});
  }
  rows.sort((a,b)=>groups.indexOf(a.group)-groups.indexOf(b.group) || a.rank-b.rank ||
    a.node.title.localeCompare(b.node.title) || a.node.id.localeCompare(b.node.id));
  const limit=60, pages=Math.max(1,Math.ceil(rows.length/limit)), current=Math.max(0,Math.min(page,pages-1));
  return {rows:rows.slice(current*limit,(current+1)*limit), counts,total:rows.length,pages,current};
}
