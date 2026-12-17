"""Read one exact workspace pairing with amy, without its private draft."""
import json
import re
import subprocess

# Show amy's own explanation only when it is one of these fixed messages.
KNOWN = {
    "Strand is local. Choose amythest in strand.viewer to read the workspace picker.",
    "The workspace picker is not enabled on this server.",
    "The workspace picker is not available to this sign-in or workspace.",
}
FAILED = "Cannot read the workspace picker. Check amy workspace strand and your connection."


def name(value):
    if not isinstance(value, str) or not value:
        raise ValueError(FAILED)
    return value


def identity(value):
    return {"machine": name(value["machine"]), "id": name(value["id"])}


def only(rows):
    if len(rows) != 1:
        raise ValueError(FAILED)
    return rows[0]


def selection(data, view):
    current = view.get("current")
    if not current:
        return {"state": "none"}
    graph, bead = current["graph"], current["bead"]
    row = only([g for g in view["graphs"] if g["graph"] == graph])
    project = only([p for p in data["projects"] if p["project_id"] == graph["project_id"]])
    if bead["project_id"] != graph["project_id"]:
        raise ValueError(FAILED)
    result = {"project": name(project["alias"]), "projectId": name(graph["project_id"]),
              "graph": name(graph["bead"]), "title": row["title"] or graph["bead"],
              "bead": {"id": name(bead["bead"]), "title": ""},
              "pinned": row["pinned"] is True, "launch": row["launch"] is True}
    if row["stale"]:
        return {**result, "state": "moved", "draft": False}
    if not row["available"] or not row["paired"]:
        raise ValueError(FAILED)
    found = only([b for b in current["beads"] if b["ref"] == bead])
    result["bead"]["title"] = found["title"] or bead["bead"]
    return {**result, "state": "selected", "draft": bool(current["draft"])}


def view(data, want=None):
    """Copy named display fields. Draft text must never reach the panel."""
    base = name(data["base"])
    if not re.fullmatch(r"https?://\S+", base):
        raise ValueError(FAILED)
    spaces = [{**identity(d["space"]), "online": d["online"] is True} for d in data["spaces"]]
    result, shown = {"base": base, "spaces": spaces}, data.get("view")
    if want is None:
        # The last workspace used on the web may not be this one. Mark it in
        # the list, but don't present its pairing.
        return {**result, "last": identity(shown["space"]) if shown else None}
    if not shown or identity(shown["space"]) != want:
        raise ValueError(FAILED)
    here = only([s for s in spaces if {"machine": s["machine"], "id": s["id"]} == want])
    return {**result, "space": here, "pairing": selection(data, shown)}


def read(binary, want=None):
    args = [binary, "workspace", "strand", "-json"]
    if want is not None:
        want = identity(want)
        args += ["-machine", want["machine"], "-space", want["id"]]
    try:
        # An older amy opens its dashboard here. Without a terminal it exits.
        result = subprocess.run(args, stdin=subprocess.DEVNULL, text=True, capture_output=True,
                                timeout=16, start_new_session=True)
    except (OSError, subprocess.SubprocessError):
        raise ValueError(FAILED) from None
    if result.returncode:
        message = result.stderr.strip()
        raise ValueError(message if message in KNOWN else FAILED)
    try:
        return view(json.loads(result.stdout), want)
    except (ValueError, KeyError, TypeError, AttributeError):
        raise ValueError(FAILED) from None
