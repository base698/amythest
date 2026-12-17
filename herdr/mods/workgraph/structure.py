"""Containment is independent of Beads scheduling. A controller need not be a task."""
import re


def eligible(m):
    return bool(m and m.get("provider") != "Test" and not m.get("queued") and not m.get("helper"))


def same(a, b):
    if not a or not b:
        return False
    if a["id"] == b["id"]:
        return True
    return (a["id"].startswith("hc:") or b["id"].startswith("hc:")) and bool(
        a.get("terminalKey") and a["terminalKey"] == b.get("terminalKey"))


def identity(m):
    if not eligible(m):
        raise ValueError("Choose a running or saved main session as controller.")
    return {k: m[k] for k in ("id", "title", "cwd", "provider", "time", "terminalKey", "bead", "review") if k in m}


def controller(g):
    root = g.get("controller")
    if not root:
        return None
    return next((m for m in g["members"] if same(root, m) or
                 (root.get("bead") and root["bead"] == m.get("bead"))), root)


def validate(graphs, g, remove=False):
    if remove:
        if any(child.get("parentId") == g["id"] for child in graphs):
            raise ValueError("Move the nested workgraphs out before removing this graph.")
        return
    all_graphs = {n["id"]: n for n in graphs}
    seen = {g["id"]}
    parent = g.get("parentId")
    while parent:
        if parent in seen:
            raise ValueError("Nesting these workgraphs would create a cycle.")
        seen.add(parent)
        ancestor = all_graphs.get(parent)
        if not ancestor or ancestor["space"] != g["space"]:
            raise ValueError("Choose a parent workgraph in the same space.")
        parent = ancestor.get("parentId")
    root = controller(g)
    if not root:
        root = next((m for m in g["members"] if eligible(m)), None)
    if root:
        g["controller"] = identity(root)
        if root not in g["members"]:
            g["controller"].pop("bead", None)
    for m in g["members"] + ([root] if root else []):
        path = m.get("review")
        if path and (not re.search(r"\.html?$", path, re.I) or not any(
                a["owner"] == m["id"] and a["target"] == path for a in g["files"] + g.get("outputs", []))):
            raise ValueError("Attach the HTML review to its session before selecting it.")


def set_controller(g, m):
    prior = controller(g)
    if prior and same(prior, m):
        return
    history = list(g.get("priorControllers", []))
    if prior and prior not in g["members"] and any(a["owner"] == prior["id"] for a in g["files"]):
        # Preserve provenance without adding a task to a manual checklist.
        history.append(identity(prior))
    restored = next((old for old in history if same(old, m)), None)
    if restored and restored.get("review") and not m.get("review"):
        m["review"] = restored["review"]
    g["priorControllers"] = [old for old in history if not same(old, m)]
    g["controller"] = identity(m)
