import { View } from "gpui-kit";
import { InputState, ScrollHandle } from "gpui-base";
import { agents, appHome, checking, closeOverlay, exec, focused, hc, home, nextCommand, panes, props,
  run, settings, spaces, terminals, theme, writeTextFile } from "herdr";
import { combine, wireInputs, fold, descendants, filter, boardScene, withStrands, liveSessions, sessionPanes, locateSession, linkedSessions, member, openAction, PR, project,
  snapshot, branchActivity, wouldCycle, startSession, isTest, testBoard, controllingSession, ancestors, canControl, strandArtifactLink, W, H } from "./graph.js";
import { readAmy, searchAmy, artifactHits } from "./client.js";
import { palette } from "./draw.js";
import { boardRows, serverScene, serverActivity, withSessions, beadFiles, liveDrawings, handoffRoutes, strandGraph, countCache, sameSource, limiter } from "./server.js";
import { render } from "./panels.js";
import { areaURL, pairingPlace, pairingURL, samePairing } from "./workspace.js";
import { projectPosition, readPosition, writePosition, restoredProject, readRemoteOnly, saveRemoteOnly } from "./position.js";

const empty = () => ({ sessions: [], artifacts: [], warnings: [] });
const clamp = (x, min, max) => Math.max(min, Math.min(max, x));

// Each render sees one consistent set of panes, even across nested graphs.
function sessionIndex(all) {
  const ps = panes(), ts = terminals(), reports = agents();
  const local = new Map(), locations = new Map();
  return {
    reports: new Map(reports.map(a => [a.address, a])),
    live(space) {
      if (!space) return [];
      if (!local.has(space.id)) local.set(space.id, liveSessions(space, ps, ts, reports));
      return local.get(space.id);
    },
    panes(space) {
      if (!space) return [];
      const key = space.machine || null;
      if (!locations.has(key)) locations.set(key, sessionPanes(space, all, ps, ts, reports));
      return locations.get(key);
    },
  };
}

export default class Strand extends View {
  init(_props, cx) {
    this.backend = appHome() + "/mods/strand/bridge.py";
    this.before = undefined;
    this.hits = new Map();
    this.found = [];
    this.folded = new Set();
    this.loadId = this.queryId = 0;
    this.prompt = InputState.new({ placeholder: "Optional first message, sent when the session starts" });
    this.boardSearch = InputState.new({placeholder:"Bead ID · Titles within a board"});
    this.listScroll = ScrollHandle.new();
    this.searchScroll = ScrollHandle.new();
    this.boardSearch.on("submit",(_,cx)=>this.openBeadID(cx));
    this.boardSearch.on("change",(_,cx)=>{
      this.lookupMessage="";
      this.searchPage=0;
      this.searchScroll.scroll_to_item(0);
      cx.notify();
    });
    this.areaInput = InputState.new({placeholder:"New bead title"});
    this.areaInput.on("change",(_,cx) => cx.notify());
    this.taskTitle = InputState.new({ placeholder: "Session name (optional)" });
    this.taskTitle.on("change", (_, cx) => cx.notify());
    this.prompt.on("change", (_, cx) => cx.notify());
    this.index = appHome() + "/mods/strand/index.py";
    this.graphs = [];
    this.page = "home";
    this.handle = cx.focus_handle();
    this.width = 1100;
    this.size = { width: 780, height: 600 };
    this.scroll = ScrollHandle.new();
    this.name = InputState.new({ placeholder: "Name this Strand" });
    this.input = InputState.new({ placeholder: "Search Amythest, sessions and artifacts…" });
    this.input.on("change", (_, cx) => {
      this.searchContent(cx);
      this.resetView();
      cx.notify();
    });
    this.name.on("change", (_, cx) => cx.notify());
    this.name.on("submit", (_, cx) => this.submit(cx));
    this.input.on("submit", (_, cx) => {
      if (this.page !== "board" || this.linking) return;
      const { results, nodes } = this.filtered;
      const first = nodes.find(n => !n.context) || this.visibleChild;
      if (results.length && (this.kind !== "all" || !first?.title.toLowerCase().includes(this.input.value().toLowerCase())))
        this.openFile(results[0], cx);
      else if (first) this.choose(first, cx);
    });
    this.revision = 0;
    this.history = empty();
    this.resetView();
    this.handle.focus();
    if (checking()) return;
    this.remoteOnly = readRemoteOnly(localStorage);
    this.countCache = countCache(localStorage);
    this.countSlot = limiter(4);
    const here = focused();
    this.originTerminal = here?.terminal || panes().find(p => p.pane === here?.pane)?.terminal || here?.agent;
    this.originSpace = here?.space || spaces().find(s => s.active)?.id;
    const jumpKey = here?.pane && "jump:" + here.pane;
    const jumped = readPosition(localStorage, jumpKey);
    if (jumped) writePosition(localStorage, jumpKey, null);
    this.readServer(cx, "", "", null, jumped || readPosition(localStorage, this.originSpace), !!jumped);
    const watch = cx => {
      // Re-read the current agent reports even while an open panel is idle.
      if (this.page === "server" && this.activityLinks?.size) cx.notify();
      if (!this.saving && !this.loading && !this.reading && !this.plan && !this.organize && !this.linking &&
          this.page !== "edit" && (this.page === "board" || this.page === "home")) {
        this.poll(cx);
      }
      cx.timer.after(5500, watch);
    };
    cx.timer.after(5500, watch);
    cx.spawn(async cx => {
      for (;;) {
        const command = await nextCommand();
        if (command === "local" && this.page === "server") this.local(cx);
        else if (command === "server" && this.page === "home" && this.serverEnabled) this.readServer(cx);
        else if (command.startsWith("project-") && this.page === "server") {
          const project = this.remote?.projects?.[Number(command.slice(8))];
          if (project) this.readServer(cx, project);
        } else if (command.startsWith("child-") && this.page === "server") {
          const n = this.serverView?.nodes.find(n => n.id === command.slice(6));
          if (n?.child) this.choose(n, cx);
        } else if (command.startsWith("bead-") && this.serverView) {
          const n = this.serverView.nodes.find(n => n.id === command.slice(5));
          if (n && !n.child) this.inspectServer(n, cx);
        } else if (command.startsWith("session-") && this.beadPanel) {
          const match = this.beadPanel.matches.find(m => m.bead === command.slice(8));
          if (match) this.openChat(match, cx);
        } else if (command === "canvases" && this.serverView) {
          this.pickDrawing(cx);
        } else if (command === "handoffs" && this.serverView) {
          this.readHandoffs(cx);
        } else if (command.startsWith("canvases-") && this.serverView) {
          const n = this.serverView.nodes.find(n => n.id === command.slice(9));
          if (n && !n.child) this.pickDrawing(cx, n);
        } else if (command === "parent" && this.page === "server") this.serverBack(cx);
        else if (command === "parent" && this.page === "board" && (this.parents?.length || this.returnToServer)) {
          this.back(cx);
        } else if (command === "organize" && this.page === "board") {
          this.manage(cx);
        } else if (command === "controller-jump" && this.page === "board" && this.controller?.pane) {
          this.jump(this.controller, cx);
        } else if (command.startsWith("handoff-") && this.page === "board") {
          const f = this.graph.flows?.[Number(command.slice(8))];
          if (f) this.editFlow(f, cx);
        } else if (command.startsWith("activity-") && (this.page === "board" || this.serverView)) {
          const kind = command.slice(9);
          if (Array.isArray(this.activity?.buckets[kind])) this.showActivity(kind, cx);
        } else if (command.startsWith("result-") && (this.page === "board" || this.serverView)) {
          const item = this.activity?.buckets[this.activityKind]?.find(i => i.key === command.slice(7));
          if (item) this.openResult(item, cx);
        } else if (command.startsWith("inspect-") && this.page === "board") {
          const m = [...this.model.sessions.values()].find(n => n.bead === command.slice(8));
          if (m) this.inspect(m, cx);
        } else if (command.startsWith("child-") && this.page === "board") {
          const child = this.childCards?.find(n => n.workgraph.id === command.slice(6));
          if (child) this.choose(child, cx);
        } else if (command.startsWith("branch-") && this.page === "board") {
          const m = this.graph.members.find(n => n.bead === command.slice(7));
          if (m) { this.owner = m.id; this.startMenu(); cx.notify(); }
        } else if ((command === "new" || command === "here") && this.page === "home") {
          this.edit(null, cx, command === "here");
        } else if (command.startsWith("open-") && !this.saving && this.page !== "edit") {
          this.local(cx, command.slice(5));
        }
      }
    });
  }

  async call(data) {
    if (data.op === "viewer" || data.op === "workspace") return readAmy(exec, home(), data);
    // Existing local graphs, terminal matches and the queue still use the
    // compatibility bridge. It remains the only writer for those graphs.
    let request = JSON.stringify(data);
    if (request.length > 32000) {
      const file = "request-" + Date.now() + "-" + Math.random().toString(36).slice(2) + ".json";
      const { root } = await this.call({ op: "root" });
      await writeTextFile(root + "/" + file, request, null);
      request = file;
    }
    const r = await exec("python3", ["-B", this.backend, request], { timeout: 240000 });
    if (r.code) throw new Error(r.stderr.trim().split("\n").pop() || "Strand backend failed.");
    return JSON.parse(r.stdout);
  }

  // Search asks the configured Amythest server (through amy), never a
  // local index. Its Work results also light up matching artifacts here.
  searchContent(cx) {
    const id = ++this.queryId, q = this.input.value().trim();
    this.hits = new Map();
    this.found = [];
    if (q.length < 2) return;
    cx.timer.after(170, cx => {
      if (id !== this.queryId) return;
      cx.spawn(async cx => {
        try {
          const { hits } = await searchAmy(exec, home(), q);
          if (id !== this.queryId) return;
          this.found = hits;
          if (this.model) this.hits = artifactHits(hits, this.model.artifacts, q);
          this.view = null;
        } catch (e) { if (id === this.queryId) this.note = e.message; }
        cx.notify();
      });
    });
  }

  // Every way into Local Beads comes through here.
  local(cx, id, target = null) {
    if (this.remoteOnly) return;
    this.returnToServer = target ? { project: this.remote.project, scope: this.scope, graph: id } : null;
    this.beadPanel = null;
    this.canvasPanel = this.routesPanel = this.remote = this.serverView = null;
    this.error = "";
    this.pageTo("home", cx);
    this.load(cx, id, target);
  }

  readServer(cx, project = "", scope = "", kind = null, resume = null, jump = false, canvasBead = "") {
    const sourceKey = this.remote?.keys?.[project];
    if (this.serverView) this.remember();
    this.pendingView = null;
    this.returnToServer = this.beadPanel = null;
    if (project !== this.remote?.project) {
      this.showDone = undefined;
      this.areaExpand = this.directOnly = false;
      this.resetList();
    }
    const id = ++this.loadId;
    this.revision++;
    this.graph = this.remote = this.serverView = this.activity = null;
    this.canvasPanel = this.routesPanel = null;
    this.summaries = new Map();
    this.reading = true;
    this.error = "";
    this.pageTo("server", cx);
    cx.spawn(async cx => {
      try {
        const data = await this.call({ op: "viewer", project, areas: !project });
        if (id !== this.loadId) return;
        this.serverEnabled = data.viewer === "amythest" || data.viewer === "areas";
        if (!project || data.remoteOnly === true) this.remoteOnly = saveRemoteOnly(localStorage, data);
        if (data.viewer === "local" && !this.remoteOnly) {
          this.localPosition = resume?.local && !resume.key ? resume : null;
          return this.local(cx, this.localPosition?.local);
        }
        if (!this.serverEnabled || (data.project || "") !== project) throw new Error();
        if (!project) {
          const last = restoredProject(data, resume);
          this.hasAreas = !!data.areas?.length;
          if (last && (jump || resume.reopen || !this.hasAreas)) return this.readServer(cx, last, resume.scope, resume.activity, resume);
          // Explicitly returning to Browse keeps Browse as the next starting
          // point. Resume and each project row retain the graph position.
          const saved = readPosition(localStorage, this.originSpace);
          const previous = restoredProject(data, saved);
          this.resumeProject = previous && this.hasAreas ? {name:previous, saved} : null;
          if (previous && saved.reopen) writePosition(localStorage, this.originSpace, {...saved, reopen:false});
        } else if ((resume && data.keys?.[project] !== resume.key) ||
                   (canvasBead && (!sourceKey || data.keys?.[project] !== sourceKey))) {
          return this.readServer(cx);
        }
        this.remote = data;
        if (project) {
          if (!resume && !kind && !scope) {
            resume = projectPosition(localStorage, this.originSpace, data.keys?.[project]);
            if (resume) { scope = resume.scope; kind = resume.activity; }
          }
          if (resume) {
            this.showDone = resume.showDone;
            if (scope && !data.nodes.some(n => n.id === scope)) { scope = ""; resume = null; }
          }
          this.serverScope(scope, cx);
          if (resume) {
            const n = this.serverView.nodes.find(n => n.id === resume.bead && !n.child);
            if (n && !canvasBead) this.inspectServer(n, cx);
            if (resume.view) this.view = this.pendingView = resume.view;
          }
          if (this.activity.buckets[kind]?.length || kind === "working") this.activityKind = kind;
          this.countCache.save(data.keys?.[project], serverActivity(data));
          this.readActivityLinks(cx, data);
          if (canvasBead) this.openDrawingFor(cx, canvasBead);
        } else {
          // Show the last counts for this verified list, then check them all.
          // Opening a project cancels the remaining reads and always fetches
          // that project's current data.
          this.countKeys = data.keys;
          this.summaries = this.countCache.open(data);
          this.readActivityLinks(cx, data);
          cx.notify();
          await Promise.all((data.projects || []).map(name =>
            this.countSlot(() => this.readCounts(cx, id, data, name))));
          if (id !== this.loadId) return;
        }
      } catch {
        if (id !== this.loadId) return;
        this.countCache.drop(this.countKeys?.[project]);
        this.remote = this.serverView = null;
        this.error = "Cannot read Amythest. Check amy strand " +
          (this.remoteOnly ? "and your connection, then refresh." : "or choose Local Beads.");
      }
      this.reading = false;
      cx.notify();
    });
  }

  // Show one exact workspace from the private web picker. This reads only:
  // it can't pair, start a session or move focus.
  readWorkspace(cx, space = null) {
    const panel = this.workspacePanel = { space, loading: true };
    cx.notify();
    cx.spawn(async cx => {
      try {
        const data = await this.call(space ? { op: "workspace", space: { machine: space.machine, id: space.id } } : { op: "workspace" });
        Object.assign(panel, data);
      } catch (e) { panel.error = e.message; }
      panel.loading = false;
      if (panel === this.workspacePanel) cx.notify();
    });
  }

  workspaceBack(cx) {
    if (this.workspacePanel?.space) this.readWorkspace(cx);
    else this.workspacePanel = null;
    cx.notify();
  }

  // Check the pairing again on the click, so a change in another window
  // can't open a bead other than the one shown.
  openPairing(cx, web = false) {
    const panel = this.workspacePanel, shown = panel?.pairing;
    if (shown?.state !== "selected" || panel.opening) return;
    panel.opening = true;
    panel.error = "";
    cx.notify();
    cx.spawn(async cx => {
      let confirmed = false;
      try {
        const { machine, id } = panel.space;
        const now = await this.call({ op: "workspace", space: { machine, id } });
        if (panel !== this.workspacePanel) return;
        const same = now.base === panel.base && samePairing(now.pairing, shown);
        Object.assign(panel, now);
        confirmed = true;
        if (!same) panel.error = "The pairing changed. Check it, then open it again.";
        else if (web) {
          const r = await exec("/usr/bin/open", [pairingURL(now.base, shown)]);
          if (r.code) throw new Error("Cannot open this link in the browser.");
        } else {
          const data = await this.call({ op: "viewer", project: shown.project });
          if (panel !== this.workspacePanel) return;
          return this.showPairing(data, pairingPlace(data, now.base, shown), cx);
        }
      } catch (e) {
        // Don't leave a pairing on screen that could not be confirmed.
        if (!confirmed) panel.pairing = null;
        panel.error = e.message;
      } finally {
        panel.opening = false;
        if (panel === this.workspacePanel) cx.notify();
      }
    });
  }

  showPairing(data, place, cx) {
    // Drop reads still running for the page behind the pairing.
    this.loadId++;
    this.revision++;
    this.reading = false;
    this.error = "";
    this.graph = this.returnToServer = null;
    this.summaries = new Map();
    this.pageTo("server", cx);
    this.remote = data;
    this.showDone = place.done || undefined;
    this.serverScope(place.scope, cx);
    this.readActivityLinks(cx, data);
    const node = this.serverView.nodes.find(n => n.id === place.bead && !n.child);
    if (node) this.inspectServer(node, cx);
    this.countCache.save(data.keys?.[data.project], serverActivity(data));
  }

  // One local lookup per verified list or project. Never block rendering
  // the remote counts on the local store or write session data to the cache.
  readActivityLinks(cx, data) {
    this.activityLinks = new Map();
    if (!data.keys) return;
    cx.spawn(async cx => {
      try {
        const links = await this.call({op:"activity-links", keys:data.keys});
        if (this.remote !== data) return;
        this.activityLinks = new Map(links);
        cx.notify();
      } catch { /* The published task status is still usable on its own. */ }
    });
  }

  serverCounts(state) {
    return withSessions(state, this.sessionStatus?.get(state?.key));
  }

  async readCounts(cx, id, list, name) {
    // Reads still queued for a list the user has left never start.
    if (id !== this.loadId) return;
    let state = null, key;
    try {
      const data = await this.call({ op: "viewer", project: name });
      if (id !== this.loadId) return;
      if (!sameSource(list, name, data)) {
        // Every count on this list belongs to the previous source.
        this.loadId++;
        this.remote = null;
        this.summaries = new Map();
        this.reading = false;
        this.error = "The Amythest endpoint or account changed. Refresh to read its projects.";
        cx.notify();
        return;
      }
      if (data.project !== name) throw new Error();
      state = serverActivity(data);
      key = data.keys?.[name];
      if (key && key === list.keys?.[name]) state.key = key;
    } catch {
      if (id !== this.loadId) return;
    }
    // An error can mean that access was removed. Forget the old count.
    if (key) this.countCache.save(key, state);
    else this.countCache.drop(list.keys?.[name]);
    this.summaries.set(name, state);
    cx.notify();
  }

  openBeadID(cx) {
    const remote=this.remote, query=this.boardSearch.value().trim().toLowerCase();
    if (!query || !remote || this.saving) return;
    const looksLikeID=/^[a-z0-9]+[-_][a-z0-9_-]+$/.test(query);
    if (this.serverView) {
      const {rows,total}=boardRows(remote,this.serverView,{query,direct:this.directOnly});
      if (total===1 && (!looksLikeID || rows[0].node.id.toLowerCase()===query)) return this.inspectServer(rows[0].node,cx);
    }
    if (remote.viewer!=="amythest" || !remote.area_revision) return;
    if (!looksLikeID) {
      if (!this.serverView) { this.lookupMessage="Enter a full bead ID"; cx.notify(); }
      return;
    }
    const current=()=>this.remote===remote && this.boardSearch.value().trim().toLowerCase()===query &&
      this.page==="server" && !this.workspacePanel && !this.saving;
    this.lookupMessage="Finding bead…";
    cx.notify();
    cx.spawn(async cx=>{
      try {
        const {endpoint,hits}=await searchAmy(exec,home(),query);
        if (!current()) return;
        const hit=hits.find(h=>h.kind==="bead" && h.match==="id" && h.bead && h.project?.startsWith("Area · "));
        if (!hit || endpoint+"/kanban"!==remote.base) {
          this.lookupMessage="No matching bead ID";
          return;
        }
        const data=await this.call({op:"viewer",project:hit.project});
        if (!current()) return;
        if (!data.area_root || data.viewer!=="amythest" || data.project!==hit.project || !sameSource(remote,hit.project,data)) throw new Error();
        const bead=data.nodes.find(n=>n.id===hit.bead);
        if (!bead) throw new Error();
        if (this.serverView) this.remember();
        this.resetList();
        this.directOnly=this.areaExpand=false;
        this.showPairing(data,{scope:bead.parent || "",bead:bead.id},cx);
        // Inspect a hidden completed bead without changing Show Done.
        const row=boardRows(data,this.serverView,{query:bead.id}).rows[0];
        if (row && !this.beadPanel) this.inspectServer(row.node,cx);
      } catch {
        if (current()) this.lookupMessage="Could not open that bead. Refresh and try again.";
      } finally { cx.notify(); }
    });
  }

  resetList() {
    this.lookupMessage="";
    this.boardSearch.set_value("");
    this.boardMode = "";
    this.listPage = this.searchPage = 0;
    this.listScroll.scroll_to_item(0);
  }

  toggleDone(cx) {
    const panel = this.beadPanel, view = this.view;
    this.showDone = !this.serverView.showDone;
    this.serverScope(this.scope,cx);
    this.beadPanel = panel;
    this.view = this.pendingView = view;
  }

  previewDelete(cx, cascade=false, parent="") {
    const data = this.remote, panel = this.beadPanel;
    if (!data?.manual_actions || !panel || this.saving) return;
    const args = ["-bead",panel.node.id,...(cascade ? ["-cascade"] : []),...(parent ? ["-parent",parent] : [])];
    const state = panel.deletion = {args,cascade,parent};
    cx.notify();
    cx.spawn(async cx=>{
      try {
        const result = await exec(home()+"/bin/amy",["strand","preview-delete",...(data.viewer==="areas"?["-local"]:[]),
          "-compact","-revision",data.area_revision,...args],{timeout:125000});
        if (result.code) throw new Error();
        const plan = JSON.parse(result.stdout);
        if (plan.revision!==data.area_revision || plan.cascade!==cascade || plan.items?.[0]?.id!==panel.node.id) throw new Error();
        state.plan = plan;
      } catch { state.error = "Could not load the deletion preview. Refresh and try again."; }
      if (this.remote===data && this.beadPanel===panel && panel.deletion===state) cx.notify();
    });
  }

  areaWrite(cx, action, args) {
    const data = this.remote, scope = this.scope;
    if (!data?.area_revision || this.saving) return;
    this.saving = true; this.error = ""; cx.notify();
    cx.spawn(async cx => {
      try {
        const result = await exec(home()+"/bin/amy",["strand",action,...(data.viewer==="areas"?["-local"]:[]),"-compact","-revision",data.area_revision,...args],{timeout:125000});
        if (result.code || !JSON.parse(result.stdout).changed) throw new Error();
        if (this.remote === data) {
          this.areaInput.set_value("");
          const keep = ["ack","decide","close","reopen"].includes(action) && this.beadPanel?.node.id;
          if (action==="close") this.showDone=true;
          this.readServer(cx,data.project,scope,null,keep ? {key:data.keys?.[data.project], scope, bead:keep, showDone:this.showDone} : null);
        }
      } catch {
        if (this.beadPanel) this.beadPanel.deletion=null;
        this.error = "Could not confirm the change. Refresh before retrying.";
      }
      finally { this.saving = false; cx.notify(); }
    });
  }

  serverScope(scope, cx) {
    this.pendingView = null;
    this.beadPanel = this.canvasPanel = this.routesPanel = this.activityKind = null;
    if (scope !== this.scope) {
      this.directOnly = this.areaExpand = false;
      this.resetList();
    }
    this.scope = scope;
    this.serverView = serverScene(this.remote, scope, this.size, this.showDone, this.areaExpand, this.directOnly);
    this.serverView.activity.key = this.remote.keys?.[this.remote.project];
    this.activity = this.serverView.activity;
    this.scene = this.serverView.scene;
    this.showOutputs = true;
    this.drag = this.owner = null;
    const key = this.remote.keys?.[this.remote.project];
    const saved = key && this.originSpace && readPosition(localStorage, this.originSpace + ":scope:" + key + ":" + scope);
    if (saved?.key === key && saved?.view && saved.showDone === this.showDone) this.view = this.pendingView = saved.view;
    else { this.fit(true); this.measureGraph = true; }
    cx.notify();
  }

  serverBack(cx) {
    if (this.serverView && this.scope) this.serverScope(this.serverView.previous, cx);
    else if (this.serverView) this.readServer(cx);
    else closeOverlay(props().overlay);
  }

  remember(space = this.originSpace) {
    if (!space) return;
    if (this.page === "server" && this.serverView) {
      const key = this.remote.keys?.[this.remote.project];
      const entry = { key, reopen:true, scope:this.scope, bead:this.beadPanel?.node.id || this.canvasPanel?.node?.id,
        activity:this.activityKind, showDone:this.showDone, view:this.view };
      writePosition(localStorage, space, entry);
      if (space === this.originSpace && key) {
        writePosition(localStorage, space + ":project:" + key, entry);
        writePosition(localStorage, space + ":scope:" + key + ":" + this.scope, entry);
      }
    } else if (this.page === "server" && this.remote?.projects && !this.hasAreas) {
      writePosition(localStorage, space, null);
    } else if (!this.serverEnabled && !this.reading && !this.loading && !this.localPosition) {
      if (this.page === "home") writePosition(localStorage, space, null);
      if (this.page === "board" && this.graph) writePosition(localStorage, space, {
        local:this.graph.id, bead:this.model?.sessions.get(this.owner)?.bead, activity:this.activityKind, view:this.view });
    }
  }

  // Only a local match supplies terminal identities and launch arguments.
  // Recheck live panes before resuming so a second click cannot mirror a chat.
  chatTarget(m) {
    const all = spaces(), home = all.find(s => s.id === m.space);
    if (!home) return { ...m, jumpProblem:"The original workspace is offline." };
    return locateSession(m, home.id, sessionPanes(home, all, panes(), terminals(), agents()));
  }

  openChat(m, cx) {
    const panel = this.beadPanel;
    if (!panel || panel.opening || !panel.matches.includes(m)) return;
    if (isTest(m) || m.queued) {
      if (!this.remoteOnly) return this.local(cx, m.graph, m);
      panel.error = "This opens only in Local Beads, which is off on this Mac.";
      cx.notify();
      return;
    }
    panel.opening = m.bead;
    panel.error = "";
    cx.notify();
    const more = this.remoteOnly ? "" : " Open details for the session artifacts.";
    cx.spawn(async cx => {
      try {
        let n = this.chatTarget(m);
        if (n.jumpProblem) throw new Error(n.jumpProblem);
        if (!n.address) {
          if (n.helper) {
            const result = await this.readIndex({ root:n.cwd, read:n.id });
            panel.reader = result.text;
            return;
          }
          if (!n.cwd || !openAction(n, n.space)) throw new Error("No saved chat is linked." + more);
          const saved = await this.readIndex({root:n.cwd, lookup:n.id});
          if (panel !== this.beadPanel) return;
          n = this.chatTarget(m);
          if (n.jumpProblem) throw new Error(n.jumpProblem);
          if (!n.address && !saved.found) throw new Error("Chat history is unavailable on this machine." + more);
        }
        const action = openAction(n, n.space);
        if (!action) throw new Error("This session cannot be opened.");
        if (panel !== this.beadPanel) return;
        this.followChat(action);
      } catch (e) {
        panel.error = e.message || "Cannot open this session.";
      } finally {
        panel.opening = null;
        if (panel === this.beadPanel) cx.notify();
      }
    });
  }

  followChat(action) {
    this.remember();
    // A cross-workspace jump follows only the exact destination pane.
    // A different workspace's last view stays intact until that return.
    const pane = action[1].pane;
    if (pane) this.remember("jump:" + pane);
    run(...action);
    closeOverlay(props().overlay);
  }

  inspectServer(node, cx) {
    const remote = this.remote, source = remote.nodes.find(n => n.id === node.id);
    if (!source) return;
    this.canvasPanel = this.routesPanel = this.activityKind = null;
    const key = remote.keys?.[remote.project];
    const refs = [{project:remote.project, bead:node.id},
      ...(source.related || []).map(({project, bead}) => ({project, bead}))];
    const panel = this.beadPanel = { node, loading: !!key, matches: [],
      files: beadFiles(remote, source) };
    if (source.request?.state === "pending") {
      if (source.request.options.length === 1) panel.choice = 1;
      panel.response = InputState.new({placeholder:"Note or changes needed"});
      panel.response.on("change", (_,cx) => cx.notify());
    }
    const q = source.request;
    if (remote.area_revision && (q?.state === "approved" || q?.state === "changes") && !q.received_at) {
      const active = () => this.page === "server" && this.remote === remote && this.beadPanel === panel;
      const listen = cx => {
        if (!active()) return;
        cx.spawn(async cx => {
          try {
            const result = await exec(home()+"/bin/amy",["strand","list",...(remote.viewer==="areas"?["-local"]:[]),
              "-bead",node.id,"-request",q.id,"-wait-receipt"],{timeout:30000});
            if (!active()) return;
            const bead = !result.code && JSON.parse(result.stdout).bead;
            if (bead?.id === node.id && bead.requests?.some(r => r.id===q.id && r.received_at)) {
              if (!this.saving && !this.loading && !panel.deletion) {
                return this.readServer(cx,remote.project,this.scope,null,{key,scope:this.scope,bead:node.id,showDone:this.showDone});
              }
            }
          } catch { /* A disconnected viewer can retry without collecting the reply. */ }
          if (active()) cx.timer.after(3000,listen);
        });
      };
      listen(cx);
    }
    cx.notify();
    if (!key) return;
    cx.spawn(async cx => {
      try {
        const matches = await this.call({op:"session-links", key, refs});
        if (this.beadPanel !== panel) return;
        panel.matches = matches;
      } catch {
        panel.error = "Could not read local sessions.";
      }
      if (this.beadPanel !== panel) return;
      panel.loading = false;
      cx.notify();
    });
  }

  currentBead(project) {
    const key = this.remote?.keys?.[project];
    if (!key || !this.originTerminal) return;
    const matches = new Set();
    const members = this.activityLinks?.get(key) || [];
    for (const m of members) {
      if (m.terminalKey && !m.terminalKey.startsWith("hc:" + this.originTerminal + ":")) continue;
      if (this.chatTarget(m).address === this.originTerminal) matches.add(m.bead);
    }
    if (matches.size === 1) return [...matches][0];
    // A single chat can have worked on several beads. Only an explicit
    // live label distinguishes its current assignment.
    const label = terminals().find(t => t.address === this.originTerminal)?.labels?.["workgraph.bead"];
    if (matches.has(label)) return label;
  }

  newDrawing(cx) {
    const panel = this.canvasPanel, remote = this.remote;
    if (!panel?.node || panel.loading || panel.snapshot) return;
    panel.loading = true;
    panel.error = "";
    cx.spawn(async cx => {
      try {
        const node = panel.node;
        const args = ["canvas", "new", "-json", "-title", node.title];
        const result = await exec(home() + "/bin/amy", args, {timeout:20000});
        if (panel !== this.canvasPanel || remote !== this.remote) return;
        const id = !result.code && JSON.parse(result.stdout).id;
        if (!/^[a-z2-7]{12}$/.test(id)) throw new Error();
        this.showDrawing(node, id, false);
      } catch {
        panel.loading = false;
        panel.error = "Could not confirm creation. Check the Canvas library before trying again.";
        cx.notify();
      }
    });
  }

  showDrawing(node, id, attached) {
    const project = this.remote.project;
    this.remember();
    run("pane.split", {direction:"right", mod:"amythest-canvas", props:{id, attached,
      target:{project, key:this.remote.keys?.[project], bead:node.id, title:node.title}}});
    closeOverlay(props().overlay);
  }

  openDrawingFor(cx, id) {
    const source = this.remote.nodes.find(n => n.id === id);
    const node = source && {id, title:source.title, href:this.remote.base + "/_strand?view=graph&project=" +
      encodeURIComponent(this.remote.project) + "&bead=" + encodeURIComponent(id)};
    this.pickDrawing(cx, node, "single");
  }

  pickDrawing(cx, node, open, web = false) {
    this.beadPanel = this.routesPanel = null;
    this.activityKind = null;
    const panel = this.canvasPanel = {node, loading: !!node};
    cx.notify();
    if (!node) return;
    const remote = this.remote;
    cx.spawn(async cx => {
      try {
        const value = await this.call({ op:"viewer", project:remote.project, bead:node.id, canvases:true });
        if (panel !== this.canvasPanel || remote !== this.remote) return;
        panel.items = liveDrawings(remote, node.id, value);
        if (value.snapshot) {
          panel.snapshot = true;
          panel.related = (remote.nodes.find(n => n.id === node.id)?.related || []).map(ref => ({
            project:ref.project, href:remote.base + "/_strand?view=board&project=" + encodeURIComponent(ref.project) + "&bead=" + encodeURIComponent(ref.bead)
          }));
        }
        // Recheck membership and revision on the explicit open gesture.
        if (open === "single") open = panel.items.length === 1 ? panel.items[0] : null;
        if (open && !panel.snapshot) {
          const item = panel.items.find(i => i.id === open.id && i.rev === open.rev);
          if (!item) panel.error = "The drawing changed. Check the latest revision.";
          else if (web) {
            const r = await exec("/usr/bin/open", [item.editor]);
            if (r.code) panel.error = "Could not open the web editor.";
          } else {
            this.showDrawing(node, item.id, true);
            return;
          }
        }
      } catch {
        panel.error = "Cannot verify drawings. Check the live card or the project's Canvas access.";
      }
      panel.loading = false;
      cx.notify();
    });
  }

  // Read once per click. Changing a handoff needs the browser's passkey, so
  // each route only opens its own page in Amythest.
  readHandoffs(cx) {
    const remote = this.remote;
    if (!this.serverView || !strandGraph(remote)) return;
    this.beadPanel = this.canvasPanel = this.activityKind = null;
    const panel = this.routesPanel = {loading:true};
    cx.notify();
    cx.spawn(async cx => {
      try {
        const value = await this.call({ op:"viewer", project:remote.project, routes:true });
        if (panel !== this.routesPanel || remote !== this.remote) return;
        Object.assign(panel, handoffRoutes(remote, value));
      } catch {
        panel.error = "Cannot read handoffs. Check your connection and that amy strand supports them.";
      }
      panel.loading = false;
      if (panel === this.routesPanel) cx.notify();
    });
  }

  selectWorkspace(space) {
    // Native navigation only. Web preferences can never identify a terminal.
    if (!spaces().some(s => s.id === space.id && s.machine === space.machine)) return;
    closeOverlay(props().overlay);
    run("space.select", {id:space.id});
  }

  openServerURL(url, cx) {
    if (this.page !== "server" || !this.remote) return;
    const base = this.remote.base;
    if (!base || !url) return;
    const webLink = base.endsWith("/kanban") &&
      (["/canvas/", "/strand/", "/strand/focus"].some(path => url === base.slice(0,-7) + path) ||
        this.remote.areas?.some(a => a.items?.some(i => url === areaURL(base, i.key))));
    if (!url.startsWith(base + "/") && !webLink) return;
    cx.spawn(async cx => {
      try {
        const r = await exec("/usr/bin/open", [url]);
        if (r.code) throw new Error();
      } catch { this.error = "Cannot open this link in the browser."; cx.notify(); }
    });
  }

  poll(cx) {
    const rev = this.revision;
    cx.spawn(async cx => {
      try {
        const { graphs } = await this.call({ op: "list" });
        if (this.page === "server" || this.saving || this.plan || this.organize || this.linking || rev !== this.revision || this.page === "edit") return;
        this.graphs = graphs;
        const next = graphs.find(g => g.id === this.graph?.id);
        if (next) {
          // A child can change readiness without changing the parent's Beads revision.
          if (next.version !== this.graph.version) this.view = null;
          this.graph = next;
        }
        else if (!next && this.graph) this.home(cx);
        cx.notify();
      } catch (e) { this.error = e.message; cx.notify(); }
    });
  }

  load(cx, openId, target = null) {
    const id = ++this.loadId;
    this.reading = true;
    cx.spawn(async cx => {
      try {
        const { graphs } = await this.call({ op: "list" });
        if (id !== this.loadId) return;
        this.before = true;
        this.graphs = graphs;
        this.error = "";
        if (openId) {
          const graph = graphs.find(g => g.id === openId);
          if (graph && (!target || graph.members.some(m => m.bead === target.bead))) {
            const saved = this.localPosition;
            if (saved?.bead && graph.members.some(m => m.bead === saved.bead)) target = {bead:saved.bead};
            this.open(graph, cx, target);
          }
          else if (target) this.error = "That local session has moved. Refresh the Strand.";
        }
      } catch (e) {
        this.error = "Cannot load saved Strands. " + e.message;
        this.before = undefined;
      }
      this.reading = false;
      cx.notify();
    });
  }

  save(graph, cx, after, remove = false, operation) {
    if (this.saving || this.before === undefined) return;
    this.revision++;
    this.loading = false;
    this.saving = true;
    this.error = "";
    cx.spawn(async cx => {
      try {
        const result = await this.call(operation || { op: "save", graph, remove });
        this.graphs = result.graphs;
        this.graph = remove ? null : this.graphs.find(g => g.id === graph.id);
        this.saving = false;
        after?.(cx, result.started || []);
        this.searchContent(cx);
      } catch (e) { this.error = "Could not save. " + e.message; }
      this.saving = false;
      cx.notify();
    });
  }

  changeStatus(n, cx) {
    const close = n.beadStatus !== "closed";
    this.save(this.graph, cx, (cx, started) => {
      this.note = started.length ? "Started " + started.length + " ready session(s)" : close ? "Bead closed" : "Bead reopened";
    }, false, { op: "status", bead: n.bead, close });
  }

  foldKey() { return "workgraph:fold:" + this.graph.id; }

  toggleFold(n) {
    if (n) {
      if (this.folded.has(n.id)) this.folded.delete(n.id);
      else this.folded.add(n.id);
    } else {
      this.folded = this.folded.size ? new Set() : new Set(this.model.edges.map(e => e.to));
    }
    localStorage.setItem(this.foldKey(), JSON.stringify([...this.folded]));
    this.view = null;
  }

  resetView() {
    this.activityKind = null;
    this.owner = this.highlight = this.targets = this.reader = null;
    this.view = this.drag = null;
    this.artifactLimit = 60;
    this.scroll.scroll_to_item(0);
    this.note = "";
  }

  pageTo(page, cx) {
    this.page = page;
    this.workspacePanel = null;
    this.kind = "all";
    this.outputMode = undefined;
    this.linking = this.confirmRemove = false;
    this.plan = null;
    this.organize = false;
    this.confirmApproval = null;
    this.source = null;
    this.input.set_value("");
    this.resetView();
    this.handle.focus();
    cx.notify();
  }

  home(cx) {
    if (this.saving || this.starting) return;
    if (this.remoteOnly) return this.readServer(cx);
    this.revision++;
    this.loading = false;
    this.graph = null;
    this.history = empty();
    this.pageTo("home", cx);
  }

  live(space) {
    return liveSessions(space, panes(), terminals(), agents());
  }

  activityReader(index = sessionIndex(this.spaces)) {
    return branchActivity(this.graphs, g => {
      if (g === this.graph && this.spaces.some(s => s.id === g.space)) return this.model.sessions.values();
      if (testBoard(g.members)) return g.members;
      const space = this.spaces.find(s => s.id === g.space);
      if (!space) return null;
      const history = { sessions: g.members, artifacts: [] };
      const catalog = combine(history, index.live(space), { links: [], files: [] });
      return project(g, catalog, index.panes(space)).sessions.values();
    });
  }

  edit(graph, cx, fromHere = false) {
    const space = graph ? this.spaces.find(s => s.id === graph.space) : this.spaces.find(s => s.active) || this.spaces[0];
    if (!space) { this.error = "Open the Herdr space first."; cx.notify(); return; }
    this.graph = graph || { id: Date.now().toString(36), space: space.id, spaceName: space.name,
      root: space.folder, machine: space.machine, members: [], links: [], files: [] };
    this.newProvider = "";
    this.editing = !!graph;
    this.newChildOf = null;
    this.chosen = new Set(this.graph.members.map(m => m.id));
    this.defaultController = !graph && this.live(space).find(n => n.address === (focused()?.terminal || focused()?.agent));
    if (fromHere) {
      const f = focused();
      const n = this.live(space).find(n => n.address === (f?.terminal || f?.agent));
      if (n) this.chosen.add(n.id);
    }
    this.pageTo("edit", cx);
    this.folder = graph?.root || (space.active ? focused()?.cwd : null) || space.folder;
    this.name.set_value(graph?.name || "");
    this.name.focus();
    if (!graph) this.refresh(cx);
  }

  switchSpace(s, cx) {
    this.defaultController = null;
    this.graph = { ...this.graph, space: s.id, spaceName: s.name, root: s.folder, machine: s.machine };
    this.folder = s.folder;
    this.chosen = new Set();
    this.input.set_value("");
    this.refresh(cx);
  }

  request() {
    const g = this.graph, s = spaces().find(s => s.id === g.space);
    const folders = [...new Set([...this.live(s).map(t => t.cwd), ...g.members.map(m => m.cwd)].filter(Boolean))];
    return { root: g.root || s?.folder, folders };
  }

  async readIndex(req) {
    const r = await exec("python3", ["-B", this.index, JSON.stringify(req)], { timeout: 60000 });
    if (r.code) throw new Error(r.stderr.trim().split("\n").pop() || "Could not run the local index.");
    return JSON.parse(r.stdout);
  }

  refresh(cx, showTest = false) {
    const rev = ++this.revision;
    const s = spaces().find(s => s.id === this.graph.space);
    this.history = empty();
    this.loading = false;
    this.error = "";
    if (!s || s.machine || checking()) { cx.notify(); return; }
    this.loading = true;
    const req = this.request();
    cx.spawn(async cx => {
      try {
        const board = this.page === "board";
        const result = board ? await this.call({ op: "refresh", id: this.graph.id, scope: req }) :
          { history: await this.readIndex(req) };
        if (rev !== this.revision) return;
        this.history = result.history;
        if (result.graphs && !this.saving) {
          this.graphs = result.graphs;
          this.graph = this.graphs.find(g => g.id === this.graph.id) || this.graph;
          this.searchContent(cx);
        }
        const selected = this.owner, activityKind = this.activityKind;
        const bead = this.model?.sessions.get(selected)?.bead;
        this.resetView();
        this.activityKind = activityKind;
        this.rebuild();
        if (board && !activityKind && bead && !this.input.value()) {
          this.focusResult({ bead }, cx);
        } else if (board && !this.localPosition && showTest && !activityKind && testBoard(this.graph.members) && !this.input.value() && this.kind === "all") {
          const first = this.model.sessions.get(selected) || this.filtered.nodes.find(n => n.beadStatus === "open" && !n.waiting);
          if (first) this.inspect(first, cx);
        }
        if (board && this.localPosition?.local === this.graph.id) {
          const saved = this.localPosition;
          if (saved.view) this.view = saved.view;
          if (this.activity?.buckets[saved.activity]?.length) this.activityKind = saved.activity;
          this.localPosition = null;
        }
        if (this.page === "edit") {
          this.chosen = new Set([...this.chosen].map(this.catalog.resolve));
          if (!this.editing) for (const id of this.chosen) {
            for (const child of descendants(this.catalog.edges, id)) this.chosen.add(child);
          }
        } else if (!this.saving) {
          const updated = snapshot(this.graph, this.model);
          if (updated.members.some((m, i) => m.id !== this.graph.members[i]?.id ||
              m.terminalKey !== this.graph.members[i]?.terminalKey)) this.save(updated, cx);
        }
      } catch (e) {
        if (rev !== this.revision) return;
        this.error = "Could not load local history. " + e.message;
      }
      this.loading = false;
      cx.notify();
    });
    cx.notify();
  }

  rebuild() {
    const all = spaces(), s = all.find(s => s.id === this.graph.space);
    const index = sessionIndex(all), locations = index.panes(s);
    this.catalog = combine(this.history, index.live(s), this.graph);
    this.model = project(this.graph, this.catalog, locations);
    const controller = controllingSession(this.graph, this.catalog, this.model);
    this.controller = locateSession(controller, this.graph.space, locations);
    this.parents = ancestors(this.graphs, this.graph);
    if (this.organize) {
      const available = new Map([...this.catalog.sessions, ...this.model.sessions]);
      this.controllers = [...available.values()].filter(n => canControl(n) && (!n.unavailable || n.address))
        .sort((a, b) => Number(!!b.address) - Number(!!a.address) ||
          Number(this.model.sessions.has(b.id)) - Number(this.model.sessions.has(a.id)) || b.time - a.time);
    }
    if (this.page === "edit") {
      const sessions = new Map([...this.catalog.sessions, ...this.model.sessions]);
      this.choices = filter({ ...this.catalog, sessions }, this.input.value(), "all").nodes
        .sort((a, b) => Number(!!b.address) - Number(!!a.address) || b.time - a.time);
      return;
    }
    this.filtered = filter(this.model, this.input.value(), this.kind, null, this.hits);
    const activity = this.activityReader(index);
    this.activity = activity(this.graph);
    this.childCards = this.graphs.filter(g => g.parentId === this.graph.id).map(g => ({
      id: "workgraph:" + g.id, title: g.name, time: g.changed, workgraph: g, activity: activity(g),
    }));
    const query = this.input.value();
    const sessions = query || this.kind !== "all" || this.linking ? this.filtered : fold(this.filtered, this.folded);
    const view = this.kind === "all"
      ? withStrands(sessions, this.childCards, this.model.resolve, query, this.graph.flows, this.graph._flowStates) : sessions;
    this.visibleChild = view.nodes.find(n => n.workgraph);
    const placement = this.childCards.map(n => [n.id, n.workgraph.controller?.id].join("/")).join(",");
    if (placement !== this.childPlacement) this.view = null;
    this.childPlacement = placement;
    const { scene, showOutputs } = boardScene(view, this.outputMode, (testBoard(this.graph.members) || !!this.graph.flows?.length) && this.kind === "all" && !query, this.size);
    if (this.showOutputs !== showOutputs) this.view = null;
    this.showOutputs = showOutputs;
    this.scene = scene;
    if (!this.view) this.fit(false);
  }

  toggle(n, cx) {
    const selected = this.chosen.has(n.id);
    for (const id of descendants(this.catalog.edges, n.id)) {
      if (selected) this.chosen.delete(id);
      else this.chosen.add(id);
    }
    cx.notify();
  }

  submit(cx) {
    const name = this.name.value().trim();
    if (!name || this.page !== "edit" || this.loading) return;
    const members = [...this.chosen].map(id => this.model.sessions.get(id) || this.catalog.sessions.get(id))
      .filter(Boolean).map(member);
    const provider = this.newProvider;
    const graph = { ...this.graph, name, members, folder: provider ? this.folder : this.graph.folder };
    const next = snapshot(graph, project(graph, this.catalog));
    if (!next.controller && !members.some(canControl) && !provider) {
      const root = this.newChildOf?.controller || this.defaultController;
      if (root && this.graph.space === (this.newChildOf?.space || this.spaces.find(s => s.active)?.id)) {
        const saved = this.catalog.sessions.get(this.catalog.resolve(root.id)) || root;
        if (canControl(saved)) next.controller = member({ ...saved, review: undefined, bead: undefined });
      }
    }
    this.capture(next);
    this.save(next, cx, cx => {
      this.restoreFold();
      this.pageTo("board", cx);
      if (provider) this.launch(provider, cx);
    });
  }

  capture(g) {
    const ids = new Set(g.members.map(m => m.id));
    for (const a of this.history.artifacts) for (const owner of a.owners) {
      if (ids.has(owner) && !g.outputs.some(f => f.target === a.target && f.owner === owner))
        g.outputs.push({ owner, target: a.target, kind: a.kind, title: a.title, sim: a.sim });
    }
  }

  restoreFold() {
    this.folded = new Set(JSON.parse(localStorage.getItem(this.foldKey()) || "[]"));
  }

  showActivity(kind, cx, graph = this.serverView || this.graph) {
    if (this.page === "server") {
      this.beadPanel = this.canvasPanel = this.routesPanel = null;
      if (!this.serverView) return this.readServer(cx, graph.id, "", kind);
      this.activityKind = this.activityKind === kind ? null : kind;
      cx.notify();
      return;
    }
    if (this.saving || !graph) return;
    if (this.graph?.id !== graph.id) this.open(graph, cx);
    const next = this.activityKind === kind ? null : kind;
    this.owner = this.reader = this.targets = this.highlight = null;
    this.railHidden = false;
    this.activityKind = next;
    this.scroll.scroll_to_item(0);
    cx.notify();
  }

  openResult(item, cx) {
    if (this.serverView) {
      // Open an exact task in its own branch, even from a rolled-up chip.
      if (item.kind === "done") this.showDone = true;
      this.serverScope(item.scope, cx);
      const node = this.serverView.nodes.find(n => n.id === item.id);
      if (node) this.inspectServer(node, cx);
      return;
    }
    const graph = this.graphs.find(g => g.id === item.graph);
    if (this.saving || !graph) return;
    if (item.approval) {
      this.open(graph, cx);
      this.manage(cx);
      return;
    }
    this.open(graph, cx, item);
  }

  focusResult(item, cx) {
    const n = [...this.model.sessions.values()].find(n =>
      item.bead ? n.bead === item.bead : n.id === this.model.resolve(item.id));
    if (!n) { this.note = "This task has moved. Refresh the Strand."; return; }
    this.inspect(n, cx);
    const location = this.scene.placed.get(n.id);
    if (location) {
      const z = clamp((this.size.width - 40) / W, 0.5, 1.1);
      this.view = { z, x: this.size.width / 2 - (location.x + W / 2) * z,
        y: this.size.height / 2 - (location.y + H / 2) * z };
    }
  }

  open(graph, cx, target = null) {
    if (this.saving) return;
    this.graph = graph;
    this.restoreFold();
    this.newChildOf = null;
    this.pageTo("board", cx);
    if (target) {
      // Only expand the current view. Keep saved fold preferences intact.
      this.folded.clear();
      this.history = empty();
      this.rebuild();
      this.focusResult(target, cx);
    }
    this.refresh(cx, !target);
  }

  choose(n, cx) {
    if (this.canvasPanel && !n.child) return this.pickDrawing(cx, n);
    if (this.page === "server") return n.child ? this.serverScope(n.id, cx) : this.inspectServer(n, cx);
    if (n.workgraph && !this.linking) return this.open(n.workgraph, cx);
    if (this.linking) {
      if (!this.source) { this.source = n.id; cx.notify(); return; }
      const from = this.source, to = n.id;
      if (wouldCycle(this.model.edges, from, to)) this.note = "That link would form a cycle. Choose another session.";
      else this.dependencies(n, from);
      cx.notify();
      return;
    }
    if (n.queued) { this.dependencies(n); cx.notify(); return; }
    this.inspect(n, cx);
  }

  jump(n, cx) {
    const all = spaces(), home = all.find(s => s.id === this.graph.space);
    if (!home) { this.note = "This space is offline."; cx.notify(); return; }
    // Recheck at click time, including a session opened since the last render.
    n = locateSession(n, home.id, sessionPanes(home, all, panes(), terminals(), agents()));
    if (n.jumpProblem) { this.note = n.jumpProblem; cx.notify(); return; }
    const action = openAction(n, this.graph.space);
    if (action) return this.followChat(action);
    if (n.unavailable) { this.note = "Session unavailable. Refresh or edit the Strand."; cx.notify(); return; }
    this.inspect(n, cx);
    this.reader = "Loading saved replies…";
    const req = { ...this.request(), read: n.id };
    cx.spawn(async cx => {
      try {
        const { text } = await this.readIndex(req);
        if (this.owner === n.id) this.reader = text;
      } catch (e) { if (this.owner === n.id) this.reader = e.message; }
      cx.notify();
    });
  }

  startMenu() { this.dependencies(null, this.model.sessions.has(this.owner) ? this.owner : null); }

  back(cx) {
    if (this.saving) return;
    const back = this.returnToServer;
    if (back && this.graph?.id === back.graph) return this.readServer(cx, back.project, back.scope);
    if (this.parents?.length) this.open(this.parents[0], cx);
    else this.home(cx);
  }

  manage(cx) {
    this.confirmApproval = null;
    this.organize = true;
    this.linking = false;
    this.plan = this.source = null;
    this.error = "";
    cx.notify();
  }

  nest(child, parent, cx) {
    this.save(this.graph, cx, cx => {
      this.organize = false;
      this.note = parent ? "Strand nested" : "Moved to top level";
    }, false, { op: "nest", child: child.id, parent: parent?.id, version: child.version });
  }

  setController(n, cx) {
    this.save(this.graph, cx, cx => {
      this.organize = false;
      this.resetView();
      this.note = "Controller updated";
    }, false, { op: "control", id: this.graph.id, version: this.graph.version, member: member(n) });
  }

  pin(n, a, cx) {
    this.save(this.graph, cx, cx => {
      this.note = a ? "Review selected" : "Using automatic review";
    }, false, { op: "pin", id: this.graph.id, key: n.bead || "controller", target: a?.target });
  }

  review(n, cx, summary = false) {
    const id = this.graph.id;
    this.note = "Opening review…";
    cx.spawn(async cx => {
      try {
        const a = await this.call({ op: "review", id, key: n.bead || "controller", summary });
        const r = await exec("/usr/bin/open", [a.target]);
        if (r.code) throw new Error("Could not open the review in your browser.");
        this.note = "";
      } catch (e) { this.note = e.message; }
      cx.notify();
    });
  }

  editFlow(f, cx) {
    const target = this.model.sessions.get(this.model.resolve(f.to)) || this.childCards.find(n => n.id === f.to);
    if (target) {
      this.organize = false;
      this.dependencies(target, this.model.resolve(f.from), f.entry);
      cx.notify();
    }
  }

  share(a, cx) {
    const remove = this.graph.published?.includes(a.target) || false;
    this.save(this.graph, cx, () => { this.note = remove ? "Removed from published outputs" : "Published locally to the parent Strand"; },
      false, {op:"publish", id:this.graph.id, version:this.graph.version, target:a.target, remove});
  }

  approve(cx) {
    const remove = !!this.graph._approved;
    if (!remove && this.confirmApproval !== this.graph.version) {
      this.confirmApproval = this.graph.version;
      cx.notify();
      return;
    }
    this.confirmApproval = null;
    this.save(this.graph, cx, () => { this.note = remove ? "Approval revoked" : "Approved for handoff"; },
      false, {op:"approve", id:this.graph.id, version:this.graph.version, remove});
  }

  dependencies(target, first, entry = target?.workgraph?.members[0]?.bead) {
    const parent = this.model.sessions.get(first);
    this.folder = target?.cwd || parent?.cwd || this.graph.folder || this.graph.root;
    if (target?.workgraph && !entry) { this.note = "Add a receiving task to the Strand first."; return; }
    const choices = new Map(), gates = new Map();
    for (const card of this.childCards) gates.set(card.id, {gate:"approval", beads:[]});
    const edges = [...this.model.edges];
    for (const f of this.graph.flows || []) {
      const from = this.model.resolve(f.from), to = this.model.resolve(f.to);
      edges.push({from, to});
      if (to !== target?.id || (f.entry || null) !== (entry || null)) continue;
      choices.set(from, f.targets === null ? null : new Set(f.targets));
      if (gates.has(from)) gates.set(from, {gate:f.gate, beads:f.beads || []});
    }
    for (const edge of this.model.edges) if (edge.manual && edge.to === target?.id)
      choices.set(edge.from, edge.targets === null ? null : new Set(edge.targets));
    if (first && !choices.has(first)) {
      if (target && wouldCycle(edges, first, target.id)) {
        this.note = "That handoff would create a cycle.";
        cx.notify();
        return;
      }
      choices.set(first, null);
    }
    this.plan = { target, choices, gates, entry, first, provider: target?.provider || "Codex",
      expanded: new Set(first ? [first] : []), sources: [...this.childCards, ...this.model.sessions.values()]
        .filter(n => !target || !wouldCycle(edges, n.id, target.id))
        .sort((a, b) => Number(choices.has(b.id)) - Number(choices.has(a.id))) };
    this.taskTitle.set_value(target?.title || "");
    this.prompt.set_value(target?.prompt || "");
    this.linking = false;
    this.source = null;
    this.note = "";
  }

  applyDependencies(cx) {
    const { target, choices, provider, gates, entry } = this.plan;
    const prompt = this.prompt.value().trim(), title = this.taskTitle.value().trim();
    if (!target && !choices.size && !prompt && !title) {
      this.plan = this.owner = null;
      this.launch(provider, cx);
      return;
    }
    if (this.graph.machine && !target) { this.error = "Queued sessions require a local space."; cx.notify(); return; }
    const key = target?.id || "queue:" + Date.now().toString(36);
    let graph = snapshot(this.graph, this.model);
    if (!target || target.queued) {
      const queued = { id: key, queued: true, provider, title: title || provider + " session",
        prompt, cwd: this.folder, time: target?.time || Date.now() };
      if (target) graph.members = graph.members.map(m => m.id === key ? { ...m, ...queued } : m);
      else graph.members.push(queued);
    } else if (target.delivered) {
      graph.members = graph.members.map(m => m.id === key ? { ...m, delivered: undefined } : m);
    }
    graph = wireInputs(graph, key, choices, gates, entry);
    this.save(graph, cx, (cx, started) => {
      this.plan = null;
      this.resetView();
      const member = this.graph.members.find(m => m.id === key);
      if (member?.problem) this.note = member.problem;
      else if (member?.queued) this.note = "Queued · waiting for prerequisites";
      else if (started.length) this.note = "Started " + started.length + " ready session(s)";
      else this.note = "Dependencies updated";
    });
  }

  launch(provider, cx) {
    const g = this.graph, s = this.spaces.find(s => s.id === g.space);
    if (!s || this.starting || this.saving) return;

    const cwd = this.folder || g.folder || g.root || s.folder;
    this.starting = true;

    this.note = "Starting " + provider + "…";
    cx.spawn(async cx => {
      try {
        const { address, node } = await startSession(hc, s, provider, cwd);
        this.save({ ...g, members: [...g.members, node] }, cx, cx => {
          const focus = (cx, retries) => {
            const pane = panes().find(p => p.terminal === address);
            if (!pane && retries > 0) { cx.timer.after(100, cx => focus(cx, retries - 1)); return; }
            run(pane ? "pane.focus" : "terminal.peek", { terminal: address });
            closeOverlay(props().overlay);
          };
          focus(cx, 25);
        });
      } catch (e) { this.note = String(e.message || e); }
      this.starting = false;
      cx.notify();
    });
  }

  inspect(n, cx) {
    this.activityKind = null;
    this.owner = n.id;
    this.note = "";
    this.reader = this.targets = this.highlight = null;
    this.scroll.scroll_to_item(0);
    this.railHidden = false;
    cx.notify();
  }

  attach(n, paths, cx) {
    if (!paths.length) return;
    const files = [...this.graph.files];
    for (const target of paths) {
      if (files.some(f => f.owner === n.id && f.target === target)) continue;
      const link = strandArtifactLink(target);
      if (link) {
        if (!files.some(f => f.owner === n.id && f.target === link.preview))
          files.push({ target: link.preview, owner: n.id, title: link.name, kind: "doc", time: Date.now() });
        continue;
      }
      const pr = PR.test(target);
      if (!pr && !target.startsWith("/")) continue;
      const kind = pr ? "pr" : /\.html?$/i.test(target) ? "review" :
        /\.(png|jpe?g|gif|webp|svg|mov|mp4|webm|m4v|wav|mp3|m4a)$/i.test(target) ? "media" :
        /\.(npz|npy|mcap|bag|glb|gltf|stl|usd|usdz|mjb)$/i.test(target) ? "sim" : "doc";
      files.push({ target, owner: n.id, kind, title: pr ? target.split("/")[4] + " #" + target.split("/").pop() :
        target.split("/").pop(), time: Date.now(), sim: kind !== "doc" && /\/(sim|gait|simulations?)\//i.test(target) });
    }
    this.save({ ...this.graph, files }, cx, cx => {
      this.input.set_value("");
      this.kind = "all";
      this.resetView();
      this.inspect(n, cx);
    });
  }

  pasteLink(n, cx) {
    const input = (cx.read_from_clipboard() || "").trim();
    const pr = input.replace(/[?#].*$/, "").replace(/\/$/, "");
    const link = strandArtifactLink(input);
    if (link || PR.test(pr)) this.attach(n, [link?.preview || pr], cx);
    else { this.note = "Copy a Strand artifact, GitHub PR or GitLab merge request link first."; cx.notify(); }
  }

  openFile(a, cx) {
    if (this.page === "server") return this.openServerURL(a.href, cx);
    const link = strandArtifactLink(a.target);
    if (link) { cx.open_url(link.preview); return; }
    if (PR.test(a.target) || (a.kind === "review" && /^https:\/\/[a-z0-9.-]+\//i.test(a.target))) { cx.open_url(a.target); return; }
    if (!a.target.startsWith("/")) return;
    // Reveal unknown or executable formats in Finder, never launch them.
    const safe = /\.(html?|pdf|md|txt|csv|docx|pptx|xlsx|svg|png|jpe?g|gif|webp|mov|mp4|webm|m4v|wav|mp3|m4a)$/i;
    cx.spawn(async cx => {
      try {
        const { target } = await this.call({ op: "resolve", target: a.target });
        const r = await exec("/usr/bin/open", safe.test(target) ? [target] : ["-R", target]);
        if (target !== a.target) { this.note = "Opened the saved copy"; cx.notify(); }
        if (r.code) throw new Error("File unavailable. Refresh the Strand.");
      } catch (e) { this.note = e.message; cx.notify(); }
    });
  }

  showGroup(n, cx) {
    if (this.page === "server") return this.openServerURL(this.serverView.nodes.find(m => n.sources.includes(m.id))?.href, cx);
    this.resetView();
    this.targets = new Set(n.items.map(a => a.target));
    this.railHidden = false;
    cx.notify();
  }

  locate(a, cx) {
    this.highlight = a.target;
    this.outputMode = true;
    this.rebuild();
    const n = [...this.scene.placed.values()].find(n => n.items?.some(item => item.target === a.target));
    if (n) {
      const z = clamp((this.size.width - 52) / (n.x + W), 0.65, 1.12);
      this.view = { z, x: (this.size.width - (n.x + W) * z) / 2, y: this.size.height / 2 - (n.y + H / 2) * z };
    }
    cx.notify();
  }

  fit(all) {
    const { width, height } = this.size, scene = this.scene;
    const scale = Math.min((width - 56) / scene.width, (height - 56) / scene.height);
    const z = clamp(scale, all ? 0.04 : 0.56, 1.12);
    this.view = { z, x: Math.max(28, (width - scene.width * z) / 2), y: Math.max(28, (height - scene.height * z) / 2) };
  }

  zoom(factor, pos) {
    const { x, y, z } = this.view;
    const px = pos ? pos.x / this.scale : this.size.width / 2;
    const py = pos ? pos.y / this.scale : this.size.height / 2;
    const next = clamp(z * factor, 0.04, 2);
    this.view = { z: next, x: px - (px - x) * next / z, y: py - (py - y) * next / z };
  }

  render(cx) {
    this.spaces = spaces();
    this.scale = Number(settings().zoom) || 1;
    if (this.graph) this.rebuild();
    if (this.page === "server" && this.remote) {
      this.sessionStatus = new Map();
      if (this.activityLinks?.size) {
        const index = sessionIndex(this.spaces);
        for (const [key, members] of this.activityLinks)
          this.sessionStatus.set(key, linkedSessions(members, this.spaces, index.panes, index.reports));
      }
      if (this.serverView) this.activity = this.serverCounts(this.serverView.activity);
    }
    this.remember();
    return render(this, palette(theme(), settings().dark !== false));
  }
}
