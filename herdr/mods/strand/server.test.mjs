import test from "node:test";
import assert from "node:assert/strict";
import { beadFiles, boardRows, serverScene, serverActivity, liveDrawings, countCache, sameSource, limiter } from "./server.js";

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
  assert.equal(scene.placed.get("first").remoteState,"1 in progress");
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
  assert.equal(activity.progress, 1);
  assert.equal(activity.working, 0);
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

const key = n => String(n).repeat(32);
const storage = (value = null) => ({ value, getItem() { return this.value; }, setItem(_, v) { this.value = v; } });

test("the count cache keeps only opaque keys and numbers for the verified list", () => {
  const store = storage(), cache = countCache(store);
  cache.save(key(1), serverActivity(data));
  cache.save(key(2), serverActivity(data));
  assert.deepEqual(JSON.parse(store.value), {[key(1)]:[0,1,3,0], [key(2)]:[0,1,3,0]});
  const found = cache.open({projects:["Plan","New"], keys:{Plan:key(1), New:key(3)}});
  assert.deepEqual([...found], [["Plan", {cached:true, total:3, counts:{review:0, progress:1, outstanding:3, done:0}}]]);
  // Another account, endpoint or project has another key. Old entries go away.
  assert.deepEqual(Object.keys(JSON.parse(store.value)), [key(1)]);
  assert.equal(cache.open({projects:["Plan"], keys:{Plan:key(4)}}).size, 0);
  assert.equal(store.value, "{}");
});

test("a missing key, damaged storage or a failed write only disables the cache", () => {
  const store = storage(), cache = countCache(store);
  for (const bad of [undefined, "Plan", "__proto__", key(1) + "0"]) cache.save(bad, serverActivity(data));
  cache.drop(undefined);
  assert.equal(store.value, null);
  cache.save(key(1), serverActivity(data));
  const saved = store.value;
  assert.equal(cache.open({projects:["Plan"]}).size, 0);
  assert.equal(store.value, saved);
  const list = {projects:["Plan"], keys:{Plan:key(1)}};
  for (const bad of ["{", "null", "[]", "7", ...["x", [1,2,3], [1,2,3,-1], [0,0,"1",0], {title:"Plan"}].map(v => JSON.stringify({[key(1)]:v}))])
    assert.equal(countCache(storage(bad)).open(list).size, 0, bad);
  const full = { getItem: () => saved, setItem() { throw new Error("full"); } };
  countCache(full).save(key(2), serverActivity(data));
  assert.equal(countCache(full).open(list).size, 1);
});

test("a count must come from the endpoint and account of its list", () => {
  const list = {base:data.base, keys:{Plan:key(1)}};
  assert.ok(sameSource(list, "Plan", {base:data.base, keys:{Plan:key(1)}}));
  assert.ok(sameSource(list, "Plan", {base:data.base}));
  assert.ok(!sameSource(list, "Plan", {base:data.base, keys:{Plan:key(2)}}));
  assert.ok(!sameSource(list, "Plan", {base:"https://elsewhere.invalid/kanban", keys:{Plan:key(1)}}));
  assert.ok(!sameSource(list, "Plan", {viewer:"local"}));
});

test("the limiter bounds work and releases its slot after an error", async () => {
  const slot = limiter(2);
  let active = 0, peak = 0;
  const work = i => slot(async () => {
    peak = Math.max(peak, ++active);
    await new Promise(resolve => setImmediate(resolve));
    active--;
    if (i % 2) throw new Error("denied");
    return i;
  });
  const results = await Promise.allSettled([0,1,2,3,4,5].map(work));
  assert.deepEqual(results.map(r => r.status), ["fulfilled","rejected","fulfilled","rejected","fulfilled","rejected"]);
  assert.equal(peak, 2);
  assert.equal(await work(6), 6);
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

test("group goals and linked media retain the authorized origin and owner", () => {
  const group = { ...data.nodes[1], outputs:[{path:"demo.html", goal:true, href:"file:///private"}] };
  const card = { id:"card", parent:"first", related:[{project:"Source", bead:"source-a",
    outputs:[{path:"video/a & b.mp4", href:"file:///private"}]}] };
  const graph = {...data, nodes:[data.nodes[0], group, card]};
  const scene = serverScene(graph, group.id, size);
  assert.equal(scene.goalURL, data.base + "/api/strand/artifact?view=goal&project=Study%20%26%20preparation&bead=first&path=demo.html");
  assert.equal(scene.results.length, 0);
  assert.equal(serverScene(graph, "", size).goalURL, "");
  const [media] = beadFiles(graph, card);
  assert.equal(media.kind, "media");
  assert.equal(media.href, data.base + "/api/strand/artifact?view=preview&project=Source&bead=source-a&path=video%2Fa%20%26%20b.mp4");
});

test("Area projects, direct tasks, moves and discarded work share the web fixture", async () => {
  const {readFileSync} = await import("node:fs");
  const fixture = JSON.parse(readFileSync(new URL("../../../internal/strand/area/testdata/robotics.json",import.meta.url)));
  const data = {base:"https://fixture.invalid/kanban",project:"Area · Robotics",area_root:"r",
    nodes:fixture.nodes.filter(n => n.status!=="discarded").map(n=>({...n,type:n.issue_type,blocked:n.column==="blocked"}))};
  const ids=(id,expand=false,direct=false)=>serverScene(data,id,size,false,expand,direct).nodes.map(n=>n.id);
  assert.equal(serverScene(data,"",size).nodes[0].remoteState,"Working · 1 working · 1 blocked");
  assert.deepEqual(ids("p"),["s","t","y"]);
  const project = serverScene(data,"p",size);
  assert.match(project.nodes.find(n=>n.id==="s").nickname,/1 task left/);
  assert.equal(boardRows(data,project).rows.find(r=>r.node.id==="s").detail,"1 task left");
  assert.deepEqual(ids("p",false,true),["t","y"]);
  const task=data.nodes.find(n=>n.id==="t");
  task.parent="s";
  assert.deepEqual(ids("s"),["t","x"]);
  task.parent="p";
  assert.deepEqual(ids("p",true),["s","t","x","y"]);
});

test("hundreds of completed cards are searchable without expanding the graph",()=>{
  const cards={base:data.base,project:"Operations",nodes:[
    ...Array.from({length:600},(_,i)=>({id:"closed-"+i,title:"Archived task "+i,column:"done",card:{id:String(i)}})),
    {id:"second",rank:3,title:"A task",column:"ready"},{id:"first",rank:1,title:"B task",column:"ready"},
  ]};
  const scene=serverScene(cards,"",size);
  assert.ok(scene.preferList);
  assert.equal(scene.archived,600);
  assert.deepEqual(boardRows(cards,scene).rows.map(r=>r.node.id),["first","second"]);
  assert.equal(boardRows(cards,scene,{query:"archived 599"}).rows[0].node.id,"closed-599");
  const page=boardRows(cards,scene,{showDone:true,page:9});
  assert.equal(page.rows.length,60);
  assert.equal(page.pages,11);
  assert.equal(page.counts.get("Done"),600);
  const chain={base:data.base,project:"Linked",nodes:Array.from({length:15},(_,i)=>({
    id:"task-"+i,title:"Task "+i,column:"ready",dependencies:i?[{type:"blocks",depends_on_id:"task-"+(i-1)}]:[],
  }))};
  assert.equal(serverScene(chain,"",size).preferList,false);
});

test("area handoffs distinguish the claim, pending decision, restart, review and completion", () => {
  const lab = {base:data.base, project:"Area · Lab", area_root:"a", nodes:[
    {id:"a", type:"epic", level:"area", title:"Lab"},
    {id:"p", parent:"a", type:"epic", level:"project", title:"Demo", column:"in_progress", area_session:"strand-run:project"},
    {id:"w", parent:"p", type:"task", level:"task", title:"Direct", column:"in_progress", area_session:"strand-run:direct"},
    {id:"m", parent:"p", type:"task", level:"task", title:"Manual", column:"ready", claimable:true, restart:true},
    {id:"d", parent:"p", type:"task", level:"task", title:"Approval", column:"ready", blocked:true, request:{state:"pending",question:"Deploy?"}},
  ]};
  const rows = (parent, showDone=false) => boardRows(lab,serverScene(lab,parent,size),{showDone}).rows;
  assert.equal(rows("")[0].detail,"strand-run:project");
  const row = id => rows("p").find(r=>r.node.id===id);
  assert.equal(row("w").group,"Working");
  assert.equal(row("w").detail,"strand-run:direct");
  assert.equal(row("m").group,"Waiting");
  assert.equal(row("m").detail,"Waiting for restart");
  assert.equal(row("d").detail,"Deploy?");
  Object.assign(lab.nodes[2],{column:"verify",area_session:""});
  assert.equal(row("w").group,"Needs review");
  lab.nodes[2].column="done";
  assert.equal(row("w"),undefined);
  assert.equal(rows("p",true).find(r=>r.node.id==="w").group,"Done");
});
