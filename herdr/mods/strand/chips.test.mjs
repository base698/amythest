// Drive the real view and panel with a synthetic host and server.
import test from "node:test";
import { readFileSync } from "node:fs";
import assert from "node:assert/strict";
import { registerHooks } from "node:module";

const stubs = {
  "gpui-kit": "export class View {} export const { div, image, svg, PathBuilder } = host.ui;",
  "gpui-base": "export const { h_flex, v_flex, Input, InputState, ScrollHandle } = host.ui;",
  "herdr": `export const { agents, appHome, checking, closeOverlay, exec, focused, hc, home, nextCommand, panes, props, run,
    settings, spaces, terminals, theme, writeTextFile, pickFiles, pickFolder } = host.api;`,
};
registerHooks({
  resolve: (name, context, next) => stubs[name] ?
    { url: "data:text/javascript," + encodeURIComponent(stubs[name]), shortCircuit: true } : next(name, context),
});

// Fluent elements record only what these tests read.
function element() {
  const el = { children_: [] };
  const proxy = new Proxy(el, { get(_, name) {
    if (name in el) return el[name];
    if (name === "when") return (on, fn) => { if (on) fn(proxy); return proxy; };
    if (name === "child") return c => { el.children_.push(c); return proxy; };
    if (name === "children") return list => { el.children_.push(...list); return proxy; };
    if (["id", "tooltip", "on_click", "on_key_down", "on_size_change", "opacity"].includes(name)) return v => { el[name + "_"] = v; return proxy; };
    if (String(name).endsWith("_")) return undefined;
    return () => proxy;
  } });
  return proxy;
}
const all = el => el?.children_ ? [el, ...el.children_.flatMap(all)] : [];
const words = el => el?.children_ ? el.children_.map(words).join(" ") : String(el ?? "");
const input = () => { let v = ""; return { on() {}, focus() {}, value: () => v, set_value(next) { v = next; } }; };

const base = "https://example.invalid/notes/kanban", names = ["Alpha", "Beta", "Gamma", "Delta", "Epsilon", "Zeta"];
const key = (account, name) => (account + Buffer.from(name).toString("hex")).padEnd(32, "0").slice(0, 32);
const server = {};
globalThis.window = {paint_path: element};
globalThis.host = {
  ui: { div: element, image: element, svg: element, h_flex: element, v_flex: element, PathBuilder: {stroke:element},
    Input: { new: element }, InputState: { new: input }, ScrollHandle: { new: () => ({ scroll_to_item() {} }) } },
  api: {
    home: () => "/synthetic", appHome: () => "/synthetic", checking: () => false, nextCommand: () => new Promise(() => {}),
    agents: () => server.agents || [], panes: () => server.panes || [], terminals: () => server.terminals || [],
    spaces: () => server.spaces || [], focused: () => server.focused || null,
    props: () => ({}), settings: () => ({}), theme: () => ({}),
    run: (...action) => server.actions.push(action), closeOverlay: () => server.actions.push("close"),
    hc: async (...args) => server.actions.push(args),
    exec: (bin, args) => {
      if (bin === "/usr/bin/open") return Promise.resolve({ code: server.opened.push(args[0]) && 0 });
      if (bin === "/synthetic/bin/amy") {
        const [cmd] = args;
        let request;
        if (cmd === "search") {
          request = {op:"search",query:args.at(-1)};
        } else if (cmd === "strand" && args[1] === "list") {
          request = {op:"receipt",args};
        } else if (cmd === "workspace") {
          assert.deepEqual(args.slice(0,3), ["workspace","strand","-panel"]);
          request = {op:"workspace", ...(args.length > 3 ? {space:{machine:args[4],id:args[6]}} : {})};
        } else {
          assert.equal(cmd,"strand");
          request = { op:"viewer", project:args[2] || "" };
          if (args[3] === "-routes") request.routes = true;
          else if (args.length > 3) Object.assign(request,{bead:args[4],canvases:true});
        }
        return new Promise(resolve => server.calls.push({...request,resolve}));
      }
      const request = JSON.parse(args[2]);
      assert.ok(!["viewer","workspace"].includes(request.op));
      if (request.op === "activity-links") return Promise.resolve({code:0, stdout:JSON.stringify(server.links || [])});
      return new Promise(resolve => server.calls.push({ ...request, resolve }));
    },
  },
};
Object.defineProperty(globalThis, "localStorage", { configurable: true, value: {
  getItem: name => server.store.get(name) ?? null, setItem: (name, v) => server.store.set(name, v) } });
const { default: Strand } = await import("./main.js");

const settle = () => new Promise(resolve => setImmediate(resolve));
async function reply(call, value) {
  server.calls.splice(server.calls.indexOf(call), 1);
  call.resolve(value ? { code: 0, stdout: JSON.stringify(value), stderr: "" } : { code: 1, stdout: "", stderr: "denied" });
  await settle();
}
const pending = () => server.calls.map(c => c.project);
const find = project => server.calls.find(c => c.project === project);
const list = (account = "a", projects = names) => ({ viewer: "amythest", base, projects,
  keys: account && Object.fromEntries(projects.map(n => [n, key(account, n)])) });
const project = (name, account = "a", done = 1) => ({ viewer: "amythest", base, project: name,
  keys: account && { [name]: key(account, name) }, nodes: [
    { id: "w", title: "Private title", provider: "Claude", column: "in_progress" },
    ...Array.from({ length: done }, (_, i) => ({ id: "d" + i, title: "Finished", column: "done" }))] });

function view() {
  server.calls = [];
  server.actions = [];
  server.opened = [];
  const ui = new Strand(), cx = { notify() {}, stop_propagation() {}, timer: { after() {} },
    focus_handle: () => ({ focus() {} }), spawn: fn => fn(cx) };
  ui.init({}, cx);
  const chip = (name, kind) => all(ui.render(cx)).find(el => el.id_ === "status-" + name + "-" + kind);
  return { ui, cx, chip, screen: () => words(ui.render(cx)) };
}
async function loaded(overrides = {}) {
  server.store = new Map();
  const v = view();
  await reply(find(""), list());
  while (server.calls.length) {
    const call = server.calls[0];
    await reply(call, overrides[call.project] || project(call.project));
  }
  return v;
}

test("the first list loads four projects at a time and stores no text", async () => {
  server.store = new Map();
  const { ui, chip, screen } = view();
  await reply(find(""), list());
  assert.deepEqual(pending(), names.slice(0, 4));
  assert.match(screen(), /Loading…/);
  // A slow project does not hold back the others.
  await reply(find("Beta"), project("Beta"));
  assert.equal(chip("Alpha", "progress"), undefined);
  assert.equal(chip("Beta", "working"), undefined);
  assert.match(words(chip("Beta", "progress")), /1 In progress/);
  assert.match(words(chip("Beta", "done")), /1\/2/);
  assert.deepEqual(pending(), ["Alpha", "Gamma", "Delta", "Epsilon"]);
  while (server.calls.length) await reply(server.calls[0], project(server.calls[0].project));
  assert.equal(ui.reading, false);
  assert.doesNotMatch(screen(), /Loading|Updating/);
  const saved = JSON.stringify([...server.store]);
  assert.doesNotMatch(saved, /Private|Finished|Claude|Alpha|Beta|example/);
  assert.equal(Object.keys(JSON.parse(server.store.get("strand:counts"))).length, names.length);
});

test("cached chips wait for the verified list, then update and stay clickable", async () => {
  const { ui, cx, chip, screen } = await loaded();
  ui.readServer(cx, "Alpha");
  await reply(find("Alpha"), project("Alpha", "a", 3));
  ui.serverBack(cx);
  assert.equal(chip("Alpha", "done"), undefined);
  await reply(find(""), list());
  // The project page refreshed its own count. Nothing else was read yet.
  assert.match(words(chip("Alpha", "done")), /3\/4/);
  assert.match(words(chip("Zeta", "done")), /1\/2/);
  assert.match(chip("Zeta", "done").tooltip_, /Last known/);
  assert.match(screen(), /Updating counts/);
  await reply(find("Alpha"), project("Alpha", "a", 5));
  assert.match(words(chip("Alpha", "done")), /5\/6/);
  assert.doesNotMatch(chip("Alpha", "done").tooltip_, /Last known/);
  // A cached chip opens current data, with the chosen group selected.
  chip("Zeta", "progress").on_click_({}, cx);
  assert.equal(ui.remote, null);
  await reply(server.calls.findLast(c => c.project === "Zeta"), project("Zeta"));
  assert.equal(ui.activityKind, "progress");
  assert.equal(ui.activity.buckets.progress[0].title, "Private title");
  assert.doesNotMatch(screen(), /Working|Follow/);
});

test("Working follows the linked Agents row, independent of the cached bead column", async () => {
  const member = {space:"studio", id:"hc:t1:42", provider:"Claude", bead:"w"};
  server.links = [[key("a","Alpha"), [member, {...member, bead:"d0"}]]];
  server.spaces = [{id:"studio", tabs:[{id:"tab"}]}];
  server.terminals = [{address:"t1", state:"live", created_ms:42, status:"working"}];
  server.panes = [{terminal:"t1", tab:"tab", pane:"pane"}];
  server.agents = [{address:"t1", app:"claude-code", status:"done"}];
  try {
    const {ui, cx, chip, screen} = await loaded();
    assert.match(words(chip("Alpha", "working")), /0 Working/);
    assert.equal(chip("Beta", "working"), undefined);
    assert.match(words(chip("Alpha", "progress")), /1 In progress/);
    const cached = server.store.get("strand:counts");
    server.agents[0].status = "working";
    assert.match(words(chip("Alpha", "working")), /1 Working/);
    chip("Alpha", "working").on_click_({}, cx);
    await reply(find("Alpha"), project("Alpha"));
    assert.match(screen(), /Follow Private title/);
    assert.equal(ui.activityKind, "working");
    assert.deepEqual(ui.activity.buckets.working.map(i => i.id), ["w"]);
    assert.equal(ui.activity.buckets.outstanding.length, 1);
    assert.equal(ui.activity.total, 2);
    server.agents[0].status = "idle";
    assert.match(words(chip("Alpha", "working")), /0 Working/);
    chip("Alpha", "progress").on_click_({}, cx);
    assert.match(screen(), /Claude · Idle/);
    server.agents[0].status = "done";
    assert.match(screen(), /Claude · Turn finished/);
    assert.doesNotMatch(screen(), /Follow/);
    server.agents[0].status = "working";
    server.terminals[0].created_ms++;
    assert.match(words(chip("Alpha", "working")), /0 Working/);
    server.terminals[0].created_ms--;
    server.agents = [];
    assert.match(words(chip("Alpha", "working")), /0 Working/);
    assert.equal(server.store.get("strand:counts"), cached);
  } finally {
    for (const field of ["agents", "terminals", "spaces", "links", "panes"]) delete server[field];
  }
});

test("a late reply cannot change the screen or the cache after navigation", async () => {
  const { ui, cx } = await loaded();
  const before = server.store.get("strand:counts");
  ui.readServer(cx);
  await reply(find(""), list());
  const late = [...server.calls];
  ui.readServer(cx);
  for (const call of late) await reply(call, project(call.project, "a", 9));
  assert.equal(ui.summaries.size, 0);
  assert.equal(server.store.get("strand:counts"), before);
  // Queued reads from the abandoned list never started.
  assert.deepEqual(pending(), [""]);
  await reply(find(""), list());
  assert.equal(server.calls.length, 4);
});

test("denied, removed and other-account projects lose their counts", async () => {
  const { ui, cx, chip, screen } = await loaded();
  const stored = () => Object.keys(JSON.parse(server.store.get("strand:counts")));
  ui.readServer(cx);
  await reply(find(""), list("a", ["Alpha", "Beta"]));
  assert.deepEqual(stored(), [key("a", "Alpha"), key("a", "Beta")]);
  await reply(find("Alpha"));
  assert.equal(chip("Alpha", "done"), undefined);
  assert.match(screen(), /Counts unavailable/);
  assert.deepEqual(stored(), [key("a", "Beta")]);
  // A failed open forgets the count too.
  ui.readServer(cx, "Beta");
  await reply(server.calls.findLast(c => c.project === "Beta"));
  assert.deepEqual(stored(), []);
  // A failed list shows no cached counts.
  await loaded();
  ui.readServer(cx);
  await reply(find(""));
  assert.match(screen(), /Cannot read Amythest/);
  ui.readServer(cx);
  await reply(find(""), list("b"));
  assert.equal(ui.summaries.size, 0);
  assert.deepEqual(stored(), []);
});

test("an account change during a refresh discards the whole list", async () => {
  const { ui, cx, chip, screen } = await loaded();
  ui.readServer(cx);
  await reply(find(""), list());
  assert.ok(chip("Zeta", "done"));
  await reply(find("Alpha"), project("Alpha", "b"));
  assert.equal(chip("Zeta", "done"), undefined);
  assert.match(screen(), /endpoint or account changed/);
  for (const call of [...server.calls]) await reply(call, project(call.project));
  assert.equal(ui.remote, null);
  assert.equal(ui.summaries.size, 0);
  assert.equal(server.calls.length, 0);
});

test("an older amy without keys still shows counts and caches nothing", async () => {
  server.store = new Map();
  const { chip } = view();
  await reply(find(""), list(null));
  while (server.calls.length) await reply(server.calls[0], project(server.calls[0].project, null));
  assert.match(words(chip("Zeta", "done")), /1\/2/);
  assert.equal(server.store.size, 0);
});

test("selecting a server bead keeps the pane open and ignores late local matches", async () => {
  const {ui, cx} = await loaded();
  ui.readServer(cx, "Alpha");
  const data = project("Alpha");
  data.nodes[0].related = [{ project:"Archive", bead:"old", title:"Same name" }];
  await reply(find("Alpha"), data);
  let navigated = false;
  ui.openServerURL = () => { navigated = true; };
  ui.choose(ui.serverView.nodes[0], cx);
  const first = server.calls[0];
  assert.equal(first.op, "session-links");
  assert.equal(first.key, data.keys.Alpha);
  assert.deepEqual(first.refs, [{project:"Alpha", bead:"w"}, {project:"Archive", bead:"old"}]);
  ui.openResult(ui.activity.buckets.done[0], cx);
  await reply(first, [{graph:"old", bead:"w"}]);
  assert.equal(ui.beadPanel.node.id, "d0");
  assert.deepEqual(ui.beadPanel.matches, []);
  await reply(server.calls[0], [{graph:"local", bead:"d0"}]);
  assert.equal(ui.beadPanel.matches[0].graph, "local");
  assert.equal(navigated, false);
  ui.serverBack(cx);
  assert.equal(ui.beadPanel, null);
});

test("the chat action rechecks for an existing pane after the history lookup", async () => {
  const {ui,cx} = await loaded();
  const member = {space:"space", id:"claude:00000000-0000-4000-8000-000000000000",
    provider:"Claude", bead:"b", cwd:"/project", title:"sample"};
  const panel = ui.beadPanel = { matches:[member] };
  let done, actions=[];
  ui.readIndex = () => new Promise(resolve => { done=resolve; });
  ui.chatTarget = m => m;
  ui.followChat = action => actions.push(action);
  ui.openChat(member,cx);
  ui.openChat(member,cx);
  ui.chatTarget = m => ({...m, address:"old", pane:"existing"});
  done({found:true});
  await settle();
  assert.deepEqual(actions,[["pane.focus",{pane:"existing"}]]);
  ui.chatTarget = m => m;
  ui.openChat(member,cx);
  done({found:false});
  await settle();
  assert.match(panel.error,/history is unavailable/);
  ui.openChat(member,cx);
  ui.beadPanel=null;
  done({found:true});
  await settle();
  assert.equal(actions.length,1);
});

const desk = { machine: "desk", id: "studio" }, lab = { machine: "lab", id: "studio" };
const choices = { base, spaces: [{ ...desk, online: true }, { ...lab, online: false }] };
const paired = (bead, patch = {}) => ({ ...choices, space: { ...desk, online: true }, pairing: { state: "selected", project: "Alpha",
  projectId: "verified-a", graph: "g", title: "Compiler", bead: { id: bead, title: "Title " + bead },
  pinned: true, launch: false, draft: true, ...patch } });
const nested = { ...project("Alpha"), nodes: [
  { id: "top", type: "epic", title: "Top" }, { id: "g", type: "epic", parent: "top", title: "Compiler" },
  { id: "inner", type: "epic", parent: "g", title: "Parser" }, { id: "x", parent: "inner", title: "Title x" },
  { id: "other", parent: "top", title: "Outside" }] };
const tap = async (ui, cx, id) => {
  const el = all(ui.render(cx)).find(el => el.id_ === id);
  assert.ok(el, "missing " + id);
  el.on_click_({}, cx);
  await settle();
};
test("the report and review links open independently and never submit a decision", async () => {
  const {ui,cx,screen} = await loaded();
  const data = project("Alpha", null, 0);
  Object.assign(data.nodes[0], {blocked:true, waiting:[{kind:"approval"}], outputs:[
    {path:"docs/A & B.html", goal:true, href:"https://elsewhere.invalid/"},
    {path:"plain.html"},
  ]});
  const copied = [];
  cx.write_to_clipboard = value => copied.push(value);
  ui.readServer(cx,"Alpha");
  await reply(find("Alpha"), data);
  const report = base + "/api/strand/artifact?view=goal&project=Alpha&bead=w&path=docs%2FA%20%26%20B.html";
  await tap(ui, cx, "copy-file-0");
  assert.deepEqual(copied, [report]);
  assert.deepEqual(server.opened, []);
  await tap(ui, cx, "file-0");
  ui.inspectServer(ui.serverView.nodes[0], cx);
  assert.match(screen(), /Check review ↗/);
  await tap(ui, cx, "copy-attached-0");
  await tap(ui, cx, "attached-0");
  await tap(ui, cx, "attached-1");
  await tap(ui, cx, "web-bead");
  assert.deepEqual(copied, [report, report]);
  assert.deepEqual(server.opened, [report, report,
    base + "/api/strand/artifact?view=preview&project=Alpha&bead=w&path=plain.html",
    base + "/_strand?view=graph&project=Alpha&bead=w"]);
  assert.equal(ui.beadPanel.node.id, "w");
  assert.deepEqual([server.calls,server.actions], [[],[]]);
});

test("a pasted HTML goal opens the exact reviewed version through the system URL handler", async () => {
  const {ui,cx} = await loaded();
  const url = base + "/api/strand/artifact?project=Alpha&bead=w&path=demo.html&publication=" + "ab".repeat(32) + "&view=goal#totals";
  ui.page = "board";
  ui.graph = {files:[]};
  ui.save = graph => { ui.graph = graph; };
  cx.read_from_clipboard = () => url;
  cx.open_url = link => server.opened.push(link);
  ui.pasteLink({id:"local"}, cx);
  assert.deepEqual(server.opened, []);
  assert.equal(ui.graph.files[0].target, url);
  ui.openFile(ui.graph.files[0], cx);
  assert.deepEqual(server.opened, [url]);
});

async function atPairing(value = paired("x")) {
  const v = await loaded();
  await tap(v.ui, v.cx, "workspace");
  await reply(server.calls[0], { ...choices, last: lab });
  await tap(v.ui, v.cx, "workspace-0");
  await reply(server.calls[0], value);
  return v;
}

test("a person picks the exact workspace, with none chosen from Herdr or the web", async () => {
  host.api.spaces = () => [{ id: "studio", name: "studio", active: true, tabs: [] }];
  try {
    const { ui, cx, screen } = await loaded();
    await tap(ui, cx, "workspace");
    assert.deepEqual(server.calls.map(({ resolve, ...call }) => call), [{ op: "workspace" }]);
    await reply(server.calls[0], { ...choices, last: lab });
    assert.match(screen(), /studio on desk .*studio on lab Last used on the web Offline/);
    assert.equal(server.calls.length, 0);
    await tap(ui, cx, "workspace-1");
    assert.deepEqual(server.calls[0].space, lab);
    await reply(server.calls[0], { ...choices, space: { ...lab, online: false }, pairing: { state: "none" } });
    assert.match(screen(), /studio on lab \(offline\).*No Strand is selected/);
    ui.workspaceBack(cx);
    await reply(server.calls[0], { ...choices, last: null });
    ui.workspaceBack(cx);
    assert.equal(ui.workspacePanel, null);
    assert.match(screen(), /6 projects/);
    assert.deepEqual([server.actions, server.opened], [[], []]);
  } finally { host.api.spaces = () => []; }
});

test("opening a pairing checks it again and shows the exact nested bead", async () => {
  const { ui, cx, screen } = await atPairing();
  assert.match(screen(), /Compiler verified-a \/ g .*Title x verified-a \/ x .*Default for new sessions here .* Private draft saved/);
  await tap(ui, cx, "pairing-open");
  ui.openPairing(cx);
  assert.deepEqual(server.calls.map(c => [c.op, c.space]), [["workspace", desk]]);
  await reply(server.calls[0], paired("x"));
  assert.deepEqual([server.calls[0].op, server.calls[0].project], ["viewer", "Alpha"]);
  await reply(server.calls[0], nested);
  assert.deepEqual([ui.workspacePanel, ui.remote.project, ui.scope, ui.beadPanel.node.id], [null, "Alpha", "inner", "x"]);
  assert.equal(server.calls[0].op, "session-links");
  assert.deepEqual([server.actions, server.opened], [[], []]);
});

test("the browser link opens only on its own click and names the paired graph", async () => {
  const { ui, cx } = await atPairing(paired("a & b"));
  assert.deepEqual(server.opened, []);
  await tap(ui, cx, "pairing-web");
  await reply(server.calls[0], paired("a & b"));
  const url = new URL(server.opened[0]);
  assert.equal(url.origin + url.pathname, base + "/_strand");
  assert.deepEqual(Object.fromEntries(url.searchParams), { project: "Alpha", view: "graph", scope: "g", bead: "a & b" });
  assert.equal(server.opened.length, 1);
  assert.deepEqual(server.actions, []);
});

test("a changed, denied or moved pairing never opens another bead", async () => {
  for (const changed of [paired("y"), paired("x", { projectId: "verified-b" }), paired("x", { state: "moved" }),
      { ...paired("x"), pairing: { state: "none" } }, { ...paired("x"), base: "https://elsewhere.invalid/kanban" }]) {
    const { ui, cx, screen } = await atPairing();
    await tap(ui, cx, "pairing-web");
    await reply(server.calls[0], changed);
    assert.match(screen(), /The pairing changed/);
    assert.deepEqual([server.calls.length, server.opened], [0, []]);
  }
  const { ui, cx, screen } = await atPairing();
  await tap(ui, cx, "pairing-open");
  await reply(server.calls[0]);
  assert.match(screen(), /Cannot read the workspace picker/);
  assert.doesNotMatch(screen(), /Compiler|Title x/);
  for (const data of [{ ...nested, nodes: nested.nodes.map(n => n.id === "x" ? { ...n, parent: "top" } : n) },
      { ...nested, base: "https://elsewhere.invalid/kanban" }, { ...nested, project: "Beta" }, { viewer: "local" }]) {
    const { ui, cx, screen } = await atPairing();
    await tap(ui, cx, "pairing-open");
    await reply(server.calls[0], paired("x"));
    await reply(server.calls[0], data);
    assert.match(screen(), /no longer in this Strand|Amythest changed/);
    assert.equal(ui.beadPanel, null);
  }
  const moved = await atPairing(paired("x", { state: "moved" }));
  assert.match(moved.screen(), /No longer in this Strand/);
  assert.ok(!all(moved.ui.render(moved.cx)).some(el => /^pairing-/.test(el.id_)));
});

test("a missing picker leaves the rest of Strand usable and late replies are ignored", async () => {
  const { ui, cx, screen } = await loaded();
  await tap(ui, cx, "workspace");
  await reply(server.calls[0]);
  assert.match(screen(), /Cannot read the workspace picker/);
  ui.workspaceBack(cx);
  assert.match(screen(), /6 projects/);
  // Refresh rereads the exact workspace. A reply after Back changes nothing.
  ui.readWorkspace(cx, desk);
  const late = server.calls[0];
  await tap(ui, cx, "workspace-refresh");
  await reply(server.calls[1], paired("x"));
  await reply(late, paired("y"));
  assert.match(screen(), /Title x/);
  await tap(ui, cx, "pairing-open");
  const check = server.calls[0];
  ui.readServer(cx);
  await reply(check, paired("x"));
  assert.deepEqual(pending(), [""]);
  assert.equal(ui.workspacePanel, null);
});

test("project rows open their own data and only explicit shortcuts cross between board and graph", async () => {
  const board = project("Beta");
  Object.assign(board.nodes[0], {card:{id:"card"}, related:[{project:"Alpha",bead:"other"}]});
  const graph = structuredClone(nested);
  graph.nodes[0].controller_bead = graph.nodes[1].controller_bead = "other";
  graph.nodes.at(-1).related = [{project:"Beta",bead:"w"}];
  const {ui, cx, screen, chip} = await loaded({Alpha:graph, Beta:board});
  assert.doesNotMatch(screen(), /Beta\s*›\s*Alpha/);
  assert.match(words(chip("Beta","done")), /1\/2/);
  await tap(ui,cx,"project-1");
  await reply(find("Beta"),board);
  assert.deepEqual(pending(), []);
  assert.equal(ui.remote.project,"Beta");
  assert.equal(ui.serverView.linked,"Alpha");
  await tap(ui,cx,"linked");
  await reply(find("Alpha"),graph);
  assert.equal(ui.remote.project,"Alpha");
  assert.match(screen(),/Controller · Outside/);
  ui.serverScope("g",cx);
  await tap(ui,cx,"server-controller");
  assert.equal(ui.beadPanel.node.id,"other");
  await reply(server.calls[0],[]);
  await tap(ui,cx,"server-cards");
  await reply(find("Beta"),board);
  assert.equal(ui.remote.project,"Beta");
  assert.equal(server.calls.length,0);
  await tap(ui,cx,"server-back");
  await reply(find(""),list("a", ["Alpha","Beta"]));
  await reply(find("Beta"),board);
  await reply(find("Alpha"),graph);
  await tap(ui,cx,"project-0");
  await reply(find("Alpha"),graph);
  assert.equal(ui.remote.project,"Alpha");
  assert.deepEqual(pending(), []);
});

test("opening a board never fetches a missing graph and multiple links never pick a winner", async () => {
  const {ui,cx} = await loaded();
  const board = project("Beta");
  Object.assign(board.nodes[0], {card:{id:"card"}, related:[{project:"Alpha",bead:"other"}]});
  await tap(ui,cx,"project-1");
  await reply(find("Beta"),board);
  assert.equal(ui.remote.project,"Beta");
  assert.deepEqual(pending(), []);
  board.nodes[0].related.push({project:"Gamma",bead:"other"});
  ui.readServer(cx,"Beta");
  await reply(find("Beta"),board);
  assert.equal(ui.serverView.linked,"");
  assert.equal(server.calls.length,0);
});

test("snapshots offer the Canvas library without claiming live access", async () => {
  const {ui,cx,screen} = await loaded();
  ui.readServer(cx,"Alpha");
  await reply(find("Alpha"),project("Alpha"));
  ui.pickDrawing(cx,ui.serverView.nodes[0]);
  await reply(server.calls[0],{base,project:"Alpha",bead:"w",snapshot:true,items:[]});
  assert.match(screen(),/Open Canvas library/);
  assert.doesNotMatch(screen(),/Cannot verify drawings/);
  await tap(ui,cx,"canvas-library");
  assert.deepEqual(server.opened,["https://example.invalid/notes/canvas/"]);
});

const strand = { ...project("Alpha"), nodes: nested.nodes };
const handoffs = (patch = {}) => ({ project: "Alpha", revision: "r1", canConfirm: true, canConfigure: true, routes: [
  { id: "r&1", scope: "top", source: "g", sourceTitle: "Compiler", receiver: "other", receiverTitle: "Outside", gate: "milestone",
    beads: ["x", "gone"], tasks: [{ id: "x", title: "Title x", done: true }, { id: "y", title: "Not chosen", done: false }], editable: true },
  { id: "r2", scope: "top", source: "g", sourceTitle: "Compiler", receiver: "x", receiverTitle: "", gate: "approval", beads: null, tasks: null, editable: false }],
  ...patch });
async function atStrand(data = strand) {
  const v = await loaded();
  v.ui.readServer(v.cx, data.project);
  await reply(find(data.project), data);
  return v;
}
const ids = (ui, cx) => all(ui.render(cx)).map(el => el.id_).filter(Boolean);

test("handoffs are read on click and each opens its own signed-in page", async () => {
  const { ui, cx, screen } = await atStrand();
  assert.equal(server.calls.length, 0);
  await tap(ui, cx, "handoffs");
  assert.deepEqual(server.calls.map(({ resolve, ...call }) => call), [{ op: "viewer", project: "Alpha", routes: true }]);
  await reply(server.calls[0], handoffs());
  assert.match(screen(), /Compiler →  Outside Opens on: Milestones · 1\/2 done .*Title x Done .*gone Unknown .*Edit in Amythest/);
  assert.match(screen(), /→  x Opens on: Approval .*Open in Amythest .*Read-only here\. Changes are confirmed in the browser with your passkey/);
  assert.doesNotMatch(screen(), /Not chosen/);
  assert.deepEqual(server.opened, []);
  await tap(ui, cx, "handoff-web-0");
  const url = new URL(server.opened[0]);
  assert.equal(url.origin + url.pathname, base + "/_strand");
  assert.deepEqual(Object.fromEntries(url.searchParams), { view: "graph", project: "Alpha", routes: "r&1" });
  assert.deepEqual([server.opened.length, server.actions.length, server.calls.length], [1, 0, 0]);
  // One side panel at a time, and the button closes its own.
  await tap(ui, cx, "canvases");
  assert.equal(ui.routesPanel, null);
  await tap(ui, cx, "handoffs");
  assert.equal(ui.canvasPanel, null);
  await tap(ui, cx, "handoffs");
  assert.equal(ui.routesPanel, null);
});

test("board cards have no handoffs, and a sign-in without rights is never offered Edit", async () => {
  const cards = { ...strand, nodes: strand.nodes.map(n => ({ ...n, card: { id: n.id } })) };
  for (const data of [cards, project("Alpha")]) {
    const { ui, cx } = await atStrand(data);
    assert.ok(!ids(ui, cx).includes("handoffs"));
    ui.readHandoffs(cx);
    assert.equal(server.calls.length, 0);
  }
  const { ui, cx, screen } = await atStrand();
  await tap(ui, cx, "handoffs");
  await reply(server.calls[0], handoffs({ canConfigure: false }));
  assert.doesNotMatch(screen(), /Edit in Amythest/);
  assert.match(screen(), /This sign-in can't change handoffs/);
  await tap(ui, cx, "handoffs-refresh");
  await reply(server.calls[0], handoffs({ routes: null }));
  assert.match(screen(), /No handoffs in this Strand/);
});

test("a denied, mismatched or late handoff reply shows no routes", async () => {
  const route = handoffs().routes[0];
  for (const value of [undefined, handoffs({ project: "Beta" }), handoffs({ routes: undefined }), handoffs({ canConfirm: undefined }),
      handoffs({ routes: [route, route] }), handoffs({ routes: [{ ...route, gate: "other" }] }), handoffs({ routes: [{ ...route, id: "" }] }),
      handoffs({ routes: [{ ...route, tasks: [{ id: "x", title: "Title x" }] }] })]) {
    const { ui, cx, screen } = await atStrand();
    await tap(ui, cx, "handoffs");
    await reply(server.calls[0], value);
    assert.match(screen(), /Cannot read handoffs/);
    assert.doesNotMatch(screen(), /Opens on|denied/);
  }
  const { ui, cx, screen } = await atStrand();
  await tap(ui, cx, "handoffs");
  const late = server.calls[0];
  ui.readServer(cx, "Beta");
  await reply(find("Beta"), { ...strand, project: "Beta" });
  await reply(late, handoffs());
  assert.equal(ui.routesPanel, null);
  assert.doesNotMatch(screen(), /Opens on/);
});

const missing = async call => { server.calls.splice(server.calls.indexOf(call), 1); call.resolve(Promise.reject(new Error("no binary"))); await settle(); };

test("remote only hides Local Beads and refuses every way into it", async () => {
  server.store = new Map();
  const { ui, cx, screen } = view();
  await reply(find(""), { ...list(), remoteOnly: true });
  while (server.calls.length) await reply(server.calls[0], project(server.calls[0].project));
  assert.ok(!ids(ui, cx).includes("local"));
  ui.local(cx);
  ui.local(cx, "graph");
  ui.home(cx);
  assert.deepEqual([ui.page, server.calls.map(c => c.op)], ["server", ["viewer"]]);
  await reply(server.calls[0], { ...list(), remoteOnly: true });
  while (server.calls.length) await reply(server.calls[0], project(server.calls[0].project));
  ui.readServer(cx, "Alpha");
  await reply(find("Alpha"), strand);
  ui.serverScope("inner", cx);
  ui.inspectServer(ui.serverView.nodes.find(n => n.id === "x"), cx);
  const chat = { provider: "Claude", id: "claude:00000000-0000-4000-8000-000000000000", bead: "c", title: "A chat", space: "s", cwd: "/p" };
  const steps = { provider: "Test", id: "test:1", bead: "t", title: "Check it", space: "s", graph: "g" };
  await reply(server.calls[0], [chat, steps]);
  assert.match(screen(), /Not available without Local Beads/);
  assert.ok(!ids(ui, cx).some(id => id.startsWith("details-") || id === "session-1"));
  ui.openChat(ui.beadPanel.matches[1], cx);
  assert.match(ui.beadPanel.error, /Local Beads, which is off/);
  // A linked chat that is still open is a pane, not a local graph.
  ui.chatTarget = m => ({ ...m, address: "t", pane: "existing" });
  await tap(ui, cx, "session-0");
  assert.deepEqual(server.actions, [["pane.focus", { pane: "existing" }], "close"]);
});

test("remote only outlasts a missing client or a failed read until amy says otherwise", async () => {
  server.store = new Map([["strand:remote-only", "1"]]);
  for (const fail of [missing, reply, call => reply(call, { viewer: "local", remoteOnly: true })]) {
    const { ui, cx, screen } = view();
    await fail(find(""));
    assert.equal(ui.page, "server");
    assert.match(screen(), /Cannot read Amythest\. Check amy strand and your connection/);
    assert.ok(!ids(ui, cx).includes("local"));
    assert.equal(server.calls.length, 0);
    assert.equal(server.store.get("strand:remote-only"), "1");
  }
  const { ui } = view();
  await reply(find(""), { viewer: "local" });
  assert.deepEqual([ui.page, server.calls.map(c => c.op)], ["home", ["list"]]);
  assert.equal(server.store.get("strand:remote-only"), "0");
});

test("without remote only, a missing client and test steps still open Local Beads", async () => {
  server.store = new Map();
  const first = view();
  await missing(find(""));
  assert.deepEqual([first.ui.page, server.calls.map(c => c.op)], ["home", ["list"]]);
  const { ui, cx } = await atStrand();
  assert.ok(ids(ui, cx).includes("local"));
  const steps = { provider: "Test", id: "test:1", bead: "t", title: "Check it", space: "s", graph: "g" };
  ui.beadPanel = { node: { id: "x", title: "x" }, files: [], matches: [steps] };
  assert.ok(ids(ui, cx).includes("session-0"));
  ui.openChat(steps, cx);
  assert.deepEqual([ui.page, server.calls.map(c => c.op)], ["home", ["list"]]);
});

test("Browse keeps project chips, private web shortcuts and native workspaces separate", async () => {
  server.store = new Map();
  server.spaces = [{id:"desk",name:"Local desk",machine:null,active:true,tabs:[{id:"one"}]}];
  const data = {...list("a",["Alpha","Beta","Unsorted"]),areas:[
    {name:"Parked area",projects:["Alpha"],items:[{key:"p",title:"History",placement:"parked"}]},
    {name:"Build",projects:["Beta","Missing","Beta"],items:[
      {key:"b & c",title:"Private item",pinned:true},{key:"n",title:"Other link"}]},
    {name:"Library",projects:[],items:[{key:"read",title:"Reading list"}]},
  ]};
  try {
    const {ui,cx,screen,chip} = view();
    await reply(find(""),data);
    while (server.calls.length) await reply(server.calls[0],project(server.calls[0].project));
    assert.match(screen(), /Browse by area.*Active.*Build.*Private item.*Other areas.*Parked area.*Library.*Reading list.*Other projects.*Unsorted/);
    assert.doesNotMatch(screen(), /Missing|Other link/);
    assert.equal(all(ui.render(cx)).filter(e => e.id_ === "project-1").length,1);
    assert.match(words(chip("Alpha","progress")),/1 In progress/);
    assert.match(words(chip("Beta","done")),/1\/2/);
    await tap(ui,cx,"more-area-0");
    assert.match(screen(), /Other link/);
    await tap(ui,cx,"area-item-b & c");
    await tap(ui,cx,"strand-focus");
    ui.openServerURL("https://example.invalid/notes/strand/?tab=browse&item=unknown",cx);
    ui.openServerURL("https://untrusted.invalid/strand/focus",cx);
    assert.deepEqual(server.opened,["https://example.invalid/notes/strand/?tab=browse&item=b%20%26%20c",
      "https://example.invalid/notes/strand/focus"]);
    assert.doesNotMatch(JSON.stringify([...server.store]),/Private item|Reading list|Local desk/);
    assert.deepEqual(server.actions,[]);
    await tap(ui,cx,"browse-space-desk");
    assert.deepEqual(server.actions,["close",["space.select",{id:"desk"}]]);
    chip("Beta","progress").on_click_({},cx);
    await reply(find("Beta"),project("Beta"));
    assert.equal(ui.remote.project,"Beta");
    assert.equal(ui.activityKind,"progress");
    assert.match(screen(),/← Areas/);
  } finally { delete server.spaces; }
});

test("ordinary opens show areas and let the same account resume a saved graph", async () => {
  server.spaces = [{id:"desk",name:"Local desk",machine:null,active:true,tabs:[]}];
  const saved = JSON.stringify({key:key("a","Alpha"),scope:"g"});
  server.store = new Map([["strand:position:desk",saved]]);
  const areas = [{name:"Alpha",projects:["Alpha"],items:[]}];
  try {
    const {ui,cx,screen} = view();
    await reply(find(""),{...list("a",["Alpha"]),areas});
    await reply(find("Alpha"),nested);
    assert.match(screen(), /Browse by area.*Resume Alpha/);
    assert.equal(server.store.get("strand:position:desk"),saved);
    await tap(ui,cx,"resume-project");
    await reply(find("Alpha"),nested);
    assert.equal(ui.scope,"g");
    ui.readServer(cx);
    await reply(find(""),{...list("b",["Alpha"]),areas});
    await reply(find("Alpha"),project("Alpha","b"));
    assert.doesNotMatch(screen(),/Resume Alpha/);
  } finally { delete server.spaces; }
});

test("clicking a project restores the group, selection and viewport across projects and side-panel resizes", async () => {
  server.spaces = [{id:"desk", active:true, tabs:[]}];
  server.store = new Map();
  const areas = [{name:"Area", projects:["Alpha","Beta"],items:[]}];
  async function browse() {
    await reply(find(""),{...list("a",["Alpha","Beta"]),areas});
    await reply(find("Alpha"),nested);
    await reply(find("Beta"),project("Beta"));
  }
  try {
    const {ui,cx} = view();
    await browse();
    await tap(ui,cx,"project-0");
    await reply(find("Alpha"),nested);
    ui.serverScope("inner",cx);
    ui.inspectServer(ui.serverView.nodes.find(n => n.id === "x"),cx);
    await reply(server.calls[0],[]);
    const position = {x:-480,y:38,z:1.4};
    ui.view = position;
    ui.showDone = true;
    await tap(ui,cx,"server");
    await browse();
    await tap(ui,cx,"project-1");
    await reply(find("Beta"),project("Beta"));
    await tap(ui,cx,"server");
    await browse();
    await tap(ui,cx,"project-0");
    await reply(find("Alpha"),nested);
    assert.equal(ui.scope,"inner");
    assert.equal(ui.beadPanel.node.id,"x");
    assert.equal(ui.showDone,true);
    const el = all(ui.render(cx)).find(e => e.id_ === "surface");
    for (const width of [780,450,900]) {
      el.on_size_change_({width,height:650},cx);
      assert.deepEqual(ui.view,position);
    }
    await reply(server.calls[0],[]);
    ui.serverBack(cx);
    ui.render(cx);
    ui.serverScope("inner",cx);
    assert.deepEqual(ui.view,position);
    ui.render(cx);
    const reopened = view();
    await reply(find(""),{...list("a",["Alpha","Beta"]),areas});
    assert.deepEqual(pending(),["Alpha"]);
    await reply(find("Alpha"),nested);
    assert.equal(reopened.ui.scope,"inner");
    assert.deepEqual(reopened.ui.view,position);
    await tap(reopened.ui,reopened.cx,"server");
    await browse();
    const again = view();
    await browse();
    assert.match(again.screen(),/Browse by area/);
  } finally { delete server.spaces; }
});

test("the Browse Canvas shortcut opens the current session's sole drawing with the exact target", async () => {
  server.spaces = [{id:"desk",active:true,tabs:[{id:"tab"}]}];
  server.panes = [{tab:"tab",pane:"p",terminal:"t",app:"codex"}];
  server.terminals = [{address:"t",state:"live",created_ms:42}];
  server.focused = {space:"desk",pane:"p"};
  server.links = [[key("a","Alpha"),[{space:"desk",bead:"w",provider:"Codex",id:"codex:session",terminalKey:"hc:t:42"}]]];
  try {
    const {ui,cx} = await loaded();
    await tap(ui,cx,"canvas-project-0");
    await reply(find("Alpha"),project("Alpha"));
    assert.equal(server.calls[0].bead,"w");
    await reply(server.calls[0],{base,project:"Alpha",bead:"w",items:[{id:"abcdefghijkl",title:"Plan",rev:1}]});
    assert.deepEqual(server.actions,[["pane.split",{direction:"right",mod:"amythest-canvas",
      props:{id:"abcdefghijkl",attached:true,target:{project:"Alpha",key:key("a","Alpha"),bead:"w",title:"Private title"}}}],"close"]);
    server.terminals[0].created_ms++;
    assert.equal(ui.currentBead("Alpha"),undefined);
  } finally { for(const k of ["spaces","panes","terminals","focused","links"]) delete server[k]; }
});

test("the open sidebar and graph agree as a ready task starts and stops working", async () => {
  const member = {space:"desk", id:"hc:t:42", provider:"Codex", bead:"w"};
  server.links = [[key("a","Alpha"),[member]]];
  server.spaces = [{id:"desk",tabs:[{id:"tab"}]}];
  server.panes = [{tab:"tab",pane:"p",terminal:"t"}];
  server.terminals = [{address:"t",state:"live",created_ms:42}];
  server.agents = [{address:"t",app:"codex",status:"working"}];
  try {
    const data = project("Alpha");
    Object.assign(data.nodes[0], {column:"ready",type:"task",provider:""});
    const {ui,cx} = await atStrand(data);
    await tap(ui,cx,"node-w");
    await reply(server.calls[0],[{...member,title:"Test chat"}]);
    function check(label) {
      const elements = all(ui.render(cx));
      const header = elements.find(el => el.id_ === "bead-status");
      assert.equal(words(header),label);
      assert.ok(words(elements.find(el => el.id_ === "node-w")).includes(label));
      if (label === "Working") assert.match(header.tooltip_,/Ready/);
    }
    check("Working");
    server.agents[0].status = "idle";
    check("Ready");
    server.agents[0].status = "working";
    check("Working");
    server.terminals[0].created_ms++;
    check("Ready");
  } finally { for (const k of ["spaces","panes","terminals","agents","links"]) delete server[k]; }
});

test("a task waiting on reviews can submit without claiming or closing", async () => {
  const {ui,cx,screen} = await loaded();
  const data = {...project("Alpha",null,0),area_revision:"rev",area_root:"a",manual_actions:true,nodes:[
    {id:"a",type:"epic",level:"area",title:"Alpha"},
    {id:"w",parent:"a",type:"task",level:"task",status:"open",blocked:true,column:"ready",title:"Compare",
      review_only:true,manual_reason:"Waiting for prerequisites to close"},
  ]};
  ui.readServer(cx,"Alpha");
  await reply(find("Alpha"),data);
  ui.inspectServer(ui.serverView.nodes[0],cx);
  const writes=[];
  ui.areaWrite = (_,action,args)=>writes.push([action,...args]);
  assert.match(screen(),/Waiting for prerequisites/);
  assert.doesNotMatch(screen(),/Close bead|Claim/);
  await tap(ui,cx,"area-review");
  assert.deepEqual(writes,[["status","-bead","w","-status","done"]]);
});

test("area decisions separate acknowledgment, choice, approval and delivery", async () => {
  const {ui,cx,screen} = await loaded();
  const request = {id:"request", question:"Where to start?", options:["Lab","Staging"], session:"research",
    report:"a".repeat(64),state:"pending"};
  const data = {...project("Alpha",null,0),area_revision:"version",area_root:"a",nodes:[
    {id:"a",type:"epic",level:"area",title:"Alpha"},
    {id:"w",parent:"a",type:"task",level:"task",status:"in_progress",blocked:true,column:"ready",title:"Compare",request},
  ]};
  ui.readServer(cx,"Alpha");
  await reply(find("Alpha"),data);
  ui.inspectServer(ui.serverView.nodes[0],cx);
  const writes=[];
  ui.areaWrite = (_,action,args)=>writes.push([action,...args]);
  assert.match(screen(),/Where to start/);
  assert.doesNotMatch(screen(),/Approve choice|Send to Review|Discard/);
  await tap(ui,cx,"request-report");
  assert.deepEqual(server.opened,[base+"/_report/"+request.report+".html"]);
  await tap(ui,cx,"request-ack");
  await tap(ui,cx,"request-option-1");
  const target = ["-bead","w","-request","request"];
  assert.deepEqual(writes,[["ack",...target]]);
  await tap(ui,cx,"request-approve");
  assert.deepEqual(writes[1],["decide",...target,"-kind","approve","-choice","2","-text",""]);
  ui.beadPanel.response.set_value("Try again");
  await tap(ui,cx,"request-changes");
  assert.deepEqual(writes[2],["decide",...target,"-kind","changes","-text","Try again"]);
  Object.assign(ui.remote.nodes[1].request,{state:"approved",choice:2,by:"owner",at:"today"});
  assert.match(screen(),/Approved · Staging .*Awaiting delivery/);
  ui.inspectServer(ui.serverView.nodes[0],cx);
  const watch = server.calls.find(c=>c.op==="receipt");
  assert.deepEqual(watch.args,["strand","list","-bead","w","-request","request","-wait-receipt"]);
  await reply(watch,{bead:{id:"w",requests:[{id:"request",received_at:"now"}]}});
  Object.assign(request,{state:"approved",choice:2,by:"owner",at:"today",received_at:"now"});
  await reply(find("Alpha"),data);
  assert.match(screen(),/Received · now/);
});

test("small areas keep completed prerequisites in the graph unless explicitly hidden",async()=>{
  const data={...project("Alpha",null,0),area_root:"root",area_revision:"r",nodes:[
    {id:"root",type:"epic",level:"area",title:"Test area"},
    {id:"p",parent:"root",type:"epic",level:"project",title:"Test"},
    {id:"a",parent:"p",type:"task",level:"task",title:"Another prereq",column:"done",status:"closed"},
    {id:"b",parent:"p",type:"task",level:"task",title:"Test bead",column:"in_progress",dependencies:[{type:"blocks",depends_on_id:"a"}]},
  ]};
  const {ui,cx,screen}=await atStrand(data);
  ui.serverScope("p",cx);
  assert.match(screen(),/Hide 1 done/);
  assert.deepEqual(ui.scene.wires,[{from:"a",to:"b",handoff:false}]);
  await tap(ui,cx,"mode-list");
  assert.ok(ids(ui,cx).includes("list-a"));
  await tap(ui,cx,"server-done");
  assert.match(screen(),/Show 1 done/);
  assert.ok(!ids(ui,cx).includes("list-a"));
  assert.deepEqual(ui.scene.wires,[]);
  await tap(ui,cx,"server-done");
  assert.equal(ui.scene.wires.length,1);
});

// Optionally replay an actual "amy strand -project" response. Fixtures are
// overlaid on empty projects in memory. No network or writes, even on failure.
async function largeBoard(tasks, index=0) {
  const data=process.env.STRAND_TEST_AREA ? JSON.parse(readFileSync(process.env.STRAND_TEST_AREA,"utf8")) :
    {...project("Alpha",null,0),area_root:"root",area_revision:"r",nodes:[
      {id:"root",type:"epic",level:"area",title:"Test Area"},
      ...["Sparse","Chain"].map(id=>({id,title:id,type:"epic",level:"project",parent:"root"})),
    ]};
  const scope=data.nodes.filter(n=>n.level==="project" && n.parent===data.area_root &&
    !data.nodes.some(child=>child.parent===n.id))[index];
  assert.ok(scope,"Supply an area with two empty projects");
  data.nodes.push(...tasks.map(t=>({...t,parent:scope.id,type:"task",level:"task"})));
  const view=await atStrand(data);
  view.ui.serverScope(scope.id,view.cx);
  return view;
}

test("large boards: spot active work and find a hidden completed task by ID",async()=>{
  const {ui,cx,screen}=await largeBoard(Array.from({length:72},(_,i)=>({
    id:"id-"+i,title:"Work "+i,rank:i===69?0:2,
    column:i<58?"done":i===71?"in_progress":"ready",blocked:i===70,claimable:i>=58&&i<70,
  })));
  assert.match(screen(),/14 shown.*Working 1.*Work 71.*Waiting 1.*Work 70.*Ready 12/);
  assert.equal(ids(ui,cx).filter(id=>id.startsWith("list-id-")).length,14);
  assert.ok(screen().indexOf("Work 69")<screen().indexOf("Work 58"));
  const view={x:54,y:-40,z:.85};
  ui.view=view;
  await tap(ui,cx,"list-id-71");
  await tap(ui,cx,"server-done");
  assert.equal(ui.beadPanel.node.id,"id-71");
  assert.deepEqual(ui.view,view);
  await tap(ui,cx,"server-done");
  assert.equal(ui.beadPanel.node.id,"id-71");
  ui.render(cx).on_key_down_({keystroke:"cmd-f"},cx);
  ui.boardSearch.set_value("id-37");
  await tap(ui,cx,"list-id-37");
  assert.equal(ui.beadPanel.node.id,"id-37");
  await tap(ui,cx,"clear-board-search");
  assert.equal(ui.serverView.showDone,false);
  assert.ok(!ids(ui,cx).includes("list-id-37"));
  await tap(ui,cx,"server-done");
  await tap(ui,cx,"page-next");
  assert.equal(ui.listPage,1);
  ui.boardSearch.set_value("id-37");
  await tap(ui,cx,"list-id-37");
  assert.equal(ui.beadPanel.node.id,"id-37");
  await tap(ui,cx,"clear-board-search");
  assert.equal(ui.listPage,1);
  await tap(ui,cx,"server-done");
  assert.equal(ui.beadPanel.node.id,"id-37");
  ui.boardSearch.set_value("id-39");
  await tap(ui,cx,"list-id-39");
  assert.equal(ui.beadPanel.node.id,"id-39");
  await tap(ui,cx,"mode-graph");
  assert.ok(ids(ui,cx).includes("surface"));
  assert.deepEqual(ui.view,view);
});

test("large boards: scale and navigation keep the full title and graph location",async()=>{
  const long="Document all acceptance checks for the release ".repeat(5)+"end of title";
  const {ui,cx,screen}=await largeBoard(Array.from({length:600},(_,i)=>({
    id:"closed-"+i,rank:i,title:i===85?long:"Task "+i,column:"done",status:"closed",
  })));
  const view=ui.view={x:99,y:45,z:.76};
  await tap(ui,cx,"server-done");
  await tap(ui,cx,"page-next");
  for(let page=0;page<10;page++) {
    ui.listPage=page;
    assert.equal(ids(ui,cx).filter(id=>id.startsWith("list-closed-")).length,60);
  }
  ui.listPage=1;
  assert.ok(screen().includes(long));
  await tap(ui,cx,"list-closed-85");
  await tap(ui,cx,"mode-graph");
  assert.equal(ui.beadPanel.node.id,"closed-85");
  assert.deepEqual(ui.view,view);
  await tap(ui,cx,"mode-list");
  assert.equal(ui.listPage,1);
  assert.ok(ids(ui,cx).includes("list-closed-85"));
});

test("large boards: follow a 15-task dependency chain in Graph and List",async()=>{
  const {ui,cx}=await largeBoard(Array.from({length:15},(_,i)=>({
    id:"t-"+i,title:"Task "+i,column:"ready",blocked:i>0,
    dependencies:i?[{type:"blocks",depends_on_id:"t-"+(i-1)}]:[],
  })),1);
  assert.ok(ids(ui,cx).includes("surface"));
  assert.equal(ui.scene.wires.length,14);
  for(let i=0;i<14;i++) assert.deepEqual(ui.scene.wires[i],{from:"t-"+i,to:"t-"+(i+1),handoff:false});
  ui.inspectServer(ui.serverView.nodes.find(n=>n.id==="t-0"),cx);
  await tap(ui,cx,"mode-list");
  assert.equal(ui.beadPanel.node.id,"t-0");
  await tap(ui,cx,"list-t-1");
  await tap(ui,cx,"mode-graph");
  assert.equal(ui.beadPanel.node.id,"t-1");
});

test("open by ID finds an area from Browse, ignores stale replies and keeps Done hidden",async()=>{
  const name="Area · Example", id="a0000000000-0123456789abcdef";
  const result={endpoint:base.slice(0,-7),hits:[{kind:"bead",match:"id",bead:id,title:"Found",project:name,href:base+"/?bead="+id}]};
  server.store=new Map();
  const {ui,cx}=view();
  await reply(find(""),{...list("a",[name]),area_revision:"r"});
  await reply(find(name),project(name));
  assert.ok(ids(ui,cx).includes("find-bead"));
  ui.boardSearch.set_value(" "+id.toUpperCase()+" ");
  await tap(ui,cx,"find-bead");
  const pending=server.calls.find(c=>c.op==="search");
  assert.equal(pending.query,id);
  ui.boardSearch.set_value("another");
  await reply(pending,result);
  assert.equal(find(name),undefined);
  ui.boardSearch.set_value(id);
  await tap(ui,cx,"find-bead");
  await reply(server.calls.find(c=>c.op==="search"),result);
  await reply(find(name),{...project(name),area_revision:"r",area_root:"home",nodes:[
    {id:"home",level:"area",type:"epic",title:"Example"},
    {id:"branch",parent:"home",level:"project",type:"epic",title:"Branch"},
    {id,title:"Found",level:"task",type:"task",parent:"branch",column:"done"},
    ...Array.from({length:14},(_,i)=>({id:"item-"+i,parent:"branch",title:"Other",column:"ready"})),
    {id:"elsewhere",parent:"home",level:"task",title:"Elsewhere",column:"ready"},
  ]});
  assert.equal(ui.scope,"branch");
  assert.equal(ui.beadPanel.node.id,id);
  assert.equal(ui.serverView.showDone,false);
  ui.boardSearch.set_value("elsewhere");
  ui.openBeadID(cx);
  assert.equal(ui.beadPanel.node.id,"elsewhere");
  assert.equal(ui.scope,"branch");
});

test("an archived area keeps its open General project readable without offering creation",async()=>{
  const data={...project("Alpha",null,0),manual_actions:true,area_root:"a",area_revision:"r",nodes:[
    {id:"a",type:"epic",level:"area",title:"Proof",status:"deferred"},
    {id:"p",type:"epic",level:"project",parent:"a",title:"General",status:"open",column:"ready",blocked:true},
    {id:"t",type:"task",level:"task",parent:"p",title:"Better voices",status:"backlog",column:"backlog",blocked:true},
  ]};
  const {ui,cx,screen}=await atStrand(data);
  assert.match(screen(),/Proof is archived/);
  ui.serverScope("p",cx);
  assert.match(screen(),/Proof is archived.*No strand/);
  assert.ok(!ids(ui,cx).includes("new-task"));
  ui.inspectServer(ui.serverView.nodes[0],cx);
  assert.match(screen(),/Read-only · Proof is archived/);
  assert.ok(!ids(ui,cx).includes("delete-bead"));
  ui.remote.nodes[0].status="open";
  ui.serverScope("p",cx);
  assert.ok(ids(ui,cx).includes("new-task"));
});

test("manual actions preview the exact server revision and cancel without writing",async()=>{
  const data={...project("Alpha",null,0),manual_actions:true,area_root:"a",area_revision:"r",nodes:[
    {id:"a",type:"epic",level:"area",title:"Platform"},
    {id:"p",type:"epic",level:"project",parent:"a",title:"Lab",status:"open",column:"ready"},
  ]};
  const {ui,cx,screen}=await atStrand(data);
  ui.inspectServer(ui.serverView.nodes[0],cx);
  const writes=[];
  ui.areaWrite=(_,action,args)=>writes.push([action,...args]);
  await tap(ui,cx,"manual-close");
  ui.remote.nodes[1].status="closed";
  await tap(ui,cx,"manual-reopen");
  assert.deepEqual(writes,[["close","-bead","p"],["reopen","-bead","p"]]);
  const plan={revision:"r",cascade:false,items:[{id:"p",title:"Lab"}],confirm:"one"};
  await tap(ui,cx,"delete-bead");
  await reply(server.calls[0],plan);
  await tap(ui,cx,"delete-cancel");
  assert.equal(writes.length,2);
  await tap(ui,cx,"delete-bead");
  await reply(server.calls[0],plan);
  await tap(ui,cx,"delete-cascade");
  assert.ok(!ids(ui,cx).includes("delete-confirm"));
  await reply(server.calls[0],{...plan,cascade:true,items:[...plan.items,{id:"c",title:"Delivery"}],links:["Outside depends on Delivery"],confirm:"two"});
  assert.match(screen(),/Delete 2 beads.*Delivery c.*Outside depends on Delivery/);
  await tap(ui,cx,"delete-confirm");
  assert.deepEqual(writes[2],["delete","-bead","p","-cascade","-confirm","two"]);
});

test("Restart claims a waiting task for the current Herdr space",async () => {
  const {ui,cx,screen} = await loaded();
  const data = {...project("Alpha",null,0),area_revision:"rev",area_root:"a",manual_actions:true,nodes:[
    {id:"a",type:"epic",level:"area",title:"Alpha"},
    {id:"w",parent:"a",type:"task",level:"task",status:"open",claimable:true,restart:true,column:"ready",title:"Manual"},
  ]};
  ui.readServer(cx,"Alpha");
  await reply(find("Alpha"),data);
  ui.inspectServer(ui.serverView.nodes[0],cx);
  const writes=[];
  ui.areaWrite = (_,action,args)=>writes.push([action,...args]);
  assert.match(screen(),/Waiting for restart/);
  await tap(ui,cx,"area-claim");
  assert.deepEqual(writes,[["restart","-bead","w","-session","herdr:"+ui.originSpace]]);
});
