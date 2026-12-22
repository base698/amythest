import { childLevels, restrictedParent, restrictionText } from "./levels.js";
import { div } from "gpui-kit";
import { h_flex, v_flex, Input } from "gpui-base";
import { closeOverlay, props, pickFiles, pickFolder, focused } from "herdr";
import { TYPES, basename, gateReady, statusOf, beadActivity, isTest, testBoard, hierarchy, ancestors, jumpLabel, strandArtifactLink } from "./graph.js";
import { displayStatus, drawing, icon, when } from "./draw.js";
import { boardRows, strandGraph } from "./server.js";
import { areaURL, browseAreas, spaceLabel, workspaceReviews } from "./workspace.js";

const row = () => h_flex().items_center().flex_none();
const filler = () => div().flex_1();
const text = s => div().min_w(0).truncate().child(s || "");
const number = (n, label) => n + " " + label + (n === 1 ? "" : "s");
const button = (c, id, label, click, active = false, symbol) => {
  const ink = active ? c.accent_foreground : c.foreground;
  return row().id(id).h(30).px(9).gap(6).justify_center().rounded(6).text_size(12).font_medium()
    .text_color(ink).bg(active ? c.accent : c.raised).cursor_pointer()
    .hover(s => active ? s.opacity(0.86) : s.bg(c.hover))
    .on_click((e, cx) => { cx.stop_propagation(); click(cx); cx.notify(); })
    .when(!!symbol, d => d.child(icon(symbol, ink, 14))).when(!!label, d => d.child(label));
};
const copyLink = (c, id, href) => button(c, "copy-" + id, "Copy link", cx => cx.write_to_clipboard(href))
  .px(5).h(25).tooltip("Copy web link · " + href);
function outputRow(ui, c, file, id) {
  const html = /\.html?$/i.test(file.target);
  const label = file.goal ? "Open report" : html ? "Preview HTML" : "Open";
  return row().id(id).h(38).gap(7).cursor_pointer().tooltip(label + " · " + file.target)
    .on_click((_, cx) => ui.openFile(file, cx))
    .child(icon(file.kind, c.blue, 16)).child(text(file.title).flex_1())
    .when(html, d => d.child(copyLink(c, id, file.href)))
    .child(text(html ? (file.goal ? "Open ↗" : "Preview ↗") : "↗"));
}
const clear = (ui, cx) => {
  ui.input.set_value("");
  ui.kind = "all";
  ui.resetView();
  cx.notify();
};
function search(ui, c) {
  return row().flex_1().min_w(80).h(34).px(10).gap(8).rounded(7).border_1().border_color(c.input).bg(c.background)
    .child(icon("search", c.muted))
    .child(Input.new(ui.input).h_full().flex_1().text_size(13).text_color(c.foreground))
    .when(!!ui.input.value(), el => el.child(button(c, "clear", "", cx => clear(ui, cx), false, "x").h(22).px(4)));
}

function activity(c, state) {
  const ink = state.blocked ? c.orange : state.working ? c.blue : state.done ? c.mint : c.muted;
  return row().gap(6).text_size(12).font_medium().text_color(ink)
    .child(div().size(8).rounded_full().border(1.5).border_color(ink)
      .when(!!(state.working || state.blocked), d => d.bg(ink)))
    .child(state.blocked ? state.blocked + " to review" : state.working ? state.working + " working" : state.label)
    .when(!!(state.working && state.blocked), d => d.child(div().text_color(c.blue).child(state.working + " working")))
    .when(!!(state.done && (state.working || state.blocked)), d => d.child(div().text_color(c.mint).child(state.done + "/" + state.total + " done")));
}

const activityNames = { review: "Needs review", working: "Working", progress: "In progress", done: "Done", queued: "Queued",
  outstanding: "Outstanding", open: "Open", waiting: "Waiting" };
const activityInk = (c, kind) => ({ working: c.blue, progress: c.foreground, review: c.orange, done: c.mint, queued: c.graphInk,
  outstanding: c.graphInk, open: c.foreground, waiting: c.muted })[kind];

function counts(ui, c, state, graph) {
  const compact = ui.width < (state.sessions ? 970 : 810);
  // A cached state has totals only. Its chips still open the current tasks.
  const size = kind => state.cached ? state.counts[kind] || 0 : state.buckets[kind].length;
  const kinds = ["review"];
  if (ui.page !== "server" || state.sessions) kinds.push("working");
  if (ui.page === "server") kinds.push("progress");
  if (size("queued")) kinds.push("queued");
  kinds.push("outstanding", "done");
  return row().gap(6).when(!!state.cached, d => d.opacity(0.68)).children(kinds.map(kind => {
    const total = size(kind), active = (ui.serverView || ui.graph)?.id === graph.id && ui.activityKind === kind;
    const value = kind === "done" ? total + "/" + state.total : String(total);
    const color = total ? activityInk(c, kind) : c.muted;
    const name = compact && kind === "review" ? "Review" : compact && kind === "outstanding" ? "Left" : activityNames[kind];
    const tip = state.cached ? "Last known count. Checking Amythest…" :
      ui.page === "server" && kind === "working" ? "Unfinished beads with a linked agent working in Herdr right now" :
      kind === "progress" ? "Beads marked in progress in Amythest, including paused work" :
      kind === "outstanding" ? "All unfinished tasks in this Strand and its children, including active and waiting tasks" :
      total ? "Show " + activityNames[kind].toLowerCase() + " · " + state.buckets[kind].slice(0, 3).map(i => i.title).join(" · ") :
      "No tasks in this group";
    return row().id("status-" + graph.id + "-" + kind).h(30).px(compact ? 6 : 10).gap(5).rounded(7)
      .border_1().border_color(active ? color : total ? color + "50" : c.border)
      .bg(active ? color + "30" : total ? color + "10" : c.surface).text_color(color).text_size(12)
      .tooltip(tip).when(total > 0 || active, d => d.cursor_pointer().hover(s => s.bg(c.hover))
        .on_click((_, cx) => { cx.stop_propagation(); ui.showActivity(kind, cx, graph); }))
      .when(!compact, d => d.child(kind === "outstanding" ? icon("layers", color, 14) : kind === "done" ? icon("circle-check", color, 14) :
        kind === "review" ? icon("review", color, 14) : kind === "queued" || kind === "progress" ? icon("clock", color, 14) :
        div().size(7).rounded_full().bg(color)))
      .child(div().font_semibold().child(value)).child(name);
  }));
}

function activityBar(ui, c) {
  const state = ui.activity;
  const lead = state.buckets.review[0] || state.buckets.working[0];
  const color = state.blocked ? c.orange : c.blue;
  return row().id("branch-activity").h(45).px(15).gap(12).border_b_1().border_color(c.border)
    .overflow_x_scroll().child(counts(ui, c, state, ui.serverView || ui.graph))
    .when(!!lead && ui.width >= 760, el => el.child(row().id("first-result").flex_1().min_w(0)
      .gap(7).h(30).px(8).rounded(6).cursor_pointer().hover(d => d.bg(c.hover))
      .tooltip(lead.path.join("  ›  ") + " · " + lead.reason)
      .on_click((_, cx) => ui.openResult(lead, cx))
      .child(div().text_size(12).font_medium().text_color(color).child(state.blocked ? "Check next" : "Follow"))
      .child(text(lead.title).text_size(12).font_semibold()).child(icon("chevron-right", color, 14))))
    .when(!lead && ui.width >= 760, el => el.child(text(state.offline ? "Workspace offline" :
      state.done === state.total && state.total ? "All work complete" :
      state.sessions && state.progress ? "No linked agent working" :
      [state.buckets.open.length + " open", state.buckets.waiting.length + " waiting"].join("   ·   ")).text_color(c.muted).text_size(12)));
}

function sessionLabel(session) {
  return ({done:"Turn finished", idle:"Idle", blocked:"Needs input", working:"Working"})[session?.status];
}

function activityRail(ui, c) {
  const kind = ui.activityKind, items = ui.activity.buckets[kind], color = activityInk(c, kind);
  const narrow = ui.width <= 580;
  return v_flex().when(narrow, d => d.flex_1()).when(!narrow, d => d.w(Math.min(425, Math.max(334, ui.width * .31))).flex_none())
    .min_h(0).border_l_1().border_color(c.border).bg(c.surface)
    .child(row().h(46).px(14).gap(8).border_b_1().border_color(c.border)
      .child(text(activityNames[kind]).text_color(color).font_semibold().text_size(14))
      .child(text(String(items.length)).text_color(c.muted).flex_1())
      .child(button(c, "dismiss-activity", "", () => { ui.activityKind = null; }, false, "x")))
    .child(v_flex().id("activity-list-" + kind).flex_1().min_h(0).overflow_y_scrollbar().px(9).py(8).gap(5)
      .when(!items.length, d => d.child(text("No tasks in this group").p(14).text_color(c.muted)))
      .children(items.map(item => {
        const path = item.path.slice(1).join("  ›  ") || ui.serverView?.title || ui.graph.name;
        const all = kind === "outstanding", ink = all ? activityInk(c, item.kind) : color;
        const pending = all ? item.pending : [];
        const session = ui.activity.sessions?.get(item.id);
        const provider = session?.provider || (item.provider && item.provider !== "Test" ? item.provider : "");
        const status = item.kind === "progress" && ui.activity.sessions ?
          [all && item.reason, provider, sessionLabel(session) || "No live session"] : !all ? [provider, item.reason] :
          item.kind === "working" ? ["Working", provider] :
          item.kind === "review" ? ["Needs review", item.reason] :
          item.kind === "queued" && pending.length ? ["Queued", item.reason] : [item.reason];
        return row().id("result-" + item.key).h(82 + pending.length * 21).px(11).gap(8).rounded(8).bg(c.raised)
          .cursor_pointer().hover(d => d.bg(c.hover)).tooltip([item.path.join("  ›  "), item.title, item.reason, ...pending].join("\n"))
          .on_click((_, cx) => { cx.stop_propagation(); ui.openResult(item, cx); })
          .child(v_flex().flex_1().min_w(0).gap(5)
            .child(text(path).text_size(11.5).text_color(c.muted))
            .child(text(item.title).font_semibold())
            .child(text(status.filter(Boolean).join(" · ")).text_size(12).text_color(ink))
            .children(pending.map(title => text("↳  " + title).text_size(12).text_color(c.muted))))
          .child(icon("chevron-right", ink, 15));
      })));
}

function header(ui, c) {
  const board = ui.page === "board" && !ui.plan && !ui.organize, home = ui.page === "home";
  return row().h(62).px(18).gap(12).border_b_1().border_color(c.border)
    .child(row().id("library").gap(9).cursor_pointer().on_click((_, cx) => ui.home(cx))
      .child(icon("graph", c.blue, 23))
      .when(!board || ui.width > 870, d => d.child(div().font_semibold().text_size(17).child("Strands"))))
    .when(!home, el => el.child(icon("chevron-right", c.dim))
      .child(text(ui.organize ? "Organize Strand" : ui.plan ? ui.plan.target?.title || "New session" : board ? ui.graph.name : ui.editing ? "Edit Strand" : "New Strand").font_semibold()
        .max_w(Math.min(330, ui.width * 0.24)).text_size(15)))
    .when(board, d => d.child(search(ui, c))
      .child(button(c, "reload", "", cx => ui.refresh(cx), false, ui.loading ? "spinner" : "refresh").tooltip("Refresh sessions and artifacts"))
      .child(button(c, "edit", ui.width > 830 ? "Edit" : "", cx => ui.edit(ui.graph, cx), false, "square-pen")
        .tooltip("Rename or change membership")))
    .when(!!ui.plan || !!ui.organize, d => d.child(text(ui.graph.name).text_color(c.muted)))
    .when(!board, d => d.child(filler()))
    .when(home && !!ui.serverEnabled, d => d.child(button(c, "server", data?.viewer==="areas"?"Local areas":"Amythest", cx => ui.readServer(cx)))
      .child(button(c, "local", "Local Beads", () => {}, true)))
    .when(home, d => d.child(button(c, "reload-list", "", cx => ui.load(cx), false, "refresh").tooltip("Reload Strands")))
    .when(home && ui.before !== undefined && !!focused()?.terminal, d => d.child(button(c, "from-current", "From this session", cx => ui.edit(null, cx, true), false, "terminal")))
    .when(home && ui.before !== undefined, d => d.child(button(c, "create", "New Strand", cx => ui.edit(null, cx), true, "plus")))
    .child(button(c, "dismiss", "", () => closeOverlay(props().overlay), false, "x").tooltip("Close · Esc"));
}

function library(ui, c) {
  const summary = ui.activityReader();
  const list = v_flex().id("library-scroll").flex_1().min_h(0).overflow_y_scrollbar().p(26).gap(10);
  if (!ui.graphs.length) return list.items_center().justify_center().gap(12)
    .child(icon("graph", c.blue, 58))
    .child(div().font_semibold().text_size(22).child(ui.reading ? "Opening Strands…" : "Start a Strand"))
    .when(!ui.reading, d => d.child(div().text_color(c.muted).child("Group sessions around a goal and follow the artifacts they produce."))
      .child(button(c, "first", ui.error ? "Reload" : "Choose sessions", cx => ui.error ? ui.load(cx) : ui.edit(null, cx), true)));
  return list.child(row().h(28).text_color(c.muted).child(number(ui.graphs.length, "Strand")))
    .children(hierarchy(ui.graphs).map(({ graph: g, depth }) => {
      const s = ui.spaces.find(s => s.id === g.space);
      const state = summary(g);
      const titles = g.controller ? ["Controller · " + g.controller.title] : g.members.filter(m => !m.helper).map(m => m.title);
      return row().id("g-" + g.id).ml(Math.min(5, depth) * 32).h(98).px(19).gap(19).border_1().border_color(c.border).rounded(10)
        .bg(c.raised).hover(d => d.border_color(c.blue)).cursor_pointer().on_click((_, cx) => ui.open(g, cx))
        .when(depth > 0, d => d.child(div().text_color(c.muted).child("↳")))
        .child(icon("graph", state.working ? c.mint : c.blue, 29))
        .child(v_flex().flex_1().min_w(0).gap(5)
          .child(text(g.name).text_size(17).font_semibold())
          .child(text([s?.name || g.spaceName, number(g.members.length, testBoard(g.members) ? "test" : "session"), number(g.count || 0, "artifact")].join("   ·   ")).text_size(12).text_color(c.muted))
          .when(titles.length > 0, d => d.child(text(titles.join("   /   ")).text_color(c.muted).text_size(12))))
        .when(ui.width >= 930, d => d.child(counts(ui, c, state, g)))
        .when(ui.width < 930, d => d.child(activity(c, state))).child(icon("chevron-right", c.dim));
    }));
}

function folderButton(ui, c) {
  const remote = ui.spaces.find(s => s.id === ui.graph.space)?.machine;
  return button(c, "folder", "", cx => {
    if (remote) return;
    cx.spawn(async cx => {
      try { ui.folder = await pickFolder({ prompt: "Start session here" }) || ui.folder; }
      catch (e) { ui.error = e.message; }
      cx.notify();
    });
  }, false, "folder").max_w(Math.max(120, ui.width - 560))
    .child(text(ui.folder || "Home")).tooltip(ui.folder || "Home");
}

function edit(ui, c) {
  const g = ui.graph;
  const current = ui.spaces.find(s => s.id === g.space);
  const list = v_flex().id("picker-list").flex_1().min_h(0).overflow_y_scrollbar().track_scroll(ui.scroll);
  const active = ui.name.value().trim() && !ui.loading && !ui.saving;
  return v_flex().flex_1().min_h(0).px(24).py(18).gap(14)
    .child(row().gap(12)
      .child(div().w(100).text_color(c.muted).child("Name"))
      .child(Input.new(ui.name).h(38).flex_1().px(10).rounded(7).border_1().border_color(c.input).bg(c.background).text_color(c.foreground).text_size(15)))
    .child(row().gap(12)
      .child(div().w(100).text_color(c.muted).child("Herdr space"))
      .child(ui.editing || ui.newChildOf ? text(current?.name || g.spaceName) :
        h_flex().id("space-list").flex_1().min_w(0).overflow_x_scroll().gap(5)
          .children(ui.spaces.map(s => button(c, "space-" + s.id, s.name, cx => ui.switchSpace(s, cx), s.id === g.space)))))
    .child(row().gap(12).child(div().w(100).text_color(c.muted).child("Start new"))
      .children(["", "Codex", "Claude"].map(provider => button(c, "new-" + provider, provider || "None",
        () => { ui.newProvider = provider; }, ui.newProvider === provider)))
      .when(!!ui.newProvider, d => d.child(folderButton(ui, c)))
      .when(!ui.newProvider && ui.width > 730, d => d.child(text("Start a new session when you save.").text_color(c.muted).text_size(12))))
    .child(row().h(42).gap(12).child(div().w(100).text_color(c.muted).child("Sessions")).child(search(ui, c))
      .child(text(ui.loading ? "Loading history…" : number(ui.chosen.size, "selected session")).text_color(c.muted)))
    .child(list.children(ui.choices.map(n => {
      const chosen = ui.chosen.has(n.id);
      return row().id("pick-" + n.id).h(53).gap(12).px(10).rounded(6)
        .when(chosen, d => d.bg(c.selected)).hover(d => d.bg(c.hover)).cursor_pointer()
        .on_click((_, cx) => ui.toggle(n, cx))
        .child(div().size(17).rounded(4).border_1().border_color(chosen ? c.accent : c.input)
          .when(chosen, d => d.bg(c.accent).child(icon("check", c.accent_foreground, 15))))
        .child(text(n.provider).w(76).text_size(12).text_color(n.provider === "Claude" ? c.orange : c.blue))
        .child(v_flex().gap(3).flex_1().min_w(0).child(text(n.title).font_medium())
          .child(text([n.branch || basename(n.cwd), n.helper ? "Helper" : "", n.unavailable ? "Unavailable" : "",
            n.outputs.length ? number(n.outputs.length, "artifact") : ""].filter(Boolean).join("  ·  ")).text_size(11.5).text_color(c.muted)))
        .when(!!n.address, d => d.child(activity(c, statusOf([n]))))
        .child(text(when(n.time)).w(58).text_color(c.muted).text_size(12));
    })).when(!ui.loading && !ui.choices.length, d => d.child(div().p(20).text_color(c.muted)
      .child("No sessions found. You can create an empty Strand and start a session inside it."))))
    .child(row().gap(10).h(40)
      .when(ui.editing, d => d.child(button(c, "remove", ui.confirmRemove ? "Remove Strand only" : "Remove…", cx => {
        if (ui.confirmRemove) ui.save(g, cx, cx => ui.home(cx), true);
        else ui.confirmRemove = true;
      }).tooltip("Keep all sessions and files")))
      .when(ui.width > 760, d => d.child(text("Selecting a session includes its helpers.").text_color(c.muted).text_size(12)))
      .child(filler())
      .child(button(c, "cancel", "Cancel", cx => ui.editing ? ui.pageTo("board", cx) : ui.newChildOf ? ui.open(ui.newChildOf, cx) : ui.home(cx)))
      .child(button(c, "save", ui.newProvider ? "Save and start " + ui.newProvider : ui.editing ? "Save changes" : "Create Strand", cx => ui.submit(cx), true).opacity(active ? 1 : 0.45)));
}

function toolbar(ui, c) {
  const n = ui.model.sessions.get(ui.source) || ui.childCards.find(card => card.id === ui.source);
  const tests = testBoard(ui.graph.members);
  let bar = row().h(48).px(15).gap(6).border_b_1().border_color(c.border);
  if (ui.linking) return bar.child(icon("graph", c.blue))
    .child(text(n ? "Link from “" + n.title + "” to a session or Strand." : "Choose a source, then a receiving session or Strand.").flex_1())
    .child(button(c, "stop-link", "Cancel", () => { ui.linking = false; ui.source = null; ui.note = ""; }));
  return bar.child(h_flex().id("kinds").flex_1().min_w(0).overflow_x_scroll().gap(5)
    .children(Object.entries(TYPES).map(([id, label]) =>
      button(c, "kind-" + id, tests && id === "all" ? "Tests  " + ui.graph.members.length : label + "  " + ui.filtered.counts[id], () => {
        ui.kind = ui.kind === id ? "all" : id;
        ui.resetView();
      }, ui.kind === id, id === "all" || ui.width < 1240 ? null : id))))
    .when(!tests && !!ui.filtered.results.length, d => d.child(button(c, "outputs", "Outputs", () => {
      ui.outputMode = !ui.showOutputs;
      ui.view = null;
    }, ui.showOutputs).tooltip("Show or hide output cards on the canvas")))
    .when(!!ui.model.edges.length, d => d.child(button(c, "fold", ui.folded.size ? "Expand" : "Fold", cx => {
      clear(ui, cx); ui.toggleFold();
    }).tooltip("Collapse or expand upstream sessions")))
    .child(button(c, "link", "Link", cx => { clear(ui, cx); ui.linking = true; }, false, "graph"))
    .child(button(c, "launch", "Session", () => ui.startMenu(), false, "plus").tooltip("Start Codex or Claude"))
    .child(button(c, "rail", "", () => { ui.railHidden = !ui.railHidden; ui.activityKind = null; }, false, "sidebar").tooltip("Toggle artifacts"));
}

function canvas(ui, c) {
  const el = div().id("surface").relative().flex_1().min_h(0).min_w(0).overflow_hidden().bg(c.paper).cursor_grab()
    .on_size_change((s, cx) => {
      ui.size = { width: s.width / ui.scale, height: s.height / ui.scale };
      if (ui.pendingView) {
        ui.view = ui.pendingView;
        ui.pendingView = null;
      } else if (!ui.serverView || !ui.view) ui.fit(false);
      else if (ui.measureGraph) ui.fit(true);
      ui.measureGraph = false;
      cx.notify();
    })
    .on_mouse_down("left", (e, cx) => { ui.drag = { ...e.position, view: ui.view }; ui.handle.focus(); cx.notify(); })
    .on_window_mouse_move((e, cx) => {
      if (!ui.drag) return;
      if (e.pressed_button !== "left") { ui.drag = null; return; }
      const p = ui.drag;
      ui.view = { z: p.view.z, x: p.view.x + (e.position.x - p.x) / ui.scale, y: p.view.y + (e.position.y - p.y) / ui.scale };
      cx.notify();
    })
    .on_window_mouse_up("left", () => { ui.drag = null; })
    .on_pinch((e, cx) => { ui.zoom(1 + e.delta, e.local_position); cx.stop_propagation(); cx.notify(); })
    .on_scroll_wheel((e, cx) => {
      if (e.modifiers.platform || e.modifiers.control) ui.zoom(Math.exp(-e.delta.y / 290), e.local_position);
      else { ui.view.x += e.delta.x; ui.view.y += e.delta.y; }
      cx.stop_propagation();
      cx.notify();
    }).children(drawing(ui, c));
  if (!ui.scene.placed.size) {
    const blank = !ui.graph.members.length;
    return el.child(v_flex().absolute().size_full().items_center().justify_center().gap(12).text_color(c.ink)
      .child(icon(blank ? "graph" : "search", c.soft, 32))
      .child(div().font_semibold().text_size(16).child(blank ? "Add the first session" : "No matching sessions"))
      .child(button(c, "empty", blank ? "Choose sessions" : "Reset filters", cx => blank ? ui.edit(ui.graph, cx) : clear(ui, cx), true)));
  }
  return el;
}

function rail(ui, c) {
  const owner = ui.model.sessions.get(ui.owner) || (ui.owner && ui.controller?.id === ui.owner ? ui.controller : null);
  const items = owner ? ui.model.artifacts.filter(a => owner.external || a.owners.includes(owner.id)) :
    ui.filtered.results.filter(a => !ui.targets || ui.targets.has(a.target));
  if (!owner && ui.graph.controller?.review) {
    const target = ui.graph.controller.review;
    items.sort((a, b) => Number(b.target === target) - Number(a.target === target));
  }
  if (owner?.review) items.sort((a, b) => Number(b.target === owner.review) - Number(a.target === owner.review));
  let box = v_flex().w(Math.min(366, Math.max(300, ui.width * 0.29))).min_h(0).flex_none()
    .border_l_1().border_color(c.border).bg(c.surface)
    .child(row().h(46).px(14).gap(8).border_b_1().border_color(c.border)
      .child(text(owner?.title || (ui.targets ? "Linked artifacts" : "Artifacts")).flex_1().font_semibold().text_size(14))
      .when(!ui.reader, d => d.child(text(String(items.length)).text_color(c.muted)))
      .when(!!owner || !!ui.targets, d => d.child(button(c, "all-files", "", () => {
        ui.reader = ui.owner = ui.targets = ui.highlight = null;
        ui.scroll.scroll_to_item(0);
      }, false, "x"))));
  // The server's global search, the same results as Command-K and amy find.
  if (!owner && ui.found?.length && ui.input.value()) {
    box = box.child(row().h(29).px(12).text_size(12).font_semibold().text_color(c.muted).child("Amythest search   " + ui.found.length))
      .child(v_flex().id("found").max_h(232).overflow_y_scrollbar().border_b_1().border_color(c.border)
        .children(ui.found.slice(0, 20).map((h, i) => {
          const where = h.kind === "bead" ? [h.project, h.bead].filter(Boolean).join(" / ") : h.kind === "work" ? [h.project, h.work_kind].filter(Boolean).join(" · ") : h.slug;
          return row().id("found-" + i).h(46).px(12).gap(8).cursor_pointer().hover(d => d.bg(c.hover))
            .on_click((_, cx) => cx.open_url(h.href)).tooltip(h.href)
            .child(v_flex().flex_1().min_w(0).gap(2)
              .child(text(h.title).font_semibold().text_size(12.5))
              .child(text([h.kind, where].filter(Boolean).join(" · ")).text_color(c.muted).text_size(11)));
        })));
  }
  if (owner?.bead && !owner.external) {
    const [kind, reason] = beadActivity(owner);
    if (activityNames[kind]) box = box.child(row().h(30).px(14).gap(7).bg(c.raised)
      .child(div().size(7).rounded_full().bg(activityInk(c, kind)))
      .child(text(reason).text_color(activityInk(c, kind)).font_medium().text_size(12).tooltip(reason)));
  }
  if (owner && !owner.queued && !isTest(owner)) {
    box = box.child(row().h(46).gap(7).px(10)
      .child(button(c, "review", "Open review", cx => ui.review(owner, cx), true, "review").tooltip(owner.review || "Automatic status and artifacts"))
      .child(button(c, "jump", jumpLabel(owner),
        cx => ui.jump(owner, cx), false, "terminal")));
    if (owner.review) box = box.child(row().h(35).px(10).gap(6)
      .child(button(c, "summary", "Overview", cx => ui.review(owner, cx, true)).h(25))
      .child(text(basename(owner.review)).flex_1().text_size(12).text_color(c.muted)));
  }
  if (owner) box = box.child(row().px(10).gap(6).h(44)
    .child(button(c, "attach", "File", cx => {
      const g = ui.graph.id;
      cx.spawn(async cx => {
        try {
          const paths = await pickFiles({ multiple: true, prompt: "Attach" });
          if (paths?.length && g === ui.graph?.id) ui.attach(owner, paths, cx);
        } catch (e) { ui.note = e.message; cx.notify(); }
      });
    }, false, "plus"))
    .child(button(c, "paste-link", "Paste link", cx => ui.pasteLink(owner, cx))
      .tooltip("Attach a Strand artifact, GitHub PR or GitLab merge request"))
    .when(!owner.external, d => d.child(button(c, "branch", "Branch", () => ui.startMenu(), false, "graph"))));
  if (owner && !owner.external) {
    box = box.child(row().h(38).px(10).gap(6)
      .child(button(c, "inputs", "Inputs  " + owner.inputs.length, () => ui.dependencies(owner)))
      .when(!!owner.bead && !owner.queued, d => d.child(button(c, "bead", owner.beadStatus === "closed" ? "Reopen" : isTest(owner) ? "Mark done" : "Close bead",
        cx => ui.changeStatus(owner, cx)).tooltip(owner.bead + " · Closing can start waiting sessions")))
      .when(!!owner.inputs.length, d => d.child(button(c, "copy-in", "Copy", cx => {
        cx.write_to_clipboard(owner.inputs.map(i => i.target).join("\n"));
        ui.note = "Copied input references";
      }).tooltip("Copy input references"))));
    if (owner.bead) box = box.child(row().h(30).px(12).text_size(11).text_color(c.muted)
      .child(text(owner.bead + "   ·   " + owner.beadStatus + (owner.queued ? "   ·   Queued" : ""))));
  }
  if (owner?.handoffs?.length) {
    box = box.child(v_flex().id("gates").max_h(124).overflow_y_scrollbar().px(12).gap(6).py(8).bg(c.raised)
      .children(owner.handoffs.map(f => v_flex().gap(2).tooltip(f.reason)
        .child(text((f.ready ? "Ready · " : "Waiting · ") + f.label).text_size(12).font_medium().text_color(f.ready ? c.mint : c.graphInk))
        .child(text(f.reason + " · " + number(f.count, "artifact")).text_color(c.muted).text_size(11)))));
  }
  if (isTest(owner)) {
    box = box.child(v_flex().id("procedure-" + owner.id).max_h(245).overflow_y_scrollbar().px(14).py(12)
      .gap(7).bg(c.raised).text_size(13)
      .child(div().font_semibold().child(owner.title))
      .children((owner.prompt || "").split("\n").map(line => div().child(line))));
  }
  if (ui.reader) return box.child(div().id("reply-" + owner.id).flex_1().min_h(0).overflow_y_scrollbar().p(15).text_size(13).child(ui.reader));
  if (owner?.inputs.length) {
    box = box.child(v_flex().id("received").max_h(147).overflow_y_scrollbar().px(12).gap(4).py(6).bg(c.raised)
      .children(owner.inputs.map((item, index) => row().id("received-" + index).gap(7).h(25).cursor_pointer()
        .on_click((_, cx) => ui.openFile(item, cx)).tooltip(item.target)
        .child(icon(item.kind, c[item.kind], 14)).child(text(item.title).text_size(12)))));
  }
  if (owner) box = box.child(row().h(29).px(12).text_size(12).font_semibold().text_color(c.muted)
    .child((owner.external ? "Strand artifacts" : isTest(owner) ? "Test artifacts" : "Session artifacts") + "   " + items.length));
  if (!items.length) return box.child(v_flex().px(18).py(26).gap(10).text_color(c.muted)
    .child(text(ui.loading ? "Looking for artifacts…" : "No matching artifacts").font_medium())
    .child(div().text_size(12).child("Drop a file on a session, or right-click the session to attach a file or PR.")));
  const rows = [];
  const page = ui.artifactLimit || 60;
  for (let i = 0; i < Math.min(items.length, page); i++) {
    const a = items[i], ink = c[a.kind];
    const owners = a.owners.map(id => ui.model.sessions.get(id)?.title || ui.catalog.sessions.get(id)?.title || ui.graph.priorControllers?.find(m => m.id === id)?.title).filter(Boolean);
    const source = (a.attached.length ? "Attached" : "Linked") + " · " + owners[0] + (owners.length > 1 ? " +" + (owners.length - 1) : "");
    const link = strandArtifactLink(a.target);
    const path = link?.source || a.target.split("/").slice(a.kind === "pr" ? 3 : -3).join("/");
    const published = ui.graph.published?.includes(a.target);
    rows.push(row().id("item-" + i).h(81).px(12).gap(9).border_b_1().border_color(c.border)
      .when(a.target === ui.highlight, d => d.bg(c.selected)).hover(d => d.bg(c.hover)).cursor_pointer()
      .on_click((_, cx) => ui.openFile(a, cx)).tooltip(a.target + "\n" + owners.join(" · "))
      .child(icon(a.kind, ink, 17))
      .child(v_flex().flex_1().min_w(0).gap(4).child(text(link ? (link.goal ? "Open report · " : "Preview · ") + link.name : a.title).font_semibold())
        .child(text(a.snippet || path).text_color(a.snippet ? c.blue : c.muted).text_size(11.5))
        .child(row().gap(4).child(text(source).flex_1().text_color(c.muted).text_size(11))
          .when(!!link && /\.html?$/i.test(link.name), d => d.child(copyLink(c, "item-" + i, link.preview)))))
      .when(!!link, d => d.child(button(c, "raw-" + i, "Raw", cx => cx.open_url(link.raw)).px(5).h(25).tooltip(link.raw)))
      .when(!!ui.graph.parentId, d => d.child(button(c, "publish-" + i, published ? "Shared" : "Share",
        cx => ui.share(a, cx), !!published).px(5).h(25).tooltip(published ? "Remove from local handoffs" : "Publish locally for Strand handoffs")))
      .when(!!owner && !isTest(owner) && a.target.startsWith("/") && a.kind === "review" && a.owners.includes(owner.id), d =>
        d.child(button(c, "pin-" + i, owner.review === a.target ? "Pinned" : "Pin",
          cx => ui.pin(owner, owner.review === a.target ? null : a, cx), owner.review === a.target)
          .px(6).h(25).tooltip(owner.review === a.target ? "Use the automatic review" : "Set as the session review")))
      .when(!owner, d => d.child(button(c, "locate-" + i, "", cx => ui.locate(a, cx), false, "locate").px(5).tooltip("Show in graph")))
      .when(!!owner && owner.review !== a.target && a.attached.includes(owner.id), d => d.child(button(c, "detach-" + i, "", cx => {
        ui.save({ ...ui.graph, files: ui.graph.files.filter(f => f.owner !== owner.id || f.target !== a.target) }, cx);
      }, false, "x").px(4).tooltip("Remove attachment without deleting the file"))));
  }
  if (items.length > page) rows.push(button(c, "more-items", "Show more artifacts", () => { ui.artifactLimit = page + 60; }));
  return box.child(v_flex().id("artifacts").flex_1().min_h(0).overflow_y_scrollbar().track_scroll(ui.scroll).children(rows));
}

function dependencies(ui, c) {
  const { target, choices, provider, sources, expanded, gates, entry } = ui.plan;
  const fresh = !target || target.queued;
  const pending = sources.filter(n => choices.has(n.id) && (n.workgraph ? !gateReady(n.workgraph, gates.get(n.id)) : n.beadStatus !== "closed")).length;
  const action = target ? "Save dependencies" : pending ? "Queue " + provider : "Start " + provider;
  const input = field => Input.new(field).h(36).flex_1().px(10).rounded(7).border_1().border_color(c.input)
    .bg(c.background).text_color(c.foreground).text_size(13);
  const check = on => div().size(17).flex_none().rounded(4).border_1().border_color(on ? c.accent : c.input)
    .when(on, d => d.bg(c.accent).child(icon("check", c.accent_foreground, 15)));
  let box = v_flex().flex_1().min_h(0).px(25).py(19).gap(13);
  if (target?.workgraph) box = box.child(text("Receiving task in " + target.title).font_semibold())
    .child(h_flex().id("entry").h(38).gap(6).overflow_x_scroll().children(target.workgraph.members.map(m =>
      button(c, "entry-" + m.bead, m.title, cx => ui.dependencies(target, ui.plan.first, m.bead), entry === m.bead))));
  if (fresh) box = box.child(row().gap(8)
    .children(["Codex", "Claude"].map(p => button(c, "provider-" + p, p, () => { ui.plan.provider = p; }, p === provider)))
    .child(input(ui.taskTitle)).child(folderButton(ui, c)))
    .child(row().gap(12).child(input(ui.prompt)));
  box = box.child(row().gap(12).h(32).child(text("Prerequisites").font_semibold().text_size(16))
    .child(text(fresh ? "Starts once every selected condition is met." : "Update the receiving task without restarting it.").text_color(c.muted).flex_1())
    .child(button(c, "choose-all", "All sources", () => { for (const n of sources) if (!choices.has(n.id)) choices.set(n.id, null); }))
    .child(button(c, "choose-none", "Clear", () => choices.clear())));
  if (target?.problem) box = box.child(text(target.problem).text_color(c.orange));
  const rows = [];
  for (const n of sources) {
    const checked = choices.has(n.id), rule = choices.get(n.id);
    const all = rule === null, show = expanded.has(n.id);
    const gate = gates.get(n.id);
    const items = n.workgraph ? n.workgraph._published || [] : ui.model.artifacts.filter(a => a.owners.includes(n.id));
    const selected = all ? items.length : rule?.size || 0;
    const toggle = () => { if (checked) choices.delete(n.id); else choices.set(n.id, null); };
    const reveal = () => { if (show) expanded.delete(n.id); else expanded.add(n.id); };
    rows.push(row().id("dep-" + n.id).h(56).px(13).gap(11).rounded(7).bg(checked ? c.selected : c.raised)
      .hover(d => d.bg(c.hover)).cursor_pointer().on_click((_, cx) => { toggle(); cx.notify(); })
      .child(check(checked)).child(v_flex().flex_1().min_w(0).gap(3)
        .child(text(n.title).font_medium())
        .child(text(n.workgraph ? "Strand   ·   " + n.activity.label + "   ·   " + items.length + " published" : [n.provider, n.bead, n.beadStatus === "closed" ? "Closed" : n.queued ? "Queued" : "Open"].filter(Boolean).join("   ·   ")).text_size(11.5).text_color(c.muted)))
      .when(checked, d => d.child(button(c, "all-" + n.id, "All", () => choices.set(n.id, null), all)
        .tooltip("Import all outputs available when this session starts"))
        .child(button(c, "select-" + n.id, "Pick" + (!all && selected ? "  " + selected : ""), () => {
          if (all) choices.set(n.id, new Set());
          expanded.add(n.id);
        }, !all && selected > 0))
        .child(button(c, "wait-" + n.id, "Wait only", () => choices.set(n.id, new Set()), !all && !selected)))
      .child(button(c, "reveal-" + n.id, (show ? "▾  " : "▸  ") + number(items.length, "artifact"), reveal).w(116)));
    if (checked && n.workgraph) {
      const ready = gateReady(n.workgraph, gate);
      rows.push(row().h(44).pl(42).gap(7).child(text("Wait for").text_color(c.muted))
        .children([["approval","Approval"], ["complete","All tasks closed"], ["milestone","Milestones"]].map(([id, label]) =>
          button(c, id + n.id, label, () => { gate.gate = id; }, gate.gate === id)))
        .child(text(ready ? "Ready" : "Pending").text_color(ready ? c.mint : c.muted)));
      if (gate.gate === "milestone") for (const m of n.workgraph.members) {
        const selected = gate.beads.includes(m.bead);
        rows.push(row().id("milestone-" + n.id + m.bead).h(34).pl(58).gap(9).cursor_pointer()
          .on_click((_, cx) => { gate.beads = selected ? gate.beads.filter(b => b !== m.bead) : [...gate.beads, m.bead]; cx.notify(); })
          .child(check(selected)).child(text(m.title).flex_1()).child(text(m.beadStatus).text_color(c.muted)));
      }
    }
    if (!show) continue;
    if (!items.length) rows.push(row().h(34).pl(45).text_color(c.muted).child("No outputs yet. All includes anything produced before launch."));
    for (const [i, a] of items.entries()) {
      const on = all || !!rule?.has(a.target);
      rows.push(row().id("import-" + n.id + "-" + i).h(44).pl(44).pr(14).gap(10).rounded(5)
        .hover(d => d.bg(c.hover)).cursor_pointer().tooltip(a.target)
        .on_click((_, cx) => {
          const next = all ? new Set(items.map(i => i.target)) : new Set(rule || []);
          if (on) next.delete(a.target); else next.add(a.target);
          choices.set(n.id, next);
          cx.notify();
        })
        .child(check(on)).child(icon(a.kind, c[a.kind], 16)).child(text(a.title).flex_1().font_medium())
        .child(text(a.target.split("/").slice(-3).join("/")).max_w(ui.width * 0.42).text_size(11.5).text_color(c.muted)));
    }
  }
  if (!rows.length) rows.push(text("No earlier sessions are available in this graph.").text_color(c.muted).p(18));
  return box.child(v_flex().id("dependencies").flex_1().min_h(0).overflow_y_scrollbar().gap(5).children(rows))
    .child(row().h(44).gap(10).border_t_1().border_color(c.border).pt(12)
      .child(text(choices.size + " selected   ·   " + (pending ? pending + " open" : "No open prerequisites")).text_color(c.muted).flex_1())
      .child(button(c, "cancel-plan", "Cancel", () => { ui.plan = null; ui.error = ""; }))
      .child(button(c, "apply-plan", ui.saving ? "Saving…" : action, cx => ui.applyDependencies(cx), true)));
}

function graphBar(ui, c) {
  const n = ui.controller;
  let bar = row().h(47).px(15).gap(8).border_b_1().border_color(c.border);
  if (ui.returnToServer?.graph === ui.graph.id)
    bar = bar.child(button(c, "back-server", "←  " + ui.returnToServer.project, cx => ui.back(cx)));
  else if (ui.parents.length) bar = bar.child(button(c, "back-up", "←  " + ui.parents[0].name, cx => ui.back(cx))
    .max_w(ui.width * 0.28).tooltip("Back to " + ui.parents[0].name));
  if (n) {
    bar = bar.child(row().id("controller").flex_1().min_w(0).gap(8).h(32).rounded(5).cursor_pointer()
      .hover(d => d.bg(c.hover)).tooltip("Show controller and artifacts")
      .on_click((_, cx) => ui.inspect(n, cx))
      .child(icon("terminal", c.blue, 16))
      .child(div().text_size(12).text_color(c.muted).child("Controller"))
      .child(text(n.title).font_semibold())
      .when(!!n.address, d => d.child(div().size(7).rounded_full().bg(n.status === "blocked" ? c.orange : c.mint)))
      .when(!!n.address && ui.width > 980, d => d.child(text(n.status === "working" ? "Working" :
        n.status === "blocked" ? "Needs you" : "Live").text_size(12).text_color(c.muted))))
      .child(button(c, "controller-review", "Open review", cx => ui.review(n, cx), false, "review"))
      .child(button(c, "controller-jump", jumpLabel(n), cx => ui.jump(n, cx), false, "terminal"));
  } else bar = bar.child(text("Choose a controlling session").text_color(c.muted).flex_1());
  return bar.child(button(c, "organize", "Organize", cx => ui.manage(cx), false, "graph").tooltip("Set the controller or nest Strands"));
}

function nested(ui, c) {
  return h_flex().id("nested-graphs").h(62).px(15).gap(10).items_center().overflow_x_scroll().border_b_1().border_color(c.border)
    .child(text("Strands").text_color(c.muted).text_size(12))
    .children(ui.childCards.map(n => row().id("child-" + n.workgraph.id).px(12).gap(10).h(44).rounded(7).border_1().border_color(c.border)
      .bg(c.raised).hover(d => d.border_color(c.blue)).cursor_pointer().on_click((_, cx) => ui.choose(n, cx))
      .child(icon("graph", c.blue, 18)).child(text(n.title).font_semibold().max_w(340))
      .child(activity(c, n.activity)).child(icon("chevron-right", c.dim))));
}

function organize(ui, c) {
  const g = ui.graph;
  const candidates = ui.graphs.filter(n => n.id !== g.id && n.space === g.space &&
    !ancestors(ui.graphs, g).some(a => a.id === n.id));
  const item = (id, label, detail, action, chosen, iconName) => row().id(id).h(54).px(12).gap(12).rounded(6)
    .when(chosen, d => d.bg(c.selected)).hover(d => d.bg(c.hover)).cursor_pointer()
    .on_click((_, cx) => action(cx)).child(icon(iconName, c.blue, 17))
    .child(v_flex().flex_1().min_w(0).gap(3).child(text(label).font_medium()).child(text(detail).text_size(12).text_color(c.muted)))
    .child(icon(chosen ? "check" : "chevron-right", c.blue, 16));
  const heading = label => div().text_size(16).font_semibold().child(label);
  return v_flex().flex_1().min_h(0).gap(14).px(24).py(20)
    .when(!!g.parentId, d => d.child(row().gap(10)
      .child(heading("Handoff")).child(text(number(g.published?.length || 0, "published output") + " · Use Share in the artifact list").text_color(c.muted).flex_1())
      .child(button(c, "approval", g._approved ? "Revoke approval" : ui.confirmApproval === g.version ? "Confirm approval" : "Approve handoff",
        cx => ui.approve(cx), ui.confirmApproval === g.version).tooltip("Approving can start waiting sessions"))))
    .child(row().gap(10).child(heading("Inside this Strand")).child(filler())
      .when(!!g.parentId, d => d.child(button(c, "unnest", "Move to top level", cx => ui.nest(g, null, cx))))
      .child(button(c, "create-child", "New Strand", cx => {
        ui.edit({ id: Date.now().toString(36), space: g.space, spaceName: g.spaceName, root: g.root, machine: g.machine,
          parentId: g.id, members: [], files: [], links: [] }, cx);
        ui.editing = false;
        ui.newChildOf = g;
        ui.chosen.clear();
        ui.refresh(cx);
      }, false, "plus")))
    .when(!!g._flowStates?.length, d => d.child(v_flex().id("handoffs").max_h(148).overflow_y_scrollbar().gap(4)
      .children(g._flowStates.map((f, i) => row().h(32).gap(10).child(text(f.ready ? "Ready" : "Waiting").w(60).text_color(f.ready ? c.mint : c.graphInk))
        .child(text(f.label + " → " + f.destination).flex_1()).child(text(f.reason).max_w(210).text_color(c.muted).tooltip(f.reason))
        .child(button(c, "edit-flow-" + i, "Edit", cx => ui.editFlow(g.flows[i], cx)))))))
    .child(v_flex().id("available-graphs").min_h(0).max_h(185).overflow_y_scrollbar().gap(3)
      .when(!candidates.length, d => d.child(text("No other eligible Strands in this space.").text_color(c.muted)))
      .children(candidates.map(n => {
        const inside = n.parentId === g.id;
        const prior = ui.graphs.find(p => p.id === n.parentId);
        return item("nest-" + n.id, n.name, inside ? "Nested here · click to move to top level" :
          prior ? "Move here from " + prior.name : "Add to this Strand", cx => ui.nest(n, inside ? null : g, cx), inside, "graph");
      })))
    .child(row().gap(12).child(heading("Controlling session")).child(text("Select a session from this space").text_color(c.muted)))
    .child(v_flex().id("controllers").flex_1().min_h(0).overflow_y_scrollbar().gap(3)
      .children(ui.controllers.map(n => item("root-" + n.id, n.title,
        [n.provider, n.address ? "Live · " + n.address : "Saved", basename(n.cwd)].join("   /   "),
        cx => ui.setController(n, cx), ui.controller?.id === n.id, "terminal"))))
    .child(row().child(filler()).child(button(c, "organize-back", "Done", () => { ui.organize = false; }, true)));
}

function board(ui, c) {
  if (ui.organize) return organize(ui, c);
  if (ui.plan) return dependencies(ui, c);
  const count = ui.filtered.nodes.length;
  const checks = ui.filtered.nodes.filter(isTest).length;
  const totals = [count > checks && number(count - checks, "session"), checks > 0 && number(checks, "test"),
    ui.childCards.length > 0 && number(ui.childCards.length, "Strand")].filter(Boolean).join("  ·  ");
  const tests = testBoard(ui.graph.members);
  const showSide = !!ui.activityKind || (!ui.railHidden && (ui.width > 580 || !!ui.owner));
  return v_flex().flex_1().min_h(0).child(activityBar(ui, c)).child(graphBar(ui, c))
    .when(ui.childCards.length > 0, d => d.child(nested(ui, c))).child(toolbar(ui, c))
    .child(h_flex().flex_1().min_h(0).items_stretch()
      .when(ui.width > 580 || !showSide, d => d.child(canvas(ui, c)))
      .when(showSide, d => d.child(ui.activityKind ? activityRail(ui, c) : rail(ui, c))))
    .child(row().h(46).px(14).gap(6).border_t_1().border_color(c.border)
      .child(button(c, "out", "", () => ui.zoom(0.82), false, "minus"))
      .child(button(c, "reset", Math.round(100 * ui.view.z) + "%", () => ui.fit(false)).tooltip("Reset view"))
      .child(button(c, "in", "", () => ui.zoom(1.22), false, "plus"))
      .child(button(c, "fit", "Fit", () => ui.fit(true)))
      .child(text(ui.note || (ui.loading ? "Loading local history…" : tests ? "Click a test for steps and evidence   ·   Mark done after verifying the result" : "Click a session to review its work or jump into Herdr"))
        .flex_1().text_color(ui.note ? c.foreground : c.muted).text_size(11.5).ml(8))
      .child(text((ui.graph.spaceName || "") + "   /   " + totals).text_color(c.muted).text_size(12)));
}

function drawingRail(ui, c) {
  const { node, loading, items, error, snapshot, related } = ui.canvasPanel;
  const body = v_flex().min_h(0).border_l_1().border_color(c.border).bg(c.surface)
    .when(ui.width > 580, d => d.w(332).flex_none()).when(ui.width <= 580, d => d.flex_1())
    .child(row().px(14).h(46).gap(9).border_b_1().border_color(c.border)
      .when(!!node, d => d.child(button(c, "canvas-back", "← Beads", cx => ui.pickDrawing(cx))))
      .child(text("Canvas").font_semibold().flex_1())
      .child(button(c, "canvas-close", "", () => { ui.canvasPanel = null; }, false, "x")));
  const list = v_flex().id("bead-canvases").flex_1().min_h(0).overflow_y_scrollbar().gap(9).p(14);
  if (!node) return body.child(list.child(text("Select a bead to see its drawings.").text_color(c.muted))
    .children(ui.serverView.nodes.filter(n => !n.child).map(n => row().id("canvas-for-" + n.id)
      .cursor_pointer().h(44).px(10).rounded(6).bg(c.raised).hover(d => d.bg(c.hover))
      .tooltip(n.title).on_click((_, cx) => ui.pickDrawing(cx, n, "single"))
      .child(text(n.title).flex_1()).child(icon("chevron-right", c.muted, 14)))));
  return body.child(list.child(text(node.title).font_semibold().tooltip(node.title))
    .child(button(c, "canvas-bead", "View bead ↗", cx => ui.openServerURL(node.href, cx)))
    .when(loading, d => d.child(text("Checking drawings…").text_color(c.muted)))
    .when(!!error, d => d.child(div().child(error).text_color(c.orange)))
    .when(snapshot, d => d.child(div().child("This published snapshot has no live Canvas connection. View the bead for drawing links or open the Canvas library.").text_color(c.muted))
      .children(related.map((ref, i) => button(c, "canvas-related-" + i, "View card in " + ref.project + " ↗",
        cx => ui.openServerURL(ref.href, cx))))
      .child(button(c, "canvas-library", "Open Canvas library ↗", cx => ui.openServerURL(ui.remote.base.slice(0,-"/kanban".length) + "/canvas/", cx))))
    .when(!!items && !loading && !snapshot && !error && ui.remote.nodes.find(n => n.id === node.id)?.column !== "done",
      d => d.child(button(c, "new-drawing", "New canvas", cx => ui.newDrawing(cx), !items.length)))
    .when(items?.length === 0 && !error && !snapshot, d => d.child(div().child("No drawings attached to this bead.").text_color(c.muted)))
    .children((items || []).map(item => v_flex().p(10).rounded(8).gap(8).border_1().border_color(c.border)
      .child(text(item.title).font_medium().tooltip(item.title))
      .child(text("Live r" + item.rev).text_color(c.muted).text_size(12))
      .child(row().gap(8)
        .child(button(c, "pane-" + item.id, "Open in Herdr", cx => ui.pickDrawing(cx, node, item), true))
        .child(button(c, "editor-" + item.id, "Web editor ↗", cx => ui.pickDrawing(cx, node, item, true)))))));
}

function handoffRail(ui, c) {
  const { loading, error, routes, canConfirm, canConfigure } = ui.routesPanel;
  const note = label => div().child(label).text_size(12).text_color(c.muted);
  const done = r => r.milestones.filter(t => t.done).length;
  return v_flex().min_h(0).border_l_1().border_color(c.border).bg(c.surface)
    .when(ui.width > 580, d => d.w(352).flex_none()).when(ui.width <= 580, d => d.flex_1())
    .child(row().px(14).h(46).gap(8).border_b_1().border_color(c.border)
      .child(text("Handoffs").font_semibold()).child(text(routes ? String(routes.length) : "").text_color(c.muted).flex_1())
      .child(button(c, "handoffs-refresh", "", cx => ui.readHandoffs(cx), false, "refresh").tooltip("Read handoffs again"))
      .child(button(c, "handoffs-close", "", () => { ui.routesPanel = null; }, false, "x")))
    .child(v_flex().id("handoff-routes").flex_1().min_h(0).overflow_y_scrollbar().gap(9).p(14)
      .when(!!loading, d => d.child(note("Reading handoffs…")))
      .when(!!error, d => d.child(div().child(error).text_color(c.orange)))
      .when(routes?.length === 0, d => d.child(note("No handoffs in this Strand.")))
      .children((routes || []).map((r, i) => v_flex().id("handoff-" + i).p(10).rounded(8).gap(6).border_1().border_color(c.border).bg(c.raised)
        .child(text(r.source).font_semibold().tooltip(r.source))
        .child(text("→  " + r.receiver).font_medium().tooltip(r.receiver))
        .child(text("Opens on: " + r.label + (r.milestones.length ? " · " + done(r) + "/" + r.milestones.length + " done" : ""))
          .text_size(12).text_color(c.graphInk))
        .when(r.gate === "milestone" && !r.milestones.length, d => d.child(note("No milestone tasks chosen.")))
        .children(r.milestones.map(t => row().gap(7).h(22).tooltip(t.title)
          .child(icon(t.done ? "circle-check" : "clock", t.done ? c.mint : c.muted, 13))
          .child(text(t.title).text_size(12).flex_1())
          .child(text(t.done === null ? "Unknown" : t.done ? "Done" : "Open").text_size(11.5).text_color(c.muted))))
        .child(row().child(button(c, "handoff-web-" + i, (r.editable ? "Edit" : "Open") + " in Amythest ↗",
          cx => ui.openServerURL(r.href, cx))))))
      .when(!!routes, d => d.child(note("Read-only here. " + (!canConfigure ? "This sign-in can't change handoffs." :
        canConfirm ? "Changes are confirmed in the browser with your passkey." :
          "Changes need a passkey in the browser, and none is available for this sign-in.")))));
}

// Test steps and queued sessions have no terminal, only a Local Beads page.
const localOnly = m => m.provider === "Test" || !!m.queued;

function moveTargets(ui,c,bead) {
  const panel=v_flex().gap(5);
  if (!bead || bead.level==="area") return panel;
  const byID=new Map((ui.remote.destinations || []).map(n=>[n.id,n]));
  const parents=[...byID.values()].filter(n=>n.id!==bead.parent && childLevels(n.level).includes(bead.level));
  if (!parents.length) return panel;
  panel.child(button(c,"area-parent-"+bead.id,ui.moveBead===bead.id?"Cancel move":"Move…",cx=>{
    ui.moveBead=ui.moveBead===bead.id?null:bead.id;cx.notify();
  }));
  if (ui.moveBead===bead.id) for(const dest of parents) {
    const path=[dest.title];
    for (let p=byID.get(dest.parent);p && path.length<4;p=byID.get(p.parent)) path.unshift(p.title);
    const label = byID.get(bead.parent)?.parent===dest.id && bead.level==="task" ? "Remove from strand" : path.join(" / ");
    panel.child(button(c,"move-"+dest.id,label,cx=>{
      ui.moveBead=null;
      ui.areaWrite(cx,"move",["-bead",bead.id,"-parent",dest.id]);
    }));
  }
  return panel;
}

function decisionPanel(ui, c, bead) {
  const q = bead.request, panel = ui.beadPanel;
  const args = ["-bead", bead.id, "-request", q.id];
  const card = v_flex().gap(8).p(10).rounded(8).bg(c.raised)
    .child(div().text_size(12).text_color(c.muted).child("Requested by " + q.session))
    .child(div().font_semibold().child(q.question));
  if (q.report && /^[a-f0-9]{64}$/.test(q.report) && ui.remote.base)
    card.child(button(c, "request-report", "Open full report ↗",
      cx => ui.openServerURL(ui.remote.base + "/_report/" + q.report + ".html", cx)));
  if (q.seen_by) card.child(div().text_color(c.muted).child("Acknowledged by " + q.seen_by));
  if (q.state !== "pending") {
    card.child(div().font_semibold().child(q.state === "approved" ? "Approved · " + q.options[q.choice-1] :
      q.state === "changes" ? "Changes requested" : "Withdrawn"));
    if (q.note) card.child(div().child(q.note));
    card.child(div().text_size(12).child(q.by + " · " + q.at));
    if (q.state !== "withdrawn") card.child(div().text_color(c.muted)
      .child(q.received_at ? "Received · " + q.received_at : "Awaiting delivery"));
    return card;
  }
  if (!q.seen_by) card.child(button(c,"request-ack","Acknowledge",cx=>ui.areaWrite(cx,"ack",args))
    .tooltip("Mark as seen and leave the request open"));
  q.options.forEach((option, i) => {
    const chosen = panel.choice === i+1;
    card.child(div().id("request-option-"+i).p(8).rounded(6).cursor_pointer()
      .bg(chosen ? c.selected : c.surface).child((chosen ? "● " : "○ ") + option)
      .on_click((_,cx)=>{ panel.choice = i+1; cx.notify(); }));
  });
  const note = panel.response.value().trim();
  card.child(Input.new(panel.response).h(32).text_color(c.foreground));
  if (panel.choice) card.child(button(c,"request-approve",q.options.length===1 ? "Approve" : "Approve choice",
    cx=>ui.areaWrite(cx,"decide",[...args,"-kind","approve","-choice",String(panel.choice),"-text",note]),true));
  if (note) card.child(button(c,"request-changes","Request changes",
    cx=>ui.areaWrite(cx,"decide",[...args,"-kind","changes","-text",note])));
  return card;
}

function manualActions(ui,c,bead) {
  const panel=ui.beadPanel, state=panel.deletion;
  const box=v_flex().gap(7);
  const action=bead.status==="closed"?"reopen":"close";
  if (!state) {
    if (bead.manual_reason) box.child(div().text_color(c.muted).child(bead.manual_reason));
    else box.child(button(c,"manual-"+action,action==="close"?"Close bead":"Reopen bead",
      cx=>ui.areaWrite(cx,action,["-bead",bead.id])));
    if (bead.level!=="area") box.child(button(c,"delete-bead","Delete bead…",cx=>ui.previewDelete(cx)).text_color(c.orange));
    return box;
  }
  const plan=state.plan;
  box.child(button(c,"delete-cancel","Cancel",()=>{panel.deletion=null;}));
  if (!plan) return box.child(div().child(state.error||"Checking affected beads…"));
  const count=number(plan.items.length,"bead");
  box.child(div().font_semibold().text_color(c.orange).child(plan.reason?"Deletion blocked":"Delete "+count+"?"));
  if (plan.reason) box.children(plan.reason.split("\n").map(reason=>div().text_color(c.orange).child(reason)));
  if (bead.level!=="task") box.child(button(c,"delete-cascade",state.cascade?"✓ Cascade delete":"Cascade delete",
    cx=>ui.previewDelete(cx,!state.cascade),state.cascade));
  const affected=item=>v_flex().gap(2).child(div().child(item.title)).child(div().text_size(11).text_color(c.muted).child(item.id));
  box.children(plan.items.map(affected));
  if (plan.moves?.length) {
    box.child(div().font_medium().child(plan.destination?"Move to "+plan.destination.title:"Keep these children"));
    box.children(plan.moves.map(affected));
    if (bead.level==="project") box.children((ui.remote.destinations||[])
      .filter(p=>p.parent===bead.parent && p.level==="project" && p.id!==bead.id)
      .map(p=>button(c,"keep-in-"+p.id,"Move to "+p.title,cx=>ui.previewDelete(cx,false,p.id),p.id===state.parent)));
  }
  if (plan.links?.length) box.child(div().font_medium().child("Links that would be removed"))
    .children(plan.links.map(link=>div().text_size(12).child(link)));
  if (!plan.reason && plan.confirm) box.child(div().child("This cannot be undone. Notes stay unchanged."))
    .child(button(c,"delete-confirm","Delete "+count,cx=>{
      if (panel===ui.beadPanel && state===panel.deletion && plan.revision===ui.remote.area_revision)
        ui.areaWrite(cx,"delete",[...state.args,"-confirm",plan.confirm]);
    }).text_color(c.orange));
  return box;
}

function beadRail(ui, c) {
  const {node, matches, files, loading, error, opening, reader} = ui.beadPanel;
  const bead = ui.remote?.area_revision && ui.remote.nodes.find(n => n.id === node.id);
  const held = bead && restrictedParent(new Map(ui.remote.nodes.map(n => [n.id,n])), bead.parent);
  const {kind, state, status} = displayStatus(node, ui.activity?.sessions, c);
  return v_flex().min_h(0).border_l_1().border_color(c.border).bg(c.surface)
    .when(ui.width > 580, d => d.w(340).flex_none()).when(ui.width <= 580, d => d.flex_1())
    .child(row().px(14).h(46).gap(8).border_b_1().border_color(c.border)
      .child(text(node.provider).font_semibold())
      .child(text(state).id("bead-status").text_color(status).flex_1()
        .when(kind === "working", d => d.tooltip("Amythest workflow · " + node.remoteState)))
      .child(button(c, "bead-close", "", () => { ui.beadPanel = null; }, false, "x")))
    .child(v_flex().id("selected-" + node.id).flex_1().min_h(0).overflow_y_scrollbar().gap(10).p(14)
      .child(div().child(node.title).font_semibold().text_size(16))
      .when(!!held, d=>d.child(div().text_color(c.muted).child("Read-only · "+restrictionText(held))))
      .when(!!bead?.request && !held, d=>d.child(decisionPanel(ui,c,bead)))
      .when(!!bead && !held && ui.remote.manual_actions && bead.request?.state!=="pending",d=>d.child(manualActions(ui,c,bead)))
      .when(!!bead && !held && !ui.remote.manual_actions,d=>d.child(div().text_color(c.muted).child("Manual close and delete need an updated client and area server.")))
      .when(!!bead && !ui.beadPanel.deletion && bead.request?.state!=="pending",d=>d
        .children((bead.note_backlinks||[]).map(note=>text("Linked from · "+note).text_color(c.muted)))
        .children(Object.entries(bead.repositories||{}).map(([r,m])=>text(r+" · "+m).text_color(c.muted)))
        .children((bead.notes||[]).map(note=>text("Note · "+note).text_color(c.muted))))
      .when(!!bead && !held && !ui.beadPanel.deletion && bead.request?.state!=="pending",d=>d
        .when(!!bead.claimable,d=>d.child(button(c,"area-claim",bead.restart?"Restart":"Claim",cx=>ui.areaWrite(cx,bead.restart?"restart":"claim",["-bead",node.id,"-session","herdr:"+ui.originSpace]))))
        .when(bead.status==="in_progress",d=>d.child(button(c,"area-release","Release",cx=>ui.areaWrite(cx,"release",["-bead",node.id]))))
        .when((bead.status==="review" && !ui.remote.manual_actions && !bead.review_only) || bead.status==="in_progress" || (bead.status==="open" && bead.review_only),d=>d.child(button(c,"area-review",bead.status==="review"?"Close as Done":"Send to Review",cx=>ui.areaWrite(cx,"status",["-bead",node.id,"-status",bead.status==="review"?"close":"done"]))))
        .child(moveTargets(ui,c,bead))
        .when(!!ui.remote.base,d=>d.child(button(c,"area-manage","Edit in Amythest ↗",cx=>ui.openServerURL(node.href,cx))))
        .when(bead.status!=="in_progress",d=>d.child(button(c,"area-discard","Discard",cx=>ui.areaWrite(cx,"status",["-bead",node.id,"-status","discard"])))))
      .when(loading, d => d.child(text("Checking local sessions…").text_color(c.muted)))
      .when(!loading && !matches.length, d => d.child(div().child(error || "No local session linked to this bead.").text_color(c.muted)))
      .children(matches.map((m, i) => v_flex().p(10).rounded(8).gap(8).bg(c.raised)
        .child(text([m.group, sessionLabel(ui.chatTarget(m))].filter(Boolean).join(" · ")).text_size(12).text_color(c.muted).tooltip(m.group))
        .child(div().child(m.title).font_medium())
        .when(ui.remoteOnly && localOnly(m), d => d.child(text("Not available without Local Beads").text_size(12).text_color(c.muted)))
        .when(!ui.remoteOnly || !localOnly(m), d => d.child(row().gap(6)
          .child(button(c, "session-" + i, opening === m.bead ? "Opening…" :
            m.provider === "Test" ? "View test steps" : m.queued ? "View queue" :
            ui.chatTarget(m).address ? "Jump to chat" : m.helper ? "Read replies" : "Resume chat",
            cx => ui.openChat(m, cx), true, "terminal"))
          .when(!ui.remoteOnly && !localOnly(m), d => d.child(button(c, "details-" + i, "Details",
            cx => ui.local(cx, m.graph, m))))))))
      .when(!!error && !!matches.length, d => d.child(div().child(error).text_color(c.orange)))
      .when(!!reader, d => d.child(div().child(reader).text_size(12)))
      .when(!!node.approvalPending, d => d.child(div().text_color(c.muted)
        .child("Open this bead in Amythest to check for a decision. Opening it leaves the request pending.")))
      .child(row().gap(8)
        .when(!!ui.remote.base,d=>d.child(button(c, "web-bead", node.approvalPending ? "Check review ↗" : "Open in Amythest ↗", cx => ui.openServerURL(node.href, cx))))
        .child(button(c, "bead-canvas", "Canvas", cx => ui.pickDrawing(cx, node, "single"))))
      .when(!!files.length, d => d.child(text("Artifacts · " + files.length).font_semibold()))
      .children(files.map((f,i) => outputRow(ui, c, f, "attached-" + i))));
}

function workspacePage(ui, c) {
  const { space, spaces, last, pairing, loading, opening, error } = ui.workspacePanel;
  const fact = (label, title, detail) => row().gap(14).items_start()
    .child(div().w(62).flex_none().text_color(c.muted).child(label))
    .child(v_flex().flex_1().min_w(0).gap(3).child(div().child(title).font_semibold().text_size(15))
      .child(text(detail).text_size(12).text_color(c.muted).tooltip(detail)));
  const note = label => div().child(label).text_color(c.muted);
  const body = v_flex().id("workspace-pairing").flex_1().min_h(0).overflow_y_scrollbar().p(24).gap(12)
    .when(!!loading, d => d.child(note("Reading the workspace picker…")))
    .when(!!error, d => d.child(div().child(error).text_color(c.orange)));
  if (!space && spaces) body
    .child(note("Herdr has no verified machine ID for the open workspace. Choose the exact one to read. This doesn't pair anything or move focus."))
    .children(spaces.map((s, i) => row().id("workspace-" + i).h(54).px(16).gap(12).rounded(9).bg(c.raised)
      .border_1().border_color(c.border).hover(d => d.border_color(c.blue)).cursor_pointer()
      .on_click((_, cx) => ui.readWorkspace(cx, s))
      .child(text(spaceLabel(s)).font_semibold().flex_1())
      .when(last?.machine === s.machine && last?.id === s.id, d => d.child(text("Last used on the web").text_size(12).text_color(c.muted)))
      .when(!s.online, d => d.child(text("Offline").text_size(12).text_color(c.muted)))
      .child(icon("chevron-right", c.muted))));
  if (pairing?.state === "none") body.child(note("No Strand is selected in this workspace. Choose one in Workspace on the Strand web page."));
  else if (pairing) {
    const moved = pairing.state === "moved";
    const notes = [pairing.pinned && "Default for new sessions here", pairing.launch && "Launches prefer this workspace",
      pairing.draft && "Private draft saved on the web"].filter(Boolean);
    body.child(fact("Strand", pairing.title, pairing.projectId + " / " + pairing.graph))
      .child(moved ? fact("Bead", pairing.bead.id, "No longer in this Strand. Choose another on the web.") :
        fact("Bead", pairing.bead.title, pairing.projectId + " / " + pairing.bead.id))
      .when(!!notes.length, d => d.child(note(notes.join("   ·   "))))
      .when(!moved, d => d.child(row().gap(8).mt(6)
        .child(button(c, "pairing-open", opening ? "Checking…" : "Open this bead", cx => ui.openPairing(cx), true))
        .child(button(c, "pairing-web", "Open in Amythest ↗", cx => ui.openPairing(cx, true)))));
  }
  return v_flex().flex_1().min_h(0)
    .child(row().h(48).px(16).gap(10).border_b_1().border_color(c.border)
      .child(button(c, "workspace-back", space ? "← Workspaces" : "← Strand", cx => ui.workspaceBack(cx)))
      .child(text(space ? spaceLabel(space) + (space.online === false ? " (offline)" : "") : "Workspace pairing").font_semibold().flex_1().text_size(15))
      .child(button(c, "workspace-refresh", "Refresh", cx => ui.readWorkspace(cx, space), false, "refresh")))
    .child(body);
}

function projectBrowser(ui, c, data) {
  const projects = data.projects || [], catalog = new Map(projects.map((name,i) => [name,i]));
  const reviews = workspaceReviews(ui.spaces);
  const state = name => ui.serverCounts(ui.summaries.get(name));
  const {groups, other} = browseAreas(data, state);
  const web = data.base?.endsWith("/kanban") && data.base.slice(0,-7);
  const last = ui.resumeProject;
  const body = v_flex().id("server-projects").flex_1().min_h(0).overflow_y_scrollbar().px(22).py(16).gap(9)
    .child(row().gap(10).flex_wrap()
      .child(text(groups.length ? "Browse by area" : "Projects").font_semibold().text_size(20))
      .child(text(number(projects.length, "project") + (ui.reading && projects.length ? "   ·   Updating counts…" : "")).text_color(c.muted))
      .child(filler())
      .when(!!last, d => d.child(button(c, "resume-project", "Resume " + last.name, cx =>
        ui.readServer(cx, last.name, last.saved.scope, last.saved.activity, last.saved), false, "graph")))
      .when(!!web, d => d.child(button(c, "strand-home", "Now ↗", cx => ui.openServerURL(web + "/strand/", cx)))
        .child(button(c, "strand-focus", "Focus ↗", cx => ui.openServerURL(web + "/strand/focus", cx)))));
  if (data.area_revision && data.viewer==="amythest") body.child(row().h(42).gap(8)
    .child(icon("search",c.muted))
    .child(Input.new(ui.boardSearch).flex_1().min_w(0).h(32).text_color(c.foreground))
    .child(text(ui.lookupMessage || "⌘F").text_color(c.muted))
    .child(button(c,"find-bead","Open by ID",cx=>ui.openBeadID(cx))));
  if (data.area_revision) body.child(row().h(42).gap(8)
    .child(Input.new(ui.areaInput).flex_1().h(32).text_color(c.foreground))
    .child(button(c,"new-area","+ New area",cx=>{
      const name=ui.areaInput.value().trim();
      if(name)ui.areaWrite(cx,"new",["-level","area","-title",name]);
    })));
  // Workspaces are real, open Herdr spaces. They are shortcuts, independent
  // of the account's areas, board names and the optional web pairing service.
  if (groups.length && ui.spaces.length) {
    body.child(row().gap(6).flex_wrap()
      .child(text("Workspaces").text_color(c.muted).text_size(12).mr(4))
      .children(ui.spaces.map(s => {
        const tabs = s.tabs.filter(t => !t.settled).length;
        const label = (s.machine ? s.machine + " / " : "") + s.name;
        return button(c, "browse-space-" + s.id, label + "  " + tabs, () => ui.selectWorkspace(s), s.active)
          .tooltip((s.active ? "Current workspace" : "Switch to " + label) + " · " + number(tabs, "open tab"));
      })));
  }

  function projectRow(name, nested = false, heading = null) {
    const summary = state(name);
    const current = ui.currentBead(name);
    const stack = ui.width < (heading ? 1020 : 690);
    const title = heading || text(name).font_medium().text_size(14);
    return row().id("project-" + catalog.get(name)).min_h(46).py(8).px(nested ? 28 : 14).gap(10)
      .rounded(7).hover(d => d.bg(c.hover)).cursor_pointer().on_click((_,cx) => ui.readServer(cx, name))
      .child(icon("graph", heading ? c.graphInk : c.blue, heading ? 19 : 16))
      .child((stack ? v_flex() : h_flex().items_center()).flex_1().min_w(0).gap(6)
        .child(title.when(!stack, d => d.flex_1()))
        .child(summary ? counts(ui, c, summary, {id:name}) :
          text(ui.summaries.has(name) ? "Counts unavailable" : "Loading…").text_color(c.muted)))
      .when(!!current, d => d.child(button(c, "canvas-project-" + catalog.get(name), "Canvas",
        cx => ui.readServer(cx, name, "", null, null, false, current)).tooltip("Open the current session’s drawing")))
      .child(icon("chevron-right", c.muted));
  }

  function areaBlock(group, index) {
    const expanded = ui.expandedArea === group.name;
    const picks = expanded || !group.highlights.length ? group.items : group.highlights;
    const extra = group.items.length - group.highlights.length;
    const primary = group.projects.includes(group.name);
    const header = v_flex().min_w(0).gap(2)
      .child(row().gap(8).child(text(group.name).font_semibold().text_size(15))
        .when(group.parked, d => d.child(text("Parked").text_color(c.muted).text_size(12))));
    const links = row().flex_wrap().gap(12);
    if (web) {
      for (const item of picks) {
        const kind = item.pinned ? "★ " : item.placement === "decision" ? "Decide · " : item.placement === "followup" ? "Follow up · " : "";
        links.child(button(c, "area-item-" + item.key, "",
          cx => ui.openServerURL(areaURL(data.base, item.key), cx)).h(24).px(0)
          .child(text(kind + item.title + " ↗").max_w(Math.max(160, Math.min(320, ui.width - 156))))
          .text_color(item.pinned ? c.mint : item.placement === "decision" ? c.orange : c.blue)
          .tooltip("Open " + item.title + " in Amythest"));
      }
      if (extra && group.highlights.length) links.child(button(c, "more-area-" + index, expanded ? "Less" : "+" + extra + " more",
        () => { ui.expandedArea = expanded ? null : group.name; }).h(25).text_color(c.muted));
    }
    if (web && picks.length) header.child(links);
    return v_flex().flex_none().rounded(9).border_1().border_color(c.border).bg(c.raised)
      .child(primary ? projectRow(group.name, false, header) : header.px(14).py(8))
      .children(group.projects.filter(name => name !== group.name).map(name => projectRow(name, true)));
  }

  const heading = label => text(label).flex_none().mt(5).font_semibold().text_size(12).text_color(c.muted);
  const active = groups.filter(g => g.rank).length;
  groups.forEach((group,i) => {
    if (i === 0 && active) body.child(heading("Active"));
    if (i === active) body.child(heading(active ? "Other areas" : "Areas"));
    body.child(areaBlock(group,i));
  });
  if (groups.length && other.length) body.child(heading("Other projects"));
  for (const name of other) body.child(projectRow(name).bg(c.raised));
  if (reviews.length) body.child(text("Review workspaces · " + reviews.join(" · ")).text_color(c.muted)
    .tooltip("Keep running or blocked work. Check that idle sessions can resume before parking their tabs."));
  return body;
}

// Only explicit local matches open the native inspector. Server-supplied
// terminal commands and paths are never used to jump to a session.
function boardList(ui,c) {
  const query=ui.boardSearch.value(), searching=!!query.trim();
  const key=searching?"searchPage":"listPage", scroll=searching?ui.searchScroll:ui.listScroll;
  const {rows,counts,current,pages,total}=boardRows(ui.remote,ui.serverView,{
    query,page:ui[key],expanded:ui.areaExpand,direct:ui.directOnly,showDone:ui.showDone,sessions:ui.activity?.sessions,
  });
  const move=page=>{ui[key]=page;scroll.scroll_to_item(0);};
  const tools=row().h(46).gap(8).px(14)
    .child(icon("search",c.muted))
    .child(Input.new(ui.boardSearch).min_w(0).flex_1().h(32).text_color(c.foreground))
    .when(searching,d=>d.child(button(c,"clear-board-search","Clear",()=>ui.boardSearch.set_value(""))))
    .when(searching && !total && ui.remote.area_revision && ui.remote.viewer==="amythest",d=>
      d.child(button(c,"find-bead","Open by ID",cx=>ui.openBeadID(cx))))
    .child(text(ui.lookupMessage || total+" shown").text_color(c.muted))
    .when(current>0,d=>d.child(button(c,"page-prev","Previous",()=>move(current-1))))
    .when(pages>1,d=>d.child(text((current+1)+" / "+pages)))
    .when(current+1<pages,d=>d.child(button(c,"page-next","Next",()=>move(current+1))));
  const list=v_flex().id(searching?"board-matches":"board-rows").flex_1().min_h(0)
    .overflow_y_scrollbar().track_scroll(scroll).px(14).pb(16);
  let last="";
  for (const {node,group,detail,parent} of rows) {
    if (group!==last) {
      const ink=group==="Working"?c.blue:group==="Waiting"||group==="Needs review"?c.orange:
        group==="Ready"?c.graphInk:group==="Done"?c.mint:c.muted;
      list.child(row().h(34).gap(8).text_color(ink).child(div().size(7).rounded_full().bg(ink))
        .child(text(group).font_semibold()).child(text(String(counts.get(group))).text_size(12)));
      last=group;
    }
    const hint=[parent,detail].filter(Boolean).join("   /   ");
    list.child(row().id("list-"+node.id).gap(10).py(9).px(10).border_b_1().border_color(c.border)
      .bg(ui.beadPanel?.node.id===node.id?c.selected:c.surface).cursor_pointer().hover(s=>s.bg(c.hover))
      .tooltip(node.title+" · "+node.id).on_click((_,cx)=>ui.inspectServer(node,cx))
      .child(v_flex().min_w(0).flex_1().gap(4).child(div().font_medium().child(node.title))
        .when(!!hint,d=>d.child(div().text_color(c.muted).text_size(12).child(hint))))
      .when(node.child,d=>d.child(button(c,"drill-"+node.id,"Open ›",cx=>ui.serverScope(node.id,cx))))
      .when(!node.child && ui.width>820,d=>d.child(text(displayStatus(node,ui.activity?.sessions,c).state).text_size(12).text_color(c.muted))));
  }
  if (!total) list.child(div().p(16).text_color(c.muted).child(searching?"No matching beads.": "No visible beads. Search to include completed work."));
  return v_flex().flex_1().min_h(0).min_w(0).child(tools).child(list);
}

function serverPanel(ui, c) {
  const data = ui.remote, scene = ui.serverView;
  const top = row().h(58).px(18).gap(10).border_b_1().border_color(c.border)
    .child(icon("graph", c.blue, 22)).child(text("Strand").text_size(17).font_semibold())
    .child(button(c, "server", data?.viewer==="areas"?"Local areas":"Amythest", cx => ui.readServer(cx), true))
    .when(!ui.remoteOnly, d => d.child(button(c, "local", "Local Beads", cx => ui.local(cx))))
    .when(!!data || !!ui.error, d => d.child(button(c, "workspace", "Workspace pairing", cx => ui.readWorkspace(cx), !!ui.workspacePanel)
      .tooltip("Read the Strand and bead selected for a workspace in the web picker")))
    .child(text(data?.base?.split("/")[2] || "").text_color(c.muted).flex_1())
    .child(text(data?.area_revision ? ui.saving ? "Saving…" : "Live" : "Read-only").text_color(c.graphInk).tooltip("In progress comes from Amythest. Working appears for projects linked to Herdr."))
    .child(button(c, "server-reload", "", cx => ui.workspacePanel ? ui.readWorkspace(cx, ui.workspacePanel.space) :
      ui.readServer(cx, data?.project, ui.scope, ui.activityKind, ui.beadPanel?.node && data?.area_revision ?
        {key:data.keys?.[data.project], scope:ui.scope, bead:ui.beadPanel.node.id, showDone:ui.showDone} : null), false, "refresh").tooltip("Refresh from Amythest"))
    .child(button(c, "dismiss", "", () => closeOverlay(props().overlay), false, "x"));
  const panel = v_flex().flex_1().min_h(0).child(top);
  if (ui.workspacePanel) return panel.child(workspacePage(ui, c));
  if (!data) return panel.child(text(ui.error || "Opening Strand…").m(22).text_color(ui.error ? c.orange : c.muted));
  if (!scene) return panel.child(projectBrowser(ui, c, data));
  const files = scene.results;
  const list = ui.boardMode ? ui.boardMode==="list" : scene.preferList;
  if (data.area_revision && scene.parent) {
    const p=scene.parent;
    const held=scene.restriction;
    if (!held && p.level!=="area") panel.child(moveTargets(ui,c,p));
    if (!held && data.discarded?.length) {
      panel.child(button(c,"area-discarded","Discarded · "+data.discarded.length,cx=>{ui.showDiscarded=!ui.showDiscarded;cx.notify()},!!ui.showDiscarded));
      if (ui.showDiscarded) panel.child(v_flex().id("discarded-list").max_h(180).overflow_y_scrollbar()
        .children(data.discarded.map(n=>button(c,"restore-"+n.id,"Restore "+n.title,cx=>ui.areaWrite(cx,"status",["-bead",n.id,"-status","restore"])))));
    }
    panel.child(row().h(42).px(14).gap(8)
      .when(!!held,d=>d.child(text(restrictionText(held)).text_color(c.muted).flex_1().tooltip(restrictionText(held))))
      .when(!held,d=>d
      .child(Input.new(ui.areaInput).flex_1().h(32).text_color(c.foreground))
      .children(childLevels(p.level).map(level => button(c,"new-"+level,"+ "+level,cx => {
        const name=ui.areaInput.value().trim();
        if (name) ui.areaWrite(cx,"new",["-level",level,"-title",name,"-parent",p.id,...(p.relationships_version?["-expected",p.relationships_version]:[])]);
      }))))
      .when(p.level==="project",d=>d.child(button(c,"direct","No strand · "+data.nodes.filter(n=>n.parent===p.id && n.level==="task").length,cx=>{ui.directOnly=!ui.directOnly;ui.serverScope(ui.scope,cx)},!!ui.directOnly)))
      .when(!held && !!p.claimable,d=>d.child(button(c,"coordinate","Coordinate",cx=>ui.areaWrite(cx,"claim",["-bead",p.id,"-session","herdr:"+ui.originSpace]))))
      .when(!held && p.status==="in_progress",d=>d.child(button(c,"release-parent","Release",cx=>ui.areaWrite(cx,"release",["-bead",p.id])))));
  }
  return panel.child(activityBar(ui, c)).child(row().id("server-tools").overflow_x_scroll().h(48).px(16).gap(10).border_b_1().border_color(c.border)
    .child(button(c, "server-back", "← " + (ui.scope ? "Parent" : ui.hasAreas ? "Areas" : "Projects"), cx => ui.serverBack(cx)))
    .child(text(scene.title).font_semibold().flex_1().min_w(80).text_size(15))
    .child(button(c,"mode-list","List",()=>{ui.boardMode="list";},list))
    .child(button(c,"mode-graph","Graph",()=>{ui.boardMode="graph";},!list))
    .when(!!scene.controller, d => d.child(button(c, "server-controller", "Controller · " + scene.controller.title, cx => {
      const {scope, id} = scene.controller;
      if (scope !== ui.scope) ui.serverScope(scope, cx);
      const n = ui.serverView.nodes.find(n => n.id === id);
      if (n) ui.inspectServer(n, cx);
    }, false, "terminal").tooltip([scene.controller.provider, scene.controller.title].filter(Boolean).join(" · "))))
    .when(!!scene.goalURL, d => d.child(button(c, "group-goal", "Open goal ↗", cx => ui.openServerURL(scene.goalURL, cx), true)))
    .when(!!scene.linked, d => d.child(button(c, "linked", "Open " + scene.linked, cx => ui.readServer(cx, scene.linked), false, "graph")))
    .when(!!scene.board, d => d.child(button(c, "server-cards", scene.board + " cards", cx => ui.readServer(cx, scene.board))))
    .when(!!scene.archived, d => d.child(button(c, "server-done", (scene.showDone ? "Hide " : "Show ") + scene.archived + " done",
      cx => ui.toggleDone(cx), scene.showDone)))
    .when(scene.nodes.some(n => !n.child) || !!ui.currentBead(data.project), d => d.child(button(c, "canvases", "Canvas", cx => {
      if (ui.canvasPanel) ui.canvasPanel = null;
      else ui.openDrawingFor(cx, ui.beadPanel?.node.id || ui.currentBead(data.project));
    }, !!ui.canvasPanel)))
    .when(strandGraph(data), d => d.child(button(c, "handoffs", "Handoffs", cx => {
      if (ui.routesPanel) ui.routesPanel = null;
      else ui.readHandoffs(cx);
    }, !!ui.routesPanel).tooltip("What each part of this Strand hands on, and when")))
    .child(button(c,"server-expand",ui.areaExpand?"One level":"Expand all",cx=>{ui.areaExpand=!ui.areaExpand;ui.directOnly=false;ui.serverScope(ui.scope,cx)},!!ui.areaExpand))
    .when(!!data.base,d=>d.child(button(c, "server-web", "Open in Amythest ↗", cx => ui.openServerURL(scene.graphURL, cx)))))
    .child(h_flex().flex_1().min_h(0).items_stretch()
      .when((!ui.activityKind && !ui.canvasPanel && !ui.beadPanel && !ui.routesPanel) || ui.width > 580, d => d.child(list ? boardList(ui,c) : scene.nodes.length ? canvas(ui, c) :
        text(scene.archived ? "All cards are done." : "No beads in this Strand.").m(20).flex_1()))
      .when(!!ui.activityKind, d => d.child(activityRail(ui, c)))
      .when(!!ui.canvasPanel, d => d.child(drawingRail(ui, c)))
      .when(!!ui.routesPanel, d => d.child(handoffRail(ui, c)))
      .when(!!ui.beadPanel, d => d.child(beadRail(ui, c)))
      .when(!ui.beadPanel && !ui.canvasPanel && !ui.routesPanel && !ui.activityKind && !!files.length && ui.width > 850, d => d.child(v_flex().id("server-files").w(280).min_h(0).overflow_y_scrollbar().gap(10).p(14)
        .child(text("Outputs · " + files.length).font_semibold().text_size(15))
        .children(files.map((file, i) => outputRow(ui, c, file, "file-" + i))))))
    .child(row().h(44).px(16).gap(8).border_t_1().border_color(c.border)
      .when(!list,d=>d.child(button(c, "out", "", () => ui.zoom(0.82), false, "minus"))
      .child(button(c, "fit", "Fit", () => ui.fit(true)))
      .child(button(c, "in", "", () => ui.zoom(1.22), false, "plus")))
      .child(text(ui.error || (list?"⌘F searches this scope, including completed work.":"Select a bead to see its local sessions and artifacts.")).text_color(c.muted)));
}

export function render(ui, c) {
  const warning = ui.error || (ui.saving ? "Saving to Beads…" : ui.history.warnings.join(" "));
  const shell = v_flex().id("strand").size_full().min_h(0).relative().overflow_hidden()
    .bg(c.surface).text_color(c.foreground).text_size(13)
    .on_size_change((s, cx) => { ui.width = s.width / ui.scale; cx.notify(); })
    .track_focus(ui.handle).on_key_down((e, cx) => {
      if (ui.page === "server") {
        if (e.keystroke==="cmd-f" && (ui.serverView || (ui.remote?.area_revision && ui.remote.viewer==="amythest")) && !ui.workspacePanel) {
          if (ui.serverView) ui.boardMode="list";
          ui.boardSearch.focus();
        } else if (e.key !== "escape") return;
        else if (ui.beadPanel?.deletion) ui.beadPanel.deletion=null;
        else if (ui.workspacePanel) ui.workspaceBack(cx);
        else if (ui.activityKind) ui.activityKind = null;
        else if (ui.beadPanel) ui.beadPanel = null;
        else if (ui.canvasPanel) ui.canvasPanel = null;
        else if (ui.routesPanel) ui.routesPanel = null;
        else ui.serverBack(cx);
      } else if (e.keystroke === "cmd-f" && ui.page !== "home") ui.input.focus();
      else if (e.key === "escape") {
        if (ui.activityKind && !ui.plan && !ui.organize) ui.activityKind = null;
        else if (ui.linking || ui.plan || ui.organize) { ui.organize = false; ui.plan = null; ui.linking = false; ui.source = null; }
        else if (ui.page === "board" && (ui.owner || ui.targets || ui.input.value() || ui.kind !== "all")) clear(ui, cx);
        else if (ui.page === "edit" && ui.editing) ui.pageTo("board", cx);
        else if (ui.page === "board") ui.back(cx);
        else if (ui.page !== "home") ui.home(cx);
        else closeOverlay(props().overlay);
      } else return;
      cx.stop_propagation();
      cx.notify();
    });
  if (ui.page === "server") return shell.child(serverPanel(ui, c));
  return shell.child(header(ui, c))
    .when(!!warning, d => d.child(text(warning).px(18).py(6).text_color(c.orange)))
    .child(ui.page === "board" ? board(ui, c) : ui.page === "edit" ? edit(ui, c) : library(ui, c));
}
