"""Private Beads repository shared by the Herdr panel, CLI and launch agent."""
from contextlib import contextmanager
from copy import deepcopy
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time

import catalog
import flows
import media
import structure
import reviews
import vault

HOME = Path(os.getenv("HERDR_APP_HOME", Path.home() / ".config/herdr-app")).resolve()
# Existing stores stay in place. Never create a second database on upgrade.
legacy = HOME / "data/workgraph"
ROOT = legacy if legacy.exists() else HOME / "data/strand"
REPO = ROOT / "beads"
OLD = ROOT.parent / "workgraphs.json"
JOURNAL = ROOT / "pending.json"
SIGNAL = ROOT / "queue/active"


def encode(data):
    return json.dumps(data, ensure_ascii=False, separators=(",", ":"), sort_keys=True)


def digest(data):
    return hashlib.sha256(encode(data).encode()).hexdigest()[:16]


def atomic(path, data):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as tmp:
        tmp.write(encode(data).encode())
    os.replace(tmp.name, path)


def remote_sessions():
    # This optional cutover marker survives a missing CLI or an offline server.
    # It holds local terminal identities only. It is never a graph writer.
    return ROOT / "remote-sessions.json"


def require_local():
    if os.path.lexists(remote_sessions()):
        raise ValueError("This Strand library moved to Amythest. Use amy strand or open the remote project in Herdr.")


def bd(*args, lines=None, metadata=None):
    require_local()
    # Ignore any enclosing Gas Town rig, server routing, git worktree and hooks.
    env = {k: v for k, v in os.environ.items() if not k.startswith(("BEADS_", "BD_", "DOLT_", "GIT_", "GT_"))}
    private = ROOT / "home"
    private.mkdir(mode=0o700, exist_ok=True)
    env.update(HOME=str(private), DOLT_ROOT_PATH=str(private), XDG_CONFIG_HOME=str(private / ".config"),
               XDG_CACHE_HOME=str(private / ".cache"), BEADS_NO_AUTO_UPDATE="1", BD_NO_METRICS="1",
               DO_NOT_TRACK="1", DOLT_DISABLE_VERSION_CHECK="1", GIT_CONFIG_NOSYSTEM="1",
               GIT_CEILING_DIRECTORIES=str(ROOT), GIT_AUTHOR_NAME="Herdr Strand", GIT_AUTHOR_EMAIL="herdr@localhost",
               GIT_COMMITTER_NAME="Herdr Strand", GIT_COMMITTER_EMAIL="herdr@localhost")
    binary = shutil.which("bd") or "/opt/homebrew/bin/bd"
    cmd = [binary, "--sandbox", "--json", *args]
    if metadata is not None:
        atomic(ROOT / "metadata.json", {"workgraph": metadata})
        cmd.extend(["--metadata", "@" + str(ROOT / "metadata.json")])
    try:
        p = subprocess.run(cmd, cwd=REPO, text=True, input=lines, capture_output=True, timeout=90, env=env)
    finally:
        if metadata is not None:
            (ROOT / "metadata.json").unlink(missing_ok=True)
    if p.returncode:
        raise ValueError((p.stderr or p.stdout).strip()[:700] or "Beads failed")
    if args[0] in ("list", "ready"):
        return json.loads(p.stdout) or []


def meta(issue):
    return (issue.get("metadata") or {}).get("workgraph", {})


def deps(issue):
    return {(d["depends_on_id"], d["type"]) for d in issue.get("dependencies", [])}


def read_graphs(issues):
    result = []
    for epic in issues.values():
        settings = meta(epic)
        if epic["issue_type"] != "epic" or not settings.get("id") or settings.get("archived"):
            continue
        # The Beads snapshot is the version baseline. Do not mutate it when
        # combining controller and task files or editing the selected review.
        graph = dict(deepcopy(settings), name=epic["title"], epic=epic["id"], members=[], links=[], files=[], outputs=[])
        graph["files"] = graph.pop("rootFiles", [])
        child = [i for i in issues.values() if (epic["id"], "parent-child") in deps(i) and meta(i).get("member")]
        child.sort(key=lambda i: meta(i)["position"])
        ids = {i["id"]: meta(i)["member"]["id"] for i in child}
        for issue in child:
            data = deepcopy(meta(issue))
            m = dict(data["member"], title=issue["title"], bead=issue["id"], beadStatus=issue["status"])
            graph["members"].append(m)
            for k in ("files", "outputs"):
                graph[k].extend(dict(a, owner=m["id"]) for a in data.get(k, []))
            for source, kind in sorted(deps(issue)):
                if source not in ids:
                    continue
                if kind == "blocks":
                    graph["links"].append([ids[source], m["id"], data.get("imports", {}).get(source, [])])
                elif kind == "discovered-from":
                    m["parent"] = ids[source]
        if not graph.get("controller"):
            first = next((m for m in graph["members"] if structure.eligible(m)), None)
            if first:
                graph["controller"] = structure.identity(first)
        graph["count"] = len(catalog.artifacts(graph))
        graph["version"] = digest(graph)
        result.append(graph)
    flows.project(result, ROOT)
    return sorted(result, key=lambda g: -g.get("changed", 0))


def plan(graph, remove=False):
    gid = graph["id"]
    if not re.fullmatch("[a-zA-Z0-9_-]{1,60}", gid) or not graph["name"].strip():
        raise ValueError("Invalid Strand ID or name.")
    epic = "wg-" + gid
    settings = {k: graph[k] for k in ("id", "space", "spaceName", "root", "folder", "machine", "changed", "parentId", "controller", "priorControllers", "flows", "published", "approval") if k in graph}
    result = {epic: (graph["name"], dict(settings, archived=True) if remove else settings, set())}
    if remove:
        return result
    ids = {m["id"]: m.get("bead") or "wg-" + digest([gid, m["id"]]) for m in graph["members"]}
    if len(set(ids.values())) != len(graph["members"]):
        raise ValueError("Duplicate session in Strand.")
    external = {m["id"] for m in graph.get("priorControllers", [])}
    if graph.get("controller"):
        external.add(graph["controller"]["id"])
    if external - ids.keys():
        settings["rootFiles"] = [a for a in graph["files"] if a["owner"] in external and a["owner"] not in ids]
    parents = {i: {} for i in ids}
    for link in graph["links"]:
        a, b = link[:2]
        if a not in ids or b not in ids:
            raise ValueError("Unknown prerequisite.")
        selected = link[2] if len(link) == 3 else None
        if selected is not None and (not isinstance(selected, list) or not all(isinstance(t, str) for t in selected)):
            raise ValueError("Invalid input selection.")
        parents[b][a] = selected
    edges = {i: set(values) for i, values in parents.items()}
    for position, m in enumerate(graph["members"]):
        key = m["id"]
        if not re.fullmatch("wg-[0-9a-f]{16}", ids[key]):
            raise ValueError("Invalid Strand task ID.")
        if m.get("queued") and (m["provider"] not in ("Codex", "Claude") or not key.startswith("queue:")):
            raise ValueError("Invalid queued session.")
        links = {(epic, "parent-child")} | {(ids[src], "blocks") for src in parents[key]}
        if m.get("parent") in ids and m["parent"] not in parents[key]:
            links.add((ids[m["parent"]], "discovered-from"))
            edges[key].add(m["parent"])
        data = dict(position=position, member={k: v for k, v in m.items() if k not in ("bead", "beadStatus", "title")},
                    imports={ids[src]: selection for src, selection in parents[key].items()})
        for kind in ("files", "outputs"):
            data[kind] = [{k: v for k, v in a.items() if k != "owner"} for a in graph.get(kind, []) if a["owner"] == key]
        result[ids[key]] = (m["title"], data, links)
    while edges:
        roots = {k for k, values in edges.items() if not values}
        if not roots:
            raise ValueError("This link would form a cycle.")
        edges = {k: v - roots for k, v in edges.items() if k not in roots}
    return result


def apply(issues, desired):
    epic = next(iter(desired))
    current = {i for i, issue in issues.items() if (epic, "parent-child") in deps(issue) and meta(issue).get("member")}
    # Keep removed tasks and their history recoverable without making them runnable.
    for key in current - desired.keys():
        desired[key] = (issues[key]["title"], {"archived": meta(issues[key])["member"]}, set())
    owned = current | set(desired)
    remove, add = [], []
    for key, (title, data, links) in desired.items():
        issue = issues.get(key)
        if not issue:
            args = ["create", "-t", "epic" if key == epic else "task", "--id", key, "--title", title]
            if key != epic:
                args += ["--deps", "parent-child:" + epic]
            bd(*args, metadata=data)
            old = {(epic, "parent-child")} if key != epic else set()
        else:
            if not meta(issue) or (key != epic and key not in current and not meta(issue).get("archived")):
                raise ValueError("Bead belongs to another Strand.")
            update = ["--title", title] if issue["title"] != title else []
            if update or meta(issue) != data:
                bd("update", key, *update, metadata=data)
            old = {(src, kind) for src, kind in deps(issue)
                   if src in owned and kind in ("blocks", "discovered-from", "parent-child")}
        remove.extend(f"dep remove {key} {src}" for src, kind in sorted(old - links))
        add.extend(f"dep add {key} {src} {kind}" for src, kind in sorted(links - old))
    if remove or add:
        bd("batch", lines="\n".join(remove + add) + "\n")


def pick(graphs, name):
    found = [g for g in graphs if name in (g["id"], g["name"], g["epic"])]
    if len(found) != 1:
        raise ValueError("Choose a single Strand from strand-herdr list.")
    return found[0]


class Library:
    def __init__(self):
        if JOURNAL.exists():
            # A partially applied handoff can name a task that the interrupted
            # batch had yet to create. Recover before projecting the graph.
            self.issues = {i["id"]: i for i in bd("list", "--all", "--limit", "0")}
            self.commit(**json.loads(JOURNAL.read_bytes()))
        else:
            self.reload()
        marker = ROOT / "migration.json"
        if not marker.exists():
            old = json.loads(OLD.read_bytes()) if OLD.exists() else []
            if old:
                backups = ROOT / "backups"
                backups.mkdir(exist_ok=True)
                path = backups / ("legacy-" + digest(old) + ".json")
                if not path.exists():
                    shutil.copyfile(OLD, path)
            for g in reversed(old):
                if not any(n["id"] == g["id"] for n in self.graphs):
                    catalog.collect(g)
                    self.save(g)
            atomic(marker, {"graphs": [g["id"] for g in old], "legacy": digest(old)})
        self.signal()

    def reload(self):
        self.issues = {i["id"]: i for i in bd("list", "--all", "--limit", "0")}
        self.graphs = read_graphs(self.issues)

    def signal(self):
        if any(m.get("queued") and m["beadStatus"] != "closed" for g in self.graphs for m in g["members"]):
            SIGNAL.touch()
        else:
            SIGNAL.unlink(missing_ok=True)

    def save(self, graph, remove=False):
        # A CLI edit can mutate a materialized graph in place. Compare with
        # the original Beads snapshot before validating or releasing work.
        current = next((g for g in read_graphs(self.issues) if g["id"] == graph["id"]), {})
        if graph.get("version") != current.get("version"):
            raise ValueError("This graph changed. Refresh before editing.")
        if not remove and current:
            # Removing a session from the picker must not silently release a
            # pending job. Only an explicit dependency edit should do that.
            remaining = {m.get("bead") for m in graph["members"]}
            prior = {m["id"]: m for m in current["members"]}
            for a, b, _ in current["links"]:
                if prior[b].get("queued") and prior[b]["bead"] in remaining and prior[a]["bead"] not in remaining:
                    raise ValueError("A queued session needs this bead. Edit its inputs or remove it too.")
        structure.validate(self.graphs, graph, remove)
        if not remove and not graph.get("machine"):
            for item in graph["files"] + graph.get("outputs", []):
                path = item["target"]
                if path.startswith("/") and Path(path).suffix.lower() in media.VIDEO:
                    vault.capture(ROOT, path)
                    item.update(media.pointer(ROOT, path))
        graph["changed"] = time.time_ns() // 1_000_000
        plan(graph, remove)
        candidate = [g for g in self.graphs if g["id"] != graph["id"]] + ([] if remove else [graph])
        flows.project(candidate, ROOT)
        record = {k: v for k, v in graph.items() if not k.startswith("_")}
        atomic(JOURNAL, {"graph": record, "remove": remove})
        return self.commit(graph, remove)

    def commit(self, graph, remove):
        apply(self.issues, plan(graph, remove))
        self.reload()
        stored = graph if remove else pick(self.graphs, graph["id"])
        if not remove and len(stored["members"]) != len(graph["members"]):
            raise ValueError("Beads membership verification failed.")
        self.signal()
        JOURNAL.unlink()
        catalog.sync(ROOT, stored, remove)
        reviews.refresh_existing(ROOT, self.graphs)
        if not remove:
            for m in stored["members"]:
                path = ROOT / "inputs" / (m["bead"] + ".json")
                if path.exists() and "delivered" not in m and not m.get("queued"):
                    atomic(path, {"bead": m["bead"], "graph": stored["id"], "artifacts": vault.materialize(ROOT, catalog.inputs(stored, m))})
        return stored

    def refresh(self, graph, history=None, force=False):
        before = digest(graph.get("outputs", []))
        catalog.collect(graph, history)
        if digest(graph["outputs"]) != before:
            return self.save(graph)
        catalog.sync(ROOT, graph, force=force)
        return graph

    def task(self, bead):
        for g in self.graphs:
            for m in g["members"]:
                if m["bead"] == bead:
                    return g, m
        raise ValueError("Unknown task. Run strand-herdr tasks GRAPH.")

    def status(self, bead, close):
        g, m = self.task(bead)
        if close and flows.blocked(g, m):
            raise ValueError("Waiting for " + ", ".join(f["label"] + " · " + f["reason"] for f in flows.blocked(g, m)))
        if close and m.get("queued"):
            raise ValueError("Remove the queued session to cancel it.")
        if close and any(b == m["id"] and p["beadStatus"] != "closed" for a, b, _ in g["links"]
                         for p in g["members"] if a == p["id"]):
            raise ValueError("Close the prerequisites first.")
        if close:
            # Capture the most recent outputs before releasing the next step.
            self.refresh(g)
        bd("close" if close else "reopen", bead)
        self.reload()
        self.signal()
        reviews.refresh_existing(ROOT, self.graphs)


@contextmanager
def library():
    ROOT.mkdir(mode=0o700, parents=True, exist_ok=True)
    ROOT.chmod(0o700)
    SIGNAL.parent.mkdir(mode=0o700, exist_ok=True)
    with OLD.with_suffix(".lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        require_local()
        if not (REPO / ".beads/metadata.json").exists():
            if (ROOT / "migration.json").exists():
                raise ValueError("Strand database missing. Restore the Beads folder first.")
            REPO.mkdir(mode=0o700, exist_ok=True)
            bd("init", "--prefix", "wg", "--skip-hooks", "--skip-agents", "--non-interactive")
        yield Library()
