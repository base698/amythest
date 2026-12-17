"""Small JSON interface for the native panel. No file contents in the library."""
import fcntl
import json
import re
import sys
import shutil
import subprocess
from pathlib import Path

import catalog
import flows
import runner
import reviews
import structure
import store
import workspace
from index import index


def session_matches(graphs, roots, refs=None):
    """Resolve exact beads beneath locally paired roots, never a remote session ID."""
    library = {g["id"]: g for g in graphs}
    wanted = {(roots.get(r["project"]), r["bead"]) for r in refs or [] if roots.get(r["project"])}
    result = []
    for graph in graphs:
        parent, visited = graph, set()
        while parent and parent.get("parentId") and parent["id"] not in visited:
            visited.add(parent["id"])
            parent = library.get(parent["parentId"])
        if not parent or parent.get("parentId") or parent.get("epic") not in roots.values():
            continue
        for m in graph["members"]:
            if refs is None:
                # Activity needs only the identity for a direct match. Never
                # pass launch data, file paths or a command to the counter.
                if m.get("bead") and m["provider"] != "Test" and not m.get("queued"):
                    result.append(dict(bead=m["bead"], space=graph["space"], provider=m["provider"],
                                       id=m["id"], terminalKey=m.get("terminalKey")))
            elif (parent.get("epic"), m.get("bead")) in wanted:
                result.append({"graph": graph["id"], "bead": m["bead"], "provider": m["provider"],
                               "title": m["title"], "group": graph["name"], "space": graph["space"],
                               "id": m["id"], "terminalKey": m.get("terminalKey"), "cwd": m.get("cwd"),
                               "helper": bool(m.get("helper")), "queued": bool(m.get("queued"))})
    return result


def agent_tree(graphs):
    """List only terminal incarnations. A parent may itself be a member."""
    by_id = {g["id"]: g for g in graphs}

    def key(member):
        return (member or {}).get("terminalKey")

    result = []
    for graph in graphs:
        parent = by_id.get(graph.get("parentId")) or {}
        lead = key(graph.get("controller"))
        outer = key(parent.get("controller"))
        if lead and outer and lead != outer:
            result.append({"key": lead, "parent": outer, "closed": False})
        for member in graph["members"]:
            child = key(member)
            if not child or child == lead:
                continue
            result.append({"key": child, "parent": lead or outer,
                           "closed": member.get("beadStatus") == "closed" and not member.get("queued")})
    return result


def find_amy():
    amy = Path.home() / "bin/amy"
    return str(amy) if amy.is_file() else shutil.which("amy")


def bridge(req):
    op = req["op"]
    if op in ("agent-tree", "activity-links"):
        if op == "activity-links":
            path = store.ROOT / "server-links.json"
            if not path.is_file():
                return []
            roots = json.loads(path.read_bytes())
            projects = [(key, name, roots[key][name]) for name, key in req["keys"].items()
                        if re.fullmatch("[0-9a-f]{32}", key) and roots.get(key, {}).get(name)]
            if not projects:
                return []
        if store.remote_sessions().exists():
            graphs = json.loads(store.remote_sessions().read_bytes())
            if op == "activity-links":
                return [[key, session_matches(graphs, {name: root})] for key, name, root in projects]
            return agent_tree(graphs)
        # A sidebar refresh must never initialize a library, run queued work
        # or attempt recovery. Read the same local snapshot under its lock.
        if not (store.REPO / ".beads/metadata.json").is_file():
            return []
        with store.OLD.with_suffix(".lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_SH)
            if store.JOURNAL.exists():
                return []
            issues = {i["id"]: i for i in store.bd("list", "--all", "--limit", "0")}
            graphs = store.read_graphs(issues)
            if op == "activity-links":
                return [[key, session_matches(graphs, {name: root})] for key, name, root in projects]
            return agent_tree(graphs)
    if op == "viewer":
        binary = find_amy()
        if not binary:
            store.require_local()
            return {"viewer": "local"}
        args = [binary, "strand"]
        if req.get("project"):
            args.extend(["-project", req["project"]])
        if req.get("canvases"):
            args.extend(["-bead", req["bead"], "-canvases"])
        result = subprocess.run(args, stdin=subprocess.DEVNULL, text=True,
                                capture_output=True, timeout=16)
        if result.returncode:
            raise ValueError("Cannot load Strand. Check amy strand and your connection.")
        return json.loads(result.stdout)
    if op == "workspace":
        binary = find_amy()
        if not binary:
            raise ValueError("Install amy to read the workspace picker.")
        return workspace.read(binary, req.get("space"))
    if op == "session-links":
        # The key is generated by amy from the configured endpoint,
        # authenticated account and project. No workspace is rebound here.
        path = store.ROOT / "server-links.json"
        if not path.is_file():
            return []
        roots = json.loads(path.read_bytes()).get(req["key"])
        if not roots:
            return []
        if store.remote_sessions().exists():
            return session_matches(json.loads(store.remote_sessions().read_bytes()), roots, req["refs"])
        with store.library() as lib:
            return session_matches(lib.graphs, roots, req["refs"])
    if op == "root":
        return {"root": str(store.ROOT)}
    if op == "resolve":
        target = reviews.resolve(store.ROOT, req["target"])
        if not target:
            raise ValueError("No original or saved copy is available.")
        return {"target": target}
    if op == "search":
        return [{"target": a["target"], "words": a["words"], "snippet": a["snippet"]}
                for a in catalog.search(store.ROOT, req["id"], req["q"]) if a["words"]]
    response = {}
    if op == "refresh":
        response["history"] = index(req["scope"])
    with store.library() as lib:
        if op in ("publish", "approve"):
            g = store.pick(lib.graphs, req["id"])
            if g["version"] != req["version"]:
                raise ValueError("Graph changed. Refresh first.")
            if op == "publish":
                flows.publish(g, [req["target"]], req["remove"])
            else:
                flows.approve(g, store.ROOT, req["remove"])
            lib.save(g)
        elif op in ("review", "pin"):
            g = store.pick(lib.graphs, req["id"])
            m = reviews.session(g, req["key"])
            if op == "review":
                return {"target": str(reviews.browser_page(store.ROOT, g, m, lib.graphs, req.get("summary")))}
            if req.get("target"):
                reviews.publish(g, m, req["target"])
            else:
                m.pop("review", None)
            lib.save(g)
        elif op == "nest":
            g = store.pick(lib.graphs, req["child"])
            if g["version"] != req["version"]:
                raise ValueError("Graph changed. Refresh first.")
            g["parentId"] = req.get("parent")
            lib.save(g)
        elif op == "control":
            g = store.pick(lib.graphs, req["id"])
            if g["version"] != req["version"]:
                raise ValueError("Graph changed. Refresh first.")
            m = req["member"]
            structure.set_controller(g, next((s for s in g["members"] if structure.same(s, m)), m))
            lib.save(g)
        elif op == "save":
            g = req["graph"]
            if not req.get("remove"):
                if any(m.get("queued") for m in g["members"]) and not runner.AGENT.is_file():
                    raise ValueError("Run strand-herdr install-runner to enable queued sessions.")
                catalog.collect(g, {"artifacts": []})
            lib.save(g, req.get("remove", False))
        elif op == "refresh":
            g = store.pick(lib.graphs, req["id"])
            lib.refresh(g, response["history"])
        elif op == "status":
            lib.status(req["bead"], req["close"])
        elif op != "list":
            raise ValueError("Unknown Strand operation")
        if op in ("save", "status"):
            response["started"] = runner.run_ready(lib)
        response["graphs"] = lib.graphs
    return response


if __name__ == "__main__":
    try:
        arg = sys.argv[1]
        if re.fullmatch(r"request-[a-z0-9-]+\.json", arg):
            path = store.ROOT / arg
            arg = path.read_bytes()
            path.unlink()
        print(store.encode(bridge(json.loads(arg))))
    except Exception as exc:
        sys.exit(" ".join(str(exc).split())[:360])
