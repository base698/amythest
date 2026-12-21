import test from "node:test";
import assert from "node:assert/strict";
import { openAction, locateSession, strandArtifactLink } from "./graph.js";
import { teamModel } from "./teams.js";
import { readPosition, restoredProject, writePosition } from "./position.js";

const local = new Map();
const memory = {getItem:key => local.get(key), setItem:(key, value) => local.set(key,value), removeItem:key => local.delete(key)};
const key = "7".repeat(32);

const report = "https://example.invalid/notes/kanban/api/strand/artifact?project=Demo+lab&bead=a&path=docs%2Freport.html";
test("pasted reports retain the requested HTML view, publication and section", () => {
  const pin = "a1".repeat(32);
  const link = strandArtifactLink(report + "&publication=" + pin + "&view=goal#results");
  const canonical = report.replace("+", "%20") + "&publication=" + pin;
  assert.equal(link.preview, canonical + "&view=goal#results");
  assert.equal(link.raw, canonical + "&view=raw#results");
  assert.equal(link.name, "report.html");
  assert.deepEqual(strandArtifactLink(link.preview), link);
  for (const view of ["preview", "raw"]) {
    const ordinary = strandArtifactLink(report + "&view=" + view);
    assert.equal(ordinary.preview, report.replace("+", "%20") + "&view=preview");
    assert.equal(ordinary.raw, report.replace("+", "%20") + "&view=raw");
  }
});

test("only direct, unambiguous Strand report links are attachable", () => {
  const goal = report + "&view=goal";
  for (const url of [goal.replace(".html", ".md"), goal.replace("docs", ".."), goal.replace("example", "me@example"),
    goal + "&view=raw", goal + "&token=secret", goal + "&publication=wrong", goal + "&publication=" + "0".repeat(64) + "&publication=x",
    goal + "#access_token=x", report + "&publication=" + "1".repeat(64), report + "&view=invalid"]) {
    assert.equal(strandArtifactLink(url), null, url);
  }
});

test("old default positions use automatic Done visibility until explicitly changed",()=>{
  memory.setItem("strand:position:legacy",JSON.stringify({key,showDone:false}));
  assert.equal(readPosition(memory,"legacy").showDone,undefined);
  for(const showDone of [true,false,undefined]){
    writePosition(memory,"legacy",{key,showDone});
    assert.equal(readPosition(memory,"legacy").showDone,showDone);
  }
});

test("positions restore only within a workspace and a verified project list", () => {
  const saved = {key, scope:"group", bead:"task", activity:"", showDone:true, view:{x:1,y:2,z:0.8}};
  writePosition(memory, "a", {...saved, title:"private", id:"private", view:{...saved.view, extra:"private"}});
  assert.ok(!JSON.stringify([...local.values()]).includes("private"));
  const entry = readPosition(memory,"a");
  assert.deepEqual(entry,{...saved,local:"",reopen:false});
  assert.equal(readPosition(memory,"b"),null);
  const list = {projects:["demo"], keys:{demo:key}};
  assert.equal(restoredProject(list, entry),"demo");
  assert.equal(restoredProject({...list,keys:{}},entry),null);
  assert.equal(restoredProject({...list,projects:[]},entry),null);
  writePosition(memory, "a", null);
  assert.equal(readPosition(memory,"a"),null);
  writePosition(memory,"b",{local:"branch",view:{x:1,y:1,z:-3}});
  assert.equal(readPosition(memory,"b").view,null);
});

test("a completed chat uses the live pane first and a saved provider ID second", () => {
  const id="00000000-0000-4000-8000-000000000000";
  const m={provider:"Claude",id:"claude:"+id,terminalKey:"hc:t:4",beadStatus:"closed",title:"Example",cwd:"/project"};
  const live={id:m.terminalKey,provider:m.provider,pane:"p",address:"t",status:"idle",space:{id:"other",name:"Other"}};
  assert.deepEqual(openAction(locateSession(m,"space",[live]),"space"),["pane.focus",{pane:"p"}]);
  const resume=openAction(locateSession(m,"space",[]),"space");
  assert.equal(resume[0],"tab.new");
  assert.deepEqual(resume[1].argv,["claude","--resume",id]);
  assert.equal(openAction({...m,helper:true},"space"),null);
  assert.equal(openAction({...m,id:"hc:t:4"},"space"),null);
});

const live=["root","parent","child"].map(address => ({address,created_ms:7,state:"live"}));
const agents=live.map(t=>({address:t.address,tab:t.address,status:"idle"}));
const spaces=[{tabs:agents.map(a=>({id:a.tab}))}];
const panes=agents.map(a=>({tab:a.tab,terminal:a.address}));
const links=[{key:"hc:parent:7",parent:"hc:root:7",closed:true},{key:"hc:child:7",parent:"hc:parent:7",closed:true}];

test("hierarchy can cross spaces and only closed quiet leaves can be parked", () => {
  const grouped = teamModel(links,live,agents,spaces,panes);
  assert.deepEqual([...grouped.parents],[["parent","root"],["child","parent"]]);
  assert.deepEqual(grouped.finished,[{key:links[1].key,tab:"child"}]);
  for(const patch of [{pinned:true},{focused:true},{status:"blocked"},{status:"working"},{status:"done"}]){
    assert.deepEqual(teamModel(links,live,[...agents.slice(0,-1),{...agents[2],...patch}],spaces,panes).finished,[]);
  }
  assert.deepEqual(teamModel(links,live,agents,spaces,[...panes,panes[2]]).finished,[]);
  assert.deepEqual(teamModel([...links,{...links[1],closed:false}],live,agents,spaces,panes).finished,[]);
  assert.deepEqual(teamModel(links,live,agents,[{tabs:[{id:"child",active:true}]}],panes).finished,[]);
});

test("cycles, ambiguous owners and recycled terminals cannot park a session", () => {
  const cyclic=[...links,{key:"hc:root:7",parent:"hc:child:7",closed:true}];
  assert.equal(teamModel(cyclic,live,agents,spaces,panes).parents.size,0);
  const ambiguous=[...links,{...links[1],parent:"hc:root:7"}];
  assert.equal(teamModel(ambiguous,live,agents,spaces,panes).parents.has("child"),false);
  const replaced=live.map(t=>({...t,created_ms:9}));
  assert.equal(teamModel(links,replaced,agents,spaces,panes).parents.size,0);
});

import { browseAreas, workspaceReviews } from "./workspace.js";

test("workspace review skips settled tabs and unknown activity", () => {
  const now = 10 * 86400000;
  const idle = {status:"idle", changed_at:1};
  const space = { name:"desk", tabs:[idle] };
  const review = options => workspaceReviews([{...space, ...options}], now);
  assert.deepEqual(review({}), ["desk idle for a week"]);
  assert.deepEqual(review({ active:true }), []);
  for (const tab of [{changed_at:null}, {changed_at:now}, {status:"working"}, {status:"blocked"}])
    assert.deepEqual(review({tabs:[idle, {...idle, ...tab}]}), []);
  const tabs = Array(8).fill({...idle,changed_at:null});
  assert.deepEqual(review({tabs:[...tabs, {...idle, settled:true}]}), []);
  assert.deepEqual(review({tabs:[...tabs, idle]}), ["desk has 9 open tabs"]);
});

test("area order follows live work, reviews, pins and progress while parked projects stay quiet", () => {
  const projects = ["Parked", "First pin", "Busy", "Queue", "Running", "Review", "Second pin", "Choice", "Later"];
  const areas = projects.map(name => ({name,projects:[name],items:[{
    key:name, pinned:name.endsWith("pin"),
    placement:({Parked:"parked",Choice:"decision",Later:"followup"})[name],
  }]}));
  const states = {
    Parked:{blocked:2}, Queue:{counts:{outstanding:500}}, Busy:{working:1},
    Running:{counts:{progress:3}}, Review:{counts:{review:1}},
  };
  const result = browseAreas({projects,areas},name => states[name]);
  assert.deepEqual(result.groups.map(g => g.name),
    ["Busy","Review","Choice","First pin","Second pin","Running","Later","Parked","Queue"]);
  assert.deepEqual(result.groups.filter(g => !g.rank).map(g => g.name),["Parked","Queue"]);
  assert.deepEqual(result.other,[]);
});
