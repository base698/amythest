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
