import test from "node:test";
import assert from "node:assert/strict";
import { serverScene, liveDrawings } from "./server.js";

const size = {width: 1200, height: 740};
const data = {
  base: "https://example.invalid/notes/kanban", project: "Study & preparation",
  nodes: [
    {id: "root", type: "epic", title: "Plan"},
    {id: "first", type: "epic", parent: "root", title: "Prepare"},
    {id: "second", type: "epic", parent: "root", title: "Deliver"},
    {id: "a", parent: "first", title: "Controller", provider: "Claude", role: "Controller", column: "in_progress"},
    {id: "b", parent: "first", title: "Helper", role: "Helper", dependencies: [{type:"discovered-from",depends_on_id:"a"}],
      outputs:[{path:"index & notes.md",href:"file:///private"}], address:"local", review:"file:///review"},
    {id: "c", parent: "second", title: "Publish", inputs:["b"], blocked:true},
  ],
};

test("server view scopes links, aggregates status and never inherits local actions", () => {
  const {scene} = serverScene(data, "", size);
  assert.equal(scene.placed.size, 2);
  assert.equal(scene.placed.get("first").remoteState,"1 working");
  assert.equal(scene.placed.get("second").remoteState,"1 waiting");
  assert.deepEqual(scene.wires,[{from:"first",to:"second",handoff:true}]);
  const {nodes,results,scene:inner} = serverScene(data,"first",size);
  assert.equal(nodes.length,2);
  assert.ok(inner.placed.get("a").x < inner.placed.get("b").x);
  assert.equal(nodes[1].address,undefined);
  assert.equal(nodes[1].review,undefined);
  const link = new URL(results[0].href);
  assert.equal(link.origin,"https://example.invalid");
  assert.equal(link.searchParams.get("path"),"index & notes.md");
  assert.equal(link.searchParams.get("project"),data.project);
  assert.equal(link.searchParams.get("bead"),"b");
});

test("a cycle or an external endpoint cannot break the local renderer", () => {
  const extra = structuredClone(data);
  extra.nodes[3].inputs=["b","external"];
  const {scene} = serverScene(extra,"first",size);
  assert.ok(scene.placed.has("a") && scene.placed.has("b"));
  assert.ok(Number.isFinite(scene.height));
});

test("server chips count distinct tasks by containment and expose actionable paths", () => {
  const project = structuredClone(data);
  project.nodes.push(
    {id:"d", parent:"first", column:"verify", title:"Check draft"},
    {id:"e", parent:"second", column:"done", title:"Delivered"},
    {id:"gate", parent:"first", type:"gate", column:"done"},
  );
  project.nodes[5].waiting = [{kind:"prerequisite", bead:"b"}, {kind:"approval"}];
  const {activity, scene} = serverScene(project,"",size);
  assert.equal(activity.total, 5);
  assert.equal(activity.working, 1);
  assert.equal(activity.done, 1);
  assert.equal(activity.blocked, 1);
  assert.equal(activity.buckets.review[0].scope, "first");
  assert.equal(scene.placed.get("first").remoteState, "1 to review");
  assert.deepEqual(activity.buckets.outstanding.map(i => i.id), ["d","a","b","c"]);
  assert.deepEqual(activity.buckets.waiting[0].pending, ["Prerequisite · Helper","Approval unconfirmed"]);
  assert.deepEqual(activity.buckets.done[0].path, ["Plan","Deliver"]);
  const first = serverScene(project,"first",size);
  assert.equal(first.activity.total,3);
  assert.equal(first.activity.done,0);
  assert.equal(first.activity.buckets.waiting.length,0);
  assert.equal(first.nodes[0].address,undefined);
});

test("completed cards stay in totals and independent cards have no invented edges", () => {
  const project = {...data, nodes: ["ready","in_progress","done"].map((column,i) =>
    ({id:"row"+i, column, card:{board:"demo",id:"item"+i}, related:[{project:"Plan"}]}))};
  const top = serverScene(project,"",size);
  assert.equal(top.archived,1);
  assert.equal(top.linked,"Plan");
  assert.equal(top.nodes.length,2);
  assert.equal(top.activity.done,1);
  assert.equal(top.activity.total,3);
  assert.equal(top.activity.buckets.done[0].scope,"");
  assert.deepEqual(top.scene.wires,[]);
  assert.notEqual(top.scene.placed.get("row0").x,top.scene.placed.get("row1").x);
  const expanded = serverScene(project,"",size,true);
  assert.equal(expanded.nodes.length,3);
  assert.deepEqual(top.activity,expanded.activity);
});

test("native drawing links bind the active source, project and bead", () => {
  const item = {id:"abcdefghijkl", title:"Sketch", rev:2, editor:"file:///unexpected", command:"ignored"};
  const result = {project:data.project, base:data.base, bead:"a", items:[item]};
  assert.deepEqual(liveDrawings(data, "a", result), [{id:item.id, title:item.title, rev:2,
    editor:"https://example.invalid/notes/canvas/abcdefghijkl"}]);
  for (const patch of [{bead:"b"}, {project:"other"}, {base:"https://elsewhere.invalid/kanban"},
      {items:[item,item]}, {items:[{...item,id:"last"}]}, {items:[{...item,rev:-1}]}]) {
    assert.throws(() => liveDrawings(data, "a", {...result, ...patch}));
  }
});
