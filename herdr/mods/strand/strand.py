#!/usr/bin/env python3
"""Create a Strand or join one from the current Herdr session."""
import argparse
import json
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import sys
import uuid
import time

sys.dont_write_bytecode = True
import catalog
import flows
import media
import runner
import structure
import reviews
import vault
import store

UUID = re.compile(r"[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}", re.I)



def amy_search(query, limit=30):
    """Search the configured Amythest server (cli.yaml) through amy."""
    amy = Path.home() / "bin/amy"
    binary = str(amy) if amy.is_file() else "amy"
    result = subprocess.run([binary, "search", "-json", "-limit", str(limit), "--", query],
                            stdin=subprocess.DEVNULL, text=True, capture_output=True, timeout=20)
    if result.returncode:
        raise ValueError("Search is unavailable. Check amy and your connection.")
    return json.loads(result.stdout).get("hits", [])

def read(command):
    p = subprocess.run(command, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=10)
    if p.returncode:
        raise ValueError(p.stderr.decode(errors="replace").strip() or "No live Herdr session found.")
    return json.loads(p.stdout)


def codex_info(session):
    db = Path(os.getenv("CODEX_HOME", Path.home() / ".codex")) / "state_5.sqlite"
    if session and db.is_file():
        con = sqlite3.connect(db.resolve().as_uri() + "?mode=ro", uri=True)
        try:
            return con.execute("SELECT name, cwd FROM threads WHERE id=?", (session,)).fetchone()
        finally:
            con.close()


def context(terminal=None):
    spaces = read(["herdr-app", "ls"])["spaces"]
    locations = {p["terminal"]: s for s in spaces for tab in s["tabs"] for p in tab["terminals"] if p.get("terminal")}
    address = terminal or os.getenv("HC_TERMINAL_ID")
    thread = None if terminal else os.getenv("CODEX_THREAD_ID")
    # A long-lived app server can inherit a stale HC_TERMINAL_ID. Match its
    # current thread to one live Codex title, never to the focused tab by default.
    info = codex_info(thread)
    if info and info[0]:
        matches = []
        for s in spaces:
            if s.get("machine"):
                continue
            for tab in s["tabs"]:
                for p in tab["terminals"]:
                    if p.get("app") == "codex":
                        t = read(["hc", "get", p["terminal"], "--json"])
                        if clean_title(t) == info[0]:
                            matches.append(p["terminal"])
        if len(matches) == 1:
            address = matches[0]
        elif address not in matches:
            address = None
    if address not in locations:
        raise ValueError("Run this inside a Herdr pane or specify --terminal <address> from herdr-app ls.")
    space = locations[address]
    t = read(["hc", "get", address, "--json"])
    fg = t.get("foreground") or {}
    args = fg.get("argv") or []
    app = (t.get("status") or {}).get("app", "") if isinstance(t.get("status"), dict) else ""
    provider = "Claude" if "claude" in app else "Codex" if "codex" in app else "Terminal"
    session = None
    if not space.get("machine"):
        if provider == "Codex":
            session = thread
        if provider == "Claude" and fg.get("pid"):
            path = Path(os.getenv("CLAUDE_CONFIG_DIR", Path.home() / ".claude")) / "sessions" / (str(fg["pid"]) + ".json")
            if path.is_file():
                session = json.loads(path.read_bytes()).get("sessionId")
        for arg, value in zip(args, args[1:]):
            if arg in ("--resume", "resume", "--session-id", "-r") and UUID.fullmatch(value):
                session = value
    key = "hc:" + address + ":" + str(t["created_ms"])
    identity = provider.lower() + ":" + session if session and UUID.fullmatch(session) and provider != "Terminal" else key
    cwd = fg.get("cwd") or t["cwd"]
    if provider == "Codex" and session:
        info = codex_info(session)
        if info:
            cwd = info[1]
    return space, dict(id=identity, terminalKey=key, title=clean_title(t) or provider + " · " + address,
                       cwd=cwd, provider=provider, time=t["created_ms"])


def clean_title(t):
    return re.sub(r"^[^\w]+", "", t.get("title") or "").split(" | ")[0].strip()


def change(graphs, args, space, node):
    if args.command == "create":
        graph = dict(id=uuid.uuid4().hex[:12], name=args.name.strip(), space=space["id"], spaceName=space["name"],
                     root=space.get("folder", ""), machine=space.get("machine"), members=[node], links=[], files=[], count=0)
        if not graph["name"]:
            raise ValueError("Give the Strand a name.")
        graphs.insert(0, graph)
    else:
        matches = [g for g in graphs if args.name in (g["id"], g["name"]) and g["space"] == space["id"]]
        if len(matches) != 1:
            raise ValueError("Choose one Strand in this space by ID using strand-herdr list.")
        graph = matches[0]
        current = next((m for m in graph["members"] if m["id"] == node["id"] or
                        (m["id"].startswith("hc:") and m.get("terminalKey") == node["terminalKey"])), None)
        if not current and args.command == "attach" and structure.same(graph.get("controller"), node):
            current = graph["controller"]
        if not current:
            graph["members"].append(node)
        elif current["id"] != node["id"] and current in graph["members"] and current["id"].startswith("hc:"):
            runner.bind(graph, current, node["id"])
            current.update(node)
        if args.command == "attach":
            target = args.target
            if re.fullmatch(r"https://(?:github\.com/[\w.-]+/[\w.-]+/pull/|gitlab\.com/(?:[\w.-]+/)+-/merge_requests/)\d+", target):
                kind, title = "pr", target.split("/")[4] + " #" + target.split("/")[-1]
            else:
                file = Path(target).expanduser().resolve(strict=True)
                if not file.is_file():
                    raise ValueError("Attach a file or a pull request URL.")
                title, target = file.name, str(file)
                ext = file.suffix.lower()
                kind = "review" if ext in (".html", ".htm") else "media" if ext in (
                    ".png", ".jpg", ".jpeg", ".mp4", ".mov", ".gif", ".webm", ".webp") else "sim" if ext in (
                    ".npz", ".npy", ".bag", ".mcap", ".glb", ".stl") else "doc"
            owner = (current or node)["id"]
            if not any(f["target"] == target and f["owner"] == owner for f in graph["files"]):
                graph["files"].append(dict(target=target, kind=kind, title=title, owner=owner,
                                            sim=kind != "doc" and bool(re.search(r"/(sim|gait|simulations?)/", target, re.I))))
    return graph


def include_helpers(graph, node):
    # Mirror the picker for a new local Strand. Do not add unrelated roots.
    from index import index
    history = index({"root": graph["root"], "folders": [node["cwd"]]})
    ids = {node["id"]}
    while True:
        additions = [m for m in history["sessions"] if m.get("parent") in ids and m["id"] not in ids]
        if not additions:
            break
        for m in additions:
            graph["members"].append({k: m[k] for k in ("id", "title", "time", "cwd", "provider", "helper", "parent")})
            ids.add(m["id"])
    catalog.collect(graph, history)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("list", help="List saved Strands")
    commands.add_parser("open", help="Show a Strand in Herdr").add_argument("name")
    for command, help_text in [("create", "Create a named Strand with this session"),
                               ("add", "Add this session to a Strand"),
                               ("attach", "Add this session and one file or PR")]:
        sub = commands.add_parser(command, help=help_text)
        sub.add_argument("name", help="Strand name" if command == "create" else "Strand name or ID")
        if command == "attach":
            sub.add_argument("target")
        sub.add_argument("--terminal", help="Use this Herdr terminal address instead of the current one")
    commands.add_parser("migrate", help="Import the legacy library once, verify and rebuild the index")
    commands.add_parser("install-runner", help="Register the per-user, on-demand macOS session launcher")
    commands.add_parser("run-ready", help="Start eligible queued tasks once")
    sub = commands.add_parser("media", help="List, verify or recover local recording objects")
    sub.add_argument("name")
    sub.add_argument("--recursive", action="store_true")
    sub.add_argument("--verify", action="store_true")
    sub.add_argument("--restore", type=Path, metavar="NEW_DIRECTORY")
    sub = commands.add_parser("publish", help="Select outputs for local Strand handoffs")
    sub.add_argument("name")
    sub.add_argument("targets", nargs="*")
    sub.add_argument("--remove", action="store_true")
    sub = commands.add_parser("approve", help="Approve the current graph results for handoff")
    sub.add_argument("name")
    sub.add_argument("--revoke", action="store_true")
    sub = commands.add_parser("handoffs", help="Inspect outgoing and incoming Strand handoffs")
    sub.add_argument("name")
    sub = commands.add_parser("feed", help="Connect child graphs or member beads on a parent board")
    sub.add_argument("name")
    sub.add_argument("source", help="Child graph ID or member bead")
    sub.add_argument("destination", help="Receiving bead in this graph or a direct child")
    sub.add_argument("--remove", action="store_true")
    def gate_flags(sub):
        group = sub.add_mutually_exclusive_group()
        group.add_argument("--complete", action="store_true", help="Require all tasks closed instead of approval")
        group.add_argument("--milestone", action="append", metavar="BEAD", help="Require this child task, repeat for all required tasks")
        selection = sub.add_mutually_exclusive_group()
        selection.add_argument("--pick", action="append", metavar="TARGET")
        selection.add_argument("--wait-only", action="store_true")
    gate_flags(sub)
    for op in ("search", "reindex", "tasks", "queue"):
        sub = commands.add_parser(op)
        sub.add_argument("name", help="Graph ID or name")
        if op == "search":
            sub.add_argument("query")
        if op == "queue":
            sub.add_argument("title")
            sub.add_argument("--provider", choices=["Codex", "Claude"], default="Codex")
            sub.add_argument("--after", action="append", default=[], help="Require this bead and import all its outputs")
            sub.add_argument("--wait", action="append", default=[], help="Require this bead without importing outputs")
            sub.add_argument("--take", action="append", default=[], metavar="BEAD=TARGET", help="Require this bead and import this artifact")
            sub.add_argument("--cwd", type=Path)
            sub.add_argument("--from-graph", help="Require a direct child of this graph")
            gate_flags(sub)
            sub.add_argument("--prompt", help="Optional first message to send on launch")
    for op in ("done", "reopen", "inputs"):
        sub = commands.add_parser(op)
        sub.add_argument("bead", nargs="?" if op == "inputs" else None, default=os.getenv("WORKGRAPH_BEAD"))
    sub = commands.add_parser("nest", help="Put a Strand inside a parent in the same space")
    sub.add_argument("parent")
    sub.add_argument("child")
    commands.add_parser("unnest", help="Return a graph to the top level").add_argument("child")
    for op in ("control", "review", "artifacts"):
        sub = commands.add_parser(op, help={"control": "Set the controlling session",
            "review": "Register an HTML review or show its local path",
            "artifacts": "List outputs with their original and available paths"}[op])
        sub.add_argument("name", help="Strand ID or name")
        if op == "review":
            sub.add_argument("file", nargs="?", help="HTML file to register")
            sub.add_argument("--open", action="store_true", help="Open in the browser")
            sub.add_argument("--summary", action="store_true", help="Show the automatic overview")
            sub.add_argument("--clear", action="store_true", help="Unpin the review, keeping the artifact")
        selection = sub.add_mutually_exclusive_group()
        selection.add_argument("--bead", help="Select a membership by bead ID")
        selection.add_argument("--terminal", help="Select a live Herdr terminal")
        if op != "control":
            selection.add_argument("--controller", action="store_true", help="Select the controlling session")
    args = parser.parse_args()
    try:
        op = args.command
        space, node = context(args.terminal) if op in ("create", "attach", "add") else (None, None)
        if op in ("control", "review", "artifacts") and not args.bead:
            if args.terminal or op == "control":
                space, node = context(args.terminal)
            elif not args.controller and os.getenv("WORKGRAPH_BEAD"):
                args.bead = os.environ["WORKGRAPH_BEAD"]
            elif not args.controller and os.getenv("HC_TERMINAL_ID"):
                space, node = context()
        if op == "inputs" and not args.bead:
            space, node = context()
        def add_feed(g, source, dest, entry=None, remove=False):
            selected = [] if args.wait_only else args.pick
            gate = "complete" if args.complete else "milestone" if args.milestone else "approval"
            flows.connect(g, source, dest, selected, gate, args.milestone, entry, remove)
        with store.library() as lib:
            if op == "list":
                for g in lib.graphs:
                    print(g["id"], g["spaceName"], g["name"], len(g["members"]), sep="\t")
            elif op == "media":
                g = store.pick(lib.graphs, args.name)
                data = media.manifest(store.ROOT, lib.graphs, g, args.recursive)
                if args.verify or args.restore:
                    total, size = media.check(store.ROOT, data, args.restore)
                    print(len(data["files"]), "paths,", total, "verified recordings,", size, "unique bytes")
                else:
                    print(json.dumps(data, ensure_ascii=False, indent=2))
            elif op in ("approve", "publish", "handoffs", "feed"):
                g = store.pick(lib.graphs, args.name)
                if op == "publish":
                    if args.targets:
                        paths = [p if p.startswith("https://") else str(Path(p).expanduser().resolve()) for p in args.targets]
                        flows.publish(g, paths, args.remove)
                        g = lib.save(g)
                    for item in g["_published"]:
                        print(item["title"], item["target"], sep="\t")
                elif op == "approve":
                    flows.approve(g, store.ROOT, args.revoke)
                    print(lib.save(g)["name"], "approval revoked" if args.revoke else "approved")
                elif op == "feed":
                    src = next((m["id"] for m in g["members"] if m["bead"] == args.source), None)
                    if not src:
                        src = flows.PREFIX + store.pick(lib.graphs, args.source)["id"]
                    board, member = lib.task(args.destination)
                    local = board["id"] == g["id"]
                    add_feed(g, src, member["id"] if local else flows.PREFIX + board["id"],
                             None if local else member["bead"], args.remove)
                    print(lib.save(g)["name"], "handoff removed" if args.remove else "handoff saved")
                else:
                    print(json.dumps(dict(approved=g["_approved"], flows=g["_flowStates"], incoming=g["_incoming"]),
                                     indent=2, ensure_ascii=False))
            elif op in ("nest", "unnest"):
                g = store.pick(lib.graphs, args.child)
                g["parentId"] = store.pick(lib.graphs, args.parent)["id"] if op == "nest" else None
                lib.save(g)
                print(g["name"], g["parentId"] or "Top level", sep="\t")
            elif op in ("review", "control", "artifacts"):
                g = store.pick(lib.graphs, args.name)
                if node:
                    if space["id"] != g["space"]:
                        raise ValueError("Choose a session in the graph's Herdr space.")
                    candidates = g["members"] + ([g["controller"]] if g.get("controller") else [])
                    m = next((s for s in candidates if structure.same(s, node)), None)
                    if not m and op != "control":
                        raise ValueError("Join this graph first or specify --controller or --bead.")
                    m = m or node
                else:
                    m = reviews.session(g, args.bead)
                if op == "control":
                    structure.set_controller(g, m)
                    print(lib.save(g)["controller"]["title"])
                elif op == "artifacts":
                    print(json.dumps([dict(a, available=reviews.resolve(store.ROOT, a["target"]))
                                      for a in reviews.files(g, m)], ensure_ascii=False, indent=2))
                else:
                    if args.file or args.clear:
                        if args.clear:
                            m.pop("review", None)
                        else:
                            reviews.publish(g, m, args.file)
                        key = m.get("bead") or m["id"]
                        g = lib.save(g)
                        m = reviews.session(g, key)
                    path = reviews.browser_page(store.ROOT, g, m, lib.graphs, args.summary)
                    print(path)
                    if args.open:
                        subprocess.run(["/usr/bin/open", str(path)], check=True)
            elif op == "open":
                gid = store.pick(lib.graphs, args.name)["id"]
            elif op == "install-runner":
                runner.install()
                print(runner.AGENT)
            elif op in ("migrate", "reindex"):
                for g in lib.graphs if op == "migrate" else [store.pick(lib.graphs, args.name)]:
                    g = lib.refresh(g, force=True)
                    print(g["id"], g["epic"], len(g["members"]), "sessions", g["count"], "artifacts")
            elif op == "tasks":
                graph = store.pick(lib.graphs, args.name)
                ids = {m["id"]: m["bead"] for m in graph["members"]}
                for m in graph["members"]:
                    parents = [ids[a] for a, b, _ in graph["links"] if b == m["id"]]
                    parents.extend(f["label"] + (" (pending)" if not f["ready"] else " (ready)") for f in graph["_incoming"].get(m["id"], []))
                    print(m["bead"], m["beadStatus"], m["title"], "queued" if m.get("queued") else "",
                          "after " + ",".join(parents) if parents else "", m.get("problem", ""), sep="\t")
            elif op == "search":
                # One search: the Amythest server amy is configured for.
                for item in amy_search(args.query):
                    print(item["kind"], item["title"], item["href"], item.get("text", ""), sep="\t")
            elif op == "inputs":
                if args.bead:
                    graph, member = lib.task(args.bead)
                else:
                    matches = [(g, m) for g in lib.graphs for m in g["members"]
                               if m["id"] == node["id"] or m.get("terminalKey") == node["terminalKey"]]
                    if len(matches) != 1:
                        raise ValueError("Specify a bead ID from strand-herdr tasks GRAPH.")
                    graph, member = matches[0]
                print(json.dumps(vault.materialize(store.ROOT, catalog.inputs(graph, member)), ensure_ascii=False, indent=2))
            elif op in ("done", "reopen", "run-ready", "queue"):
                if op in ("done", "reopen"):
                    lib.status(args.bead, op == "done")
                if op == "queue":
                    g = store.pick(lib.graphs, args.name)
                    if not args.from_graph and (args.milestone or args.complete or args.wait_only or args.pick):
                        raise ValueError("Choose a source with --from-graph first.")
                    if g.get("machine"):
                        raise ValueError("Queue sessions in a local space.")
                    if not runner.AGENT.is_file():
                        raise ValueError("Run strand-herdr install-runner first.")
                    directory = (args.cwd or Path(g.get("folder") or g["root"])).expanduser().resolve(strict=True)
                    if not directory.is_dir() or not args.title.strip():
                        raise ValueError("Specify a title and working directory.")
                    key = "queue:" + uuid.uuid4().hex
                    m = dict(id=key, title=args.title.strip(), cwd=str(directory), time=int(time.time()*1000),
                             provider=args.provider, queued=True, prompt=args.prompt or "")
                    rules = {i: [] for i in args.wait}
                    for value in args.take:
                        bead, target = value.split("=", 1)
                        rules.setdefault(bead, []).append(target)
                    rules.update({i: None for i in args.after})
                    ids = {n["bead"]: n["id"] for n in g["members"]}
                    for bead, targets in rules.items():
                        if bead not in ids:
                            raise ValueError("Unknown prerequisite " + bead)
                        g["links"].append([ids[bead], key, targets])
                    catalog.inputs(g, m)
                    g["members"].append(m)
                    if args.from_graph:
                        add_feed(g, flows.PREFIX + store.pick(lib.graphs, args.from_graph)["id"], key)
                    print(lib.save(g)["members"][-1]["bead"])
                for started in runner.run_ready(lib):
                    print(started["bead"], started["address"])
            else:
                graph = change(list(lib.graphs), args, space, node)
                if op == "create" and not space.get("machine") and not node["id"].startswith("hc:"):
                    include_helpers(graph, node)
                else:
                    catalog.collect(graph)
                lib.save(graph)
                print(graph["id"], graph["name"], sep="\t")
        if op == "open":
            if "strand" not in read(["herdr-app", "status"])["overlays"]:
                read(["herdr-app", "do", "mod.open", "--name", "strand"])
            read(["herdr-app", "do", "strand.open-" + gid])
    except (ValueError, OSError, sqlite3.Error, subprocess.SubprocessError) as e:
        parser.error(str(e))


if __name__ == "__main__":
    main()
