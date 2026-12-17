// A server view has no local terminal identities, file targets or operations.
// Feed only display fields into the shared renderer. Build every browser link
// from the configured base, never from a URL in the project or its outputs.
import { boardScene, basename, W, H, DX, DY } from "./graph.js";

const enc = encodeURIComponent;
const states = { ready: "Ready", in_progress: "Working", done: "Done", verify: "Verify", triage: "Triage", backlog: "Backlog" };

function hierarchy(data, scope) {
  const all = data.nodes || [], byID = new Map(all.map(n => [n.id, n]));
  const roots = all.filter(n => !byID.has(n.parent));
  const root = roots.length === 1 && roots[0].type === "epic" ? roots[0] : null;
  const parent = byID.get(scope) || root;
  return {all, byID, roots, root, parent};
}

function taskKind(n) {
  if (n.column === "done") return "done";
  if (n.column === "verify" || n.waiting?.some(w => w.kind === "review")) return "review";
  if (n.blocked) return "waiting";
  return n.column === "in_progress" ? "working" : "open";
}

const reasons = { approval: "Approval unconfirmed", prerequisite: "Prerequisite", ancestor: "Parent",
  handoff: "Handoff", cycle: "Handoff cycle", unresolved: "Unresolved handoff", review: "Review pending" };

// Count tasks once along containment, independent of which cards are visible
// and how many handoffs cross the branch. No live session state is inferred.
export function serverActivity(data, scope = "") {
  const {all, byID, root, parent} = hierarchy(data, scope);
  const buckets = {working: [], review: [], done: [], queued: [], waiting: [], open: []};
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
    const reason = { working: "Marked in progress", review: "Needs review", done: "Done",
      waiting: pending[0] || "Waiting", open: states[n.column] || "Open" }[kind];
    buckets[kind].push({id:n.id, key:n.id, path:[title, ...path], title:n.title || n.id, provider:n.provider,
      scope: n.parent === root?.id ? "" : n.parent || "", reason, kind, pending});
  }
  const outstanding = [...buckets.review, ...buckets.working, ...buckets.open, ...buckets.waiting];
  return { buckets: {...buckets, outstanding}, working:buckets.working.length, blocked:buckets.review.length,
    total:seen.size, done:buckets.done.length };
}

export function serverScene(data, scope, size, showDone = false) {
  const {all, byID, roots, root, parent} = hierarchy(data, scope);
  const activity = serverActivity(data, scope);
  const linked = new Set(all.filter(n => n.card).flatMap(n => (n.related || []).map(r => r.project))
    .filter(p => p && p !== data.project));
  const children = new Set(all.map(n => n.parent));
  const level = parent ? all.filter(n => n.parent === parent.id) : roots;
  const archived = level.filter(n => n.column === "done" && n.card).length;
  const visible = level.filter(n => showDone || !archived || n.column !== "done" || !n.card);
  const ids = new Set(visible.map(n => n.id));
  const href = data.base + "/_strand?view=graph&project=" + enc(data.project);
  const graphURL = href + (scope ? "&scope=" + enc(scope) : "");
  const nodes = visible.map(n => ({
    id: n.id, title: n.title || n.id, provider: children.has(n.id) ? "Strand" : n.provider || (n.type === "task" ? "Task" : "Bead"),
    remoteKind: taskKind(n), remoteState: taskKind(n) === "review" ? "Needs review" :
      taskKind(n) === "waiting" ? "Waiting" : states[n.column] || "Open", nickname: n.role || "",
    child: children.has(n.id), href: graphURL + "&bead=" + enc(n.id), beadStatus: n.column === "done" ? "closed" : n.column,
    time: n.outputs?.length && !n.role ? 1 : 0,
  }));
  const results = visible.flatMap(n => (n.outputs || []).map(f => ({
    target: f.path, title: basename(f.path), owners: [n.id],
    kind: /\.(png|gif|jpe?g|mov|mp4|webm)$/i.test(f.path) ? "media" : "doc",
    href: data.base + "/api/strand/artifact?view=preview&project=" + enc(data.project) + "&bead=" + enc(n.id) + "&path=" + enc(f.path),
  })));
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
    for (const d of n.dependencies || []) if (d.type !== "discovered-from") connect(d.depends_on_id, to, false);
  }
  for (const n of all) for (const d of n.dependencies || [])
    if (d.type === "discovered-from") connect(d.depends_on_id, branch(n.id), false);
  for (const n of nodes) {
    if (!n.child) continue;
    const count = serverActivity(data, n.id), waiting = count.buckets.waiting.length;
    n.nickname = count.done + "/" + count.total + " done  ›";
    n.remoteKind = count.blocked ? "review" : count.working ? "working" :
      count.done && count.done === count.total ? "done" : waiting ? "waiting" : "open";
    n.remoteState = count.blocked ? count.blocked + " to review" : count.working ? count.working + " working" :
      n.remoteKind === "done" ? "Done" : waiting ? waiting + " waiting" : "Open";
  }
  const view = boardScene({nodes, edges, results}, true, false, size);
  if (!edges.length && !results.length && nodes.length > 1) {
    const cols = Math.ceil(Math.sqrt(nodes.length));
    nodes.forEach((n,i) => Object.assign(view.scene.placed.get(n.id), {x:(i % cols)*DX, y:Math.floor(i/cols)*DY}));
    view.scene.width = (cols-1)*DX+W;
    view.scene.height = (Math.ceil(nodes.length/cols)-1)*DY+H;
  }
  return { ...view, results, nodes, archived, graphURL, activity, id:data.project,
    linked: linked.size === 1 ? [...linked][0] : "",
    title: parent?.title || data.project, previous: parent?.parent === root?.id ? "" : parent?.parent || "" };
}

// No supplied command, file path or editor URL crosses the pane boundary.
export function liveDrawings(remote, bead, response) {
  if (!remote || response?.base !== remote.base || response.project !== remote.project ||
      response.bead !== bead || !Array.isArray(response.items)) throw new Error("Canvas source changed");
  const seen = new Set();
  return response.items.map(({id, title, rev}) => {
    if (typeof id !== "string" || !/^[a-z2-7]{12}$/.test(id) || seen.has(id) ||
        !Number.isSafeInteger(rev) || rev < 0 || typeof title !== "string") throw new Error("Invalid drawing");
    seen.add(id);
    return {id, title, rev, editor: remote.base.slice(0, -"/kanban".length) + "/canvas/" + id};
  });
}
