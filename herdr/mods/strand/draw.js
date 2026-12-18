import { div, image, svg, PathBuilder } from "gpui-kit";
import { h_flex, v_flex } from "gpui-base";
import { W, H, DX, basename, isTest, beadActivity } from "./graph.js";

const own = new Set(["graph", "refresh", "locate", "sim", "pr", "review", "media"]);
export const icon = (name, color, size = 15) => svg("mods/" + (own.has(name) ? "strand/" : "workspace-chrome/") +
  (name === "doc" ? "file-text" : name) + ".svg").size(size).flex_none().text_color(color);

export function palette(t, dark) {
  const colors = dark ? {
    paper: "#101a2b", grid: "#30415b", card: "#1b2a40", outline: "#455d7b", ink: "#edf4ff",
    soft: "#a6b8d1", wire: "#739fd7", blue: "#91c2ff", mint: "#69ddbe", orange: "#ffb584",
    graphInk: "#b6baff", graphFill: "#262c4d",
    pr: "#c4acff", review: "#62ded0", sim: "#8cc7ff", media: "#ffbe88", doc: "#c2ccdc",
  } : {
    paper: "#eef4fb", grid: "#c7d6e7", card: "#ffffff", outline: "#acbed6", ink: "#102749",
    soft: "#506684", wire: "#507dbb", blue: "#2262b1", mint: "#007458", orange: "#a0430b",
    graphInk: "#5049b8", graphFill: "#f5f4ff",
    pr: "#7753bc", review: "#00796e", sim: "#2165a2", media: "#99511d", doc: "#49647b",
  };
  return { ...t, ...colors };
}

function paint(path, color) {
  return window.paint_path(path.build(), color).absolute().left(0).top(0).size_full();
}

function dots({ width, height }, { x, y, z }, c) {
  const step = Math.max(17, 23 * z), b = PathBuilder.stroke(1.5);
  for (let i = x % step; i < width; i += step)
    for (let j = y % step; j < height; j += step) b.move_to(i, j).line_to(i + 1.5, j);
  return paint(b, c.grid);
}

// Send a wire that skips a column through an open horizontal gap instead of behind a card.
function route(a, b, columns) {
  const line = [[a.x + W, a.y + H / 2]];
  for (let x = a.x + DX; x < b.x; x += DX) {
    let y = (a.y + b.y + H) / 2;
    const obstacle = columns.get(x)?.find(n => y >= n.y - 9 && y <= n.y + H + 9);
    if (obstacle) y = y < obstacle.y + H / 2 ? obstacle.y - 13 : obstacle.y + H + 13;
    line.push([x, y], [x + W, y]);
  }
  line.push([b.x - 4, b.y + H / 2]);
  return line;
}

function wire(points, view, color, dashed, heavy, containment) {
  const { x, y, z } = view;
  const path = PathBuilder.stroke(heavy ? 2.5 : 1.65);
  if (dashed) path.dash_array([5, 3]);
  let last;
  for (const [px, py] of points) {
    const x1 = x + px * z, y1 = y + py * z;
    if (last) {
      const mid = (last.x + x1) / 2;
      path.cubic_bezier_to(x1, y1, mid, last.y, mid, y1);
    } else path.move_to(x1, y1);
    last = { x: x1, y: y1 };
  }
  if (containment) return paint(path, color);
  const r = 4 * Math.max(0.55, z);
  path.move_to(last.x - r, last.y - r).line_to(last.x + 1, last.y).line_to(last.x - r, last.y + r);
  return paint(path, color);
}

export function when(ms) {
  if (!ms) return "";
  const d = new Date(ms);
  return "Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec".split(" ")[d.getMonth()] + " " + d.getDate();
}

function titleLines(title, z, max = 29) {
  const at = title.lastIndexOf(" ", max);
  const cut = title.length > max ? (at > 12 ? at : max) : title.length;
  return v_flex().w_full().flex_1().min_h(0).justify_center().text_size(13.6 * z).font_semibold()
    .child(div().truncate().child(title.slice(0, cut)))
    .when(title.length > cut, el => el.child(div().truncate().child(title.slice(cut).trim())));
}

function graphCard(n, view, c, ui) {
  const { x, y, z } = view, { workgraph: g, activity } = n;
  const count = (value, unit) => value + " " + unit + (value === 1 ? "" : "s");
  const detail = activity.done + "/" + activity.total + " done  ·  " +
    (activity.blocked && activity.working ? activity.working + " working" : count(g.count || 0, "artifact"));
  const picked = ui.source === n.id;
  const status = activity.blocked ? c.orange : activity.working ? c.blue : activity.done ? c.mint : c.graphInk;
  const box = v_flex().id("node-" + n.id).absolute().left(x + n.x * z).top(y + n.y * z)
    .w(W * z).h(H * z).px(12 * z).py(8 * z).rounded(9 * z).overflow_hidden()
    .border(picked ? 2.5 : 1.5).border_color(c.graphInk + (picked ? "ff" : "b0")).bg(c.graphFill).text_color(c.ink).text_size(11 * z)
    .cursor_pointer().hover(s => s.border_color(c.graphInk)).tooltip((ui.linking ? "Link Strand · " : "Open Strand · ") + g.name + " · " + activity.label)
    .on_mouse_down("left", (_, cx) => cx.stop_propagation())
    .on_click((_, cx) => { cx.stop_propagation(); ui.choose(n, cx); });
  if (z < 0.46) return box.justify_center().child(icon("graph", c.graphInk, 22 * z))
    .when(z > 0.26, d => d.child(div().truncate().text_size(9).child(g.name)));
  return box.child(h_flex().w_full().items_center().gap(5 * z).text_color(c.graphInk)
    .child(icon("graph", c.graphInk, 15 * z)).child(div().flex_1().font_semibold().child("Strand"))
    .child(div().text_color(status).child(activity.blocked ? activity.blocked + " to review" : activity.working ? "Working" : g._approved ? "Approved" : activity.label)))
    .child(titleLines(g.name, z, / · [A-Za-z]{3} [0-9]{1,2}$/.test(g.name) ? 31 : 28))
    .child(h_flex().w_full().items_center().text_color(c.soft)
      .child(div().flex_1().min_w(0).truncate().child(detail))
      .child(icon("chevron-right", c.graphInk, 15 * z)));
}

// Compute this on every render so an open inspector follows the same live
// session changes as its card. Review and completion stay authoritative.
export function displayStatus(n, sessions, c) {
  const running = n.remoteKind && n.remoteKind !== "review" && n.remoteKind !== "done" &&
    sessions && (n.tasks || [n.id]).filter(id => sessions.get(id)?.status === "working").length;
  const kind = running ? "working" : n.remoteKind || beadActivity(n)[0];
  const state = running ? (n.child ? running + " working" : "Working") : n.remoteState || ({ done: "Done", review: "Needs review", working: "Working", waiting: "Waiting",
    queued: n.waiting ? "Waiting · " + n.waiting : "Queued" })[kind] ||
    (isTest(n) ? "Open" : n.address ? "Live" : n.unavailable ? "Unavailable" : n.helper ? "Helper" : "Saved");
  const status = kind === "review" ? c.orange : kind === "done" ? c.mint : kind === "working" ? c.blue : c.soft;
  return {kind, state, status};
}

function card(n, view, c, ui, hit) {
  if (n.workgraph) return graphCard(n, view, c, ui);
  const { z, x, y } = view, a = n.items?.[0];
  const test = isTest(n);
  const color = a ? c[a.kind] : test && n.beadStatus === "closed" ? c.mint : n.provider === "Claude" ? c.orange : c.blue;
  const label = a ? a.title : n.title;
  const {kind, state, status} = displayStatus(n, ui.activity?.sessions, c);
  const action = a ? "Open " + a.target : n.remoteState ? (n.child ? "Open Strand" : "View in Amythest") : ui.linking ? "Choose session" : n.queued ? "Edit dependencies" : test ? "Show test procedure" : "Review, open session or see artifacts";
  let box = v_flex().id("node-" + n.id).absolute().left(x + n.x * z).top(y + n.y * z)
    .w(W * z).h(H * z).px(12 * z).py(8 * z).rounded(9 * z).overflow_hidden()
    .border(hit ? 2 : 1).border_color(hit ? color : a ? color + "88" : kind === "review" || kind === "working" ? status + "b0" : c.outline)
    .bg(c.card).text_color(c.ink).text_size(11 * z).cursor_pointer()
    .hover(s => s.border_color(color)).tooltip(label + "  ·  " + action)
    .on_mouse_down("left", (_e, cx) => cx.stop_propagation())
    .on_click((_e, cx) => a ? ui.openFile(a, cx) : ui.choose(n, cx))
    .when(!a && !n.remoteState, el => el.on_drop((e, cx) => ui.attach(n, e.paths, cx))
      .on_mouse_down("right", (_, cx) => ui.inspect(n, cx)));
  if (z < 0.46) return box.justify_center().child(div().h(5).rounded(2).bg(color))
    .when(z > 0.26, d => d.child(div().truncate().text_size(9).child(label)));
  let header = h_flex().w_full().items_center().gap(5 * z).text_color(color);
  if (a) {
    header = header.child(icon(a.kind, color, 14 * z))
      .child(div().flex_1().child({ review: "HTML review", sim: "Simulation", pr: "Pull request", doc: "Document", media: "Media" }[a.kind]))
      .child(div().child("↗"));
  } else {
    const logo = test ? icon("doc", color, 14 * z) : n.provider === "Codex" ? image("icons/codex.svg").size(14 * z) :
      n.provider === "Claude" ? svg("icons/claude.svg").size(15 * z).text_color(color) : icon("terminal", color, 14 * z);
    header = header.child(logo).child(div().flex_1().min_w(0).truncate().child(ui.controller?.id === n.id ? n.provider + " · Controller" : n.provider))
      .when(!!n.address, d => d.child(div().size(6 * z).rounded_full().bg(status)))
      .child(div().text_color(status).child(state));
  }
  const detail = !a && !ui.showOutputs && !test && n.outputs?.length ? n.outputs.length + (n.outputs.length === 1 ? " artifact" : " artifacts") : a ? (a.title === basename(a.target) ? a.target.split("/").slice(-2, -1)[0] : basename(a.target)) :
    test ? "View steps" : (n.nickname || n.branch || basename(n.cwd) || n.address);
  const footer = h_flex().w_full().gap(5 * z).items_center().text_color(c.soft)
    .child(div().min_w(0).flex_1().truncate().child(detail || ""))
    .when(!!n.parents?.length, el => el.child(div().id("fold-" + n.id).cursor_pointer().text_color(c.blue)
      .tooltip("Collapse or expand dependencies").on_click((_, cx) => {
        cx.stop_propagation(); ui.toggleFold(n); cx.notify();
      }).child((ui.folded.has(n.id) ? "▸ " : "▾ ") + n.parents.length + " upstream")))
    .when(!a && !n.remoteState && !n.parents?.length, el => el.child(div().child(when(n.time))))
    .when(!!a && n.items.length > 1, el => el.child(div().id("more-" + n.id)
      .text_color(color).font_semibold().cursor_pointer().tooltip("Show these artifacts")
      .on_click((_, cx) => { cx.stop_propagation(); ui.showGroup(n, cx); }).child("+" + (n.items.length - 1) + " more")));
  return box.when(n.context, d => d.opacity(0.68)).child(header).child(titleLines(label, z)).child(footer);
}

export function drawing(ui, c) {
  const { scene, view, size } = ui, { width, height } = size;
  const layers = [dots(size, view, c)];
  const highlight = new Set([ui.owner, ui.source]);
  const columns = new Map();
  for (const n of scene.placed.values()) {
    if (!columns.has(n.x)) columns.set(n.x, []);
    columns.get(n.x).push(n);
    if (ui.highlight && n.items?.some(a => a.target === ui.highlight)) {
      highlight.add(n.id);
      for (const id of n.sources) highlight.add(id);
    }
  }
  const visible = (x1, y1, x2, y2) => x1 * view.z + view.x < width && y1 * view.z + view.y < height &&
    x2 * view.z + view.x > 0 && y2 * view.z + view.y > 0;
  for (const edge of scene.wires) {
    const a = scene.placed.get(edge.from), b = scene.placed.get(edge.to);
    if (!visible(a.x, Math.min(a.y, b.y) - 20, b.x, Math.max(a.y, b.y) + H + 20)) continue;
    const active = highlight.has(b.id) || highlight.has(a.id) && !edge.output;
    const color = edge.handoff ? (edge.ready ? c.mint : c.graphInk) : edge.containment ? c.graphInk : edge.output ? c[b.items[0].kind] : edge.manual ? c.orange : c.wire;
    layers.push(wire(route(a, b, columns), view, color + (active ? "ff" : "be"), edge.output || edge.containment, active, edge.containment));
  }
  for (const n of scene.placed.values()) {
    if (visible(n.x, n.y, n.x + W, n.y + H))
      layers.push(card(n, view, c, ui, highlight.has(n.id)));
  }
  return layers;
}
