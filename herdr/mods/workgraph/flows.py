"""One boundary at a time. Persist the contract on its enclosing Beads epic.
Only the derived projection is sent to a recipient. Never copy source sessions.
"""
from hashlib import sha256
import json

import catalog
import vault

PREFIX = "workgraph:"


def publish(g, targets, remove=False):
    selected = list(g.get("published", []))
    available = catalog.artifacts(g)
    for target in targets:
        if remove:
            selected = [p for p in selected if p != target]
        elif target not in available:
            raise ValueError("Attach this output to the graph first: " + target)
        elif target not in selected:
            selected.append(target)
    g["published"] = selected


def stamp(g, root):
    # Approval covers this set of results, including the content of local files.
    refs = []
    for path in g.get("published", []):
        if path.startswith("/"):
            signature = vault.local(path) or vault.entry(root, path)[1]
            refs.append([path, signature])
        else:
            refs.append(path)
    state = [refs, (g.get("controller") or {}).get("id"), g.get("links") or [], g.get("flows") or [],
             [(m.get("bead"), m.get("beadStatus"), m.get("prompt")) for m in g["members"]]]
    return sha256(json.dumps(state, sort_keys=True).encode()).hexdigest()


def approve(g, root, revoke=False):
    if revoke:
        g.pop("approval", None)
        return
    if not g.get("controller"):
        raise ValueError("Choose a controller before approving this workgraph.")
    if any(not f["ready"] for rows in g.get("_incoming", {}).values() for f in rows):
        raise ValueError("Resolve the incoming handoffs first.")
    if any(not vault.resolve(root, t) for t in g.get("published", []) if t.startswith("/")):
        raise ValueError("Restore missing published artifacts before approving.")
    g["approval"] = stamp(g, root)


def blocked(g, m):
    return [f for f in g.get("_incoming", {}).get(m["id"], []) if not f["ready"]]


def connect(g, source, dest, targets=None, gate="approval", beads=None, entry=None, remove=False):
    rules = [f for f in g.get("flows", []) if (f["from"], f["to"], f.get("entry")) != (source, dest, entry)]
    if not remove:
        rules.append(dict({"from": source, "to": dest}, targets=targets, gate=gate, beads=beads or [], entry=entry))
    g["flows"] = rules


def check_cycle(g):
    edges = {m["id"]: set() for m in g["members"]}
    for m in g["members"]:
        if m.get("parent") in edges:
            edges[m["id"]].add(m["parent"])
    for src, dst, *_ in g["links"]:
        edges[dst].add(src)
    for f in g.get("flows", []):
        edges.setdefault(f["from"], set())
        edges.setdefault(f["to"], set()).add(f["from"])
    while edges:
        ready = {n for n, parents in edges.items() if not parents}
        if not ready:
            raise ValueError("This handoff would create a cycle across workgraphs.")
        edges = {n: p - ready for n, p in edges.items() if n not in ready}


def project(graphs, root):
    """Run on fresh data under the library lock and before journaling a change."""
    for g in graphs:
        g["_incoming"], g["_flowStates"] = {}, []
        available = catalog.artifacts(g)
        if any(p not in available for p in g.get("published", [])):
            raise ValueError("Unpublish the artifact before detaching it or removing its owner.")
        g["_published"] = [available[p] for p in g.get("published", [])]
        g["_approved"] = bool(g.get("approval") and g["approval"] == stamp(g, root))
    conditions = []
    for g in graphs:
        if not g.get("flows"):
            continue
        children = {PREFIX + child["id"]: child for child in graphs if child.get("parentId") == g["id"]}
        members = {m["id"]: m for m in g["members"]}
        seen = set()
        for f in g["flows"]:
            src, dst, entry = f["from"], f["to"], f.get("entry")
            if (src, dst, entry) in seen:
                raise ValueError("Duplicate workgraph handoff.")
            seen.add((src, dst, entry))
            if not (src in children or dst in children):
                raise ValueError("Use direct child workgraphs for handoffs. Remove their links before moving them.")
            if dst in children:
                receiver = children[dst]
                target = next((n for n in receiver["members"] if entry and n.get("bead") == entry), None)
            else:
                receiver, target = g, members.get(dst)
            if not target:
                raise ValueError("Choose a receiving task. Disconnect existing handoffs before moving it.")
            if src in children:
                source = children[src]
                label, items = source["name"], source["_published"]
                tasks = {m.get("bead"): m for m in source["members"]}
                gate = f.get("gate", "approval")
                required = list(tasks)
                if gate == "approval":
                    ready, reason = source["_approved"], "Controller approval"
                elif gate == "complete":
                    ready = bool(tasks) and all(m.get("beadStatus") == "closed" for m in tasks.values())
                    reason = "All tasks closed"
                elif gate == "milestone":
                    required = f.get("beads", [])
                    if not required or any(b not in tasks or not b for b in required):
                        raise ValueError("Choose existing milestone tasks inside " + label)
                    ready = all(tasks[b].get("beadStatus") == "closed" for b in required)
                    reason = "Milestones · " + ", ".join(tasks[b]["title"] for b in required)
                else:
                    raise ValueError("Choose approval, completion or milestone.")
            elif src in members:
                label, ready = members[src]["title"], members[src].get("beadStatus") == "closed"
                items = [a for a in catalog.artifacts(g).values() if src in a["owners"]]
                reason = "Session closed"
                source, gate = g, "session"
            else:
                raise ValueError("Disconnect workgraph handoffs before removing their source.")
            selected = f.get("targets")
            choices = {a["target"]: a for a in items}
            if selected is not None and (not isinstance(selected, list) or any(t not in choices for t in selected)):
                raise ValueError("A selected handoff artifact is missing. Edit its link first.")
            refs = [dict(choices[t], sourceGraph=src.removeprefix(PREFIX) if src in children else g["id"],
                         sourceTitle=label) for t in (choices if selected is None else selected)]
            info = dict(ready=ready, label=label, reason=reason, destination=target["title"],
                        board=g["id"], count=len(refs))
            g["_flowStates"].append(info)
            incoming = dict(info, items=refs)
            if gate == "milestone":
                incoming["pendingTitles"] = [tasks[b]["title"] for b in required if tasks[b].get("beadStatus") != "closed"]
            receiver["_incoming"].setdefault(target["id"], []).append(incoming)
            prerequisites = [members[src]] if gate == "session" else [tasks[b] for b in required]
            conditions.append((info, incoming, source, prerequisites))
        check_cycle(g)
    # An approval or already-closed milestone cannot bypass a newly reopened
    # prerequisite. Conditions only ever change from ready to blocked here.
    changed = True
    while changed:
        changed = False
        for info, incoming, source, prerequisites in conditions:
            if info["ready"] and any(blocked(source, m) for m in prerequisites):
                info["ready"] = incoming["ready"] = False
                changed = True
    for g in graphs:
        if any(blocked(g, m) for m in g["members"]):
            g["_approved"] = False
