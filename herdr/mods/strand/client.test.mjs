import assert from "node:assert/strict";
import test from "node:test";
import { readAmy } from "./client.js";

const home = "/path with spaces";
const ok = data => ({ code: 0, stdout: JSON.stringify(data), stderr: "" });

test("canvas requests keep the project and bead as individual arguments", async () => {
  const project = "Two words & $HOME", bead = "wg-123";
  const exec = async (bin, args, options) => {
    assert.equal(bin, home + "/bin/amy");
    assert.deepEqual(args, ["strand", "-project", project, "-bead", bead, "-canvases"]);
    assert.equal(options.timeout, 16000);
    return ok({ drawings: [] });
  };
  assert.deepEqual(await readAmy(exec, home, { op:"viewer", project, bead, canvases:true }), { drawings: [] });
});

test("use PATH if the home binary cannot start, then local only for a missing catalog client", async () => {
  const calls = [];
  const exec = async bin => {
    calls.push(bin);
    if (bin === "amy") return ok({viewer:"amythest"});
    throw new Error("missing");
  };
  assert.equal((await readAmy(exec, home, {op:"viewer"})).viewer, "amythest");
  assert.deepEqual(calls, [home + "/bin/amy", "amy"]);
  const missing = async () => { throw new Error("missing"); };
  assert.equal((await readAmy(missing, home, {op:"viewer"})).viewer, "local");
  await assert.rejects(readAmy(missing, home, {op:"viewer", project:"A"}), /Cannot load/);
  await assert.rejects(readAmy(missing, home, {op:"workspace"}), /Cannot read/);
});

test("a denied or malformed response cannot switch binaries or expose server text", async () => {
  for (const result of [{code:1, stderr:"private"}, {code:0, stdout:"private"}, ok(null), ok([])]) {
    let calls = 0;
    await assert.rejects(readAmy(async () => { calls++; return result; }, home, {op:"viewer"}),
      { message:"Cannot load Strand. Check amy strand and your connection." });
    assert.equal(calls, 1);
  }
});

test("the panel requests only the display projection for the exact workspace", async () => {
  const space = {machine:"laptop", id:"studio"};
  const panel = {spaces:[space], space, pairing:{state:"none"}};
  const request = {op:"workspace", space};
  const exec = async (_, args) => {
    assert.deepEqual(args, ["workspace", "strand", "-panel", "-machine", "laptop", "-space", "studio"]);
    return ok(panel);
  };
  assert.deepEqual(await readAmy(exec, home, request), panel);
  for (const invalid of [{space:{...space, machine:"other"}}, {view:{draft:"private"}}, {pairing:null}]) {
    await assert.rejects(readAmy(async () => ok({...panel, ...invalid}), home, request), /Cannot read/);
  }
});

test("handoffs are requested for one exact project", async () => {
  const project = "Two words & $HOME";
  const exec = async (bin, args) => {
    assert.deepEqual(args, ["strand", "-project", project, "-routes"]);
    return ok({ routes: [] });
  };
  assert.deepEqual(await readAmy(exec, home, { op:"viewer", project, routes:true }), { routes: [] });
  await assert.rejects(readAmy(() => assert.fail(), home, { op:"viewer", routes:true }), /Cannot load/);
});

import { searchAmy, artifactHits } from "./client.js";

test("search asks amy for the configured server and keeps the query one argument", async () => {
  const q = "--json $HOME gait";
  const exec = async (bin, args) => {
    assert.equal(bin, home + "/bin/amy");
    assert.deepEqual(args, ["search", "-json", "-limit", "30", "--", q]);
    return ok({ endpoint: "https://netexplore.example/notes", hits: [
      { kind: "bead", title: "Gait", href: "https://netexplore.example/notes/kanban/_strand?bead=wg-1" },
      { kind: "note", title: "Elsewhere", href: "https://evil.example/x" },
      { kind: "note", title: "Sneaky", href: "https://netexplore.example/notesevil/x" },
    ]});
  };
  const { endpoint, hits } = await searchAmy(exec, home, q);
  assert.equal(endpoint, "https://netexplore.example/notes");
  assert.deepEqual(hits.map(h => h.title), ["Gait"]);
});

test("a local server works the same way, and failures never fall back to a local index", async () => {
  const local = async () => ok({ endpoint: "http://127.0.0.1:8639", hits: [{ kind: "note", title: "N", href: "http://127.0.0.1:8639/N" }] });
  assert.equal((await searchAmy(local, home, "n")).hits.length, 1);
  for (const result of [{code:1, stdout:"", stderr:"down"}, {code:0, stdout:"nope"}, ok({ hits: [] }), ok({ endpoint: "file:///x", hits: [] })]) {
    await assert.rejects(searchAmy(async () => result, home, "n"), /Search is unavailable/);
  }
});

test("server Work results light up the matching local artifact", () => {
  const artifacts = [{ target: "/Users/j/w/out/field-review.html" }, { target: "/Users/j/w/other.png" }];
  const hits = [{ kind: "work", path: "out/field-review.html", text: "report" }, { kind: "bead", title: "x" }];
  const found = artifactHits(hits, artifacts, "Field Review");
  assert.deepEqual([...found.keys()], ["/Users/j/w/out/field-review.html"]);
  assert.deepEqual(found.get("/Users/j/w/out/field-review.html").words, ["field", "review"]);
});

test("only the catalog asks for areas, with a narrow fallback for an older amy", async () => {
  const calls = [];
  const older = async (bin,args) => {
    assert.equal(bin,home + "/bin/amy");
    calls.push(args);
    return args.includes("-areas") ? {code:2, stderr:"flag provided but not defined: -areas\nUsage of amy strand:"} :
      ok({viewer:"amythest"});
  };
  await readAmy(older,home,{op:"viewer",areas:true});
  await readAmy(older,home,{op:"viewer",areas:true,project:"Beta"});
  assert.deepEqual(calls,[["strand","-areas"],["strand"],["strand","-project","Beta"]]);
  let attempts = 0;
  await assert.rejects(readAmy(async () => { attempts++; return {code:1,stderr:"denied"}; },
    home,{op:"viewer",areas:true}), /Cannot load/);
  assert.equal(attempts,1);
});
