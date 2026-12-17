// Drive the real view and panel with a synthetic host and server.
import test from "node:test";
import assert from "node:assert/strict";
import { registerHooks } from "node:module";

const stubs = {
  "gpui-kit": "export class View {} export const { div, image, svg, PathBuilder } = host.ui;",
  "gpui-base": "export const { h_flex, v_flex, Input, InputState, ScrollHandle } = host.ui;",
  "herdr": `export const { agents, appHome, checking, closeOverlay, exec, focused, hc, nextCommand, panes, props, run,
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
    if (["id", "tooltip", "on_click", "opacity"].includes(name)) return v => { el[name + "_"] = v; return proxy; };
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
globalThis.host = {
  ui: { div: element, image: element, svg: element, h_flex: element, v_flex: element, PathBuilder: {},
    Input: { new: element }, InputState: { new: input }, ScrollHandle: { new: () => ({ scroll_to_item() {} }) } },
  api: {
    appHome: () => "/synthetic", checking: () => false, nextCommand: () => new Promise(() => {}),
    agents: () => [], panes: () => [], terminals: () => [], spaces: () => [], focused: () => null,
    props: () => ({}), settings: () => ({}), theme: () => ({}),
    exec: (_, args) => new Promise(resolve => server.calls.push({ ...JSON.parse(args[2]), resolve })),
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
  const ui = new Strand(), cx = { notify() {}, stop_propagation() {}, timer: { after() {} },
    focus_handle: () => ({ focus() {} }), spawn: fn => fn(cx) };
  ui.init({}, cx);
  const chip = (name, kind) => all(ui.render(cx)).find(el => el.id_ === "status-" + name + "-" + kind);
  return { ui, cx, chip, screen: () => words(ui.render(cx)) };
}
async function loaded() {
  server.store = new Map();
  const v = view();
  await reply(find(""), list());
  while (server.calls.length) await reply(server.calls[0], project(server.calls[0].project));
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
  assert.equal(chip("Alpha", "working"), undefined);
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
  chip("Zeta", "working").on_click_({}, cx);
  assert.equal(ui.remote, null);
  await reply(server.calls.findLast(c => c.project === "Zeta"), project("Zeta"));
  assert.equal(ui.activityKind, "working");
  assert.equal(ui.activity.buckets.working[0].title, "Private title");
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
