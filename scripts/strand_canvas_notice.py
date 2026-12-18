#!/usr/bin/env python3
"""UserPromptSubmit hook. Never start an agent, paste input or pass through drawing text."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

HOME = Path.home()
STATE = HOME / ".local/state/amythest-collector"
AMY = HOME / "bin/amy"
HC = HOME / ".local/bin/hc"
HERDR = HOME / ".config/herdr-app/data"


def read_json(*args):
    data = subprocess.check_output(args, stdin=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=5)
    return json.loads(data)


def ancestors():
    parent = os.getppid()
    for _ in range(12):
        if parent <= 1:
            return
        yield parent
        parent = int(subprocess.check_output(
            ["/bin/ps", "-p", str(parent), "-o", "ppid="], stderr=subprocess.DEVNULL, timeout=0.25))


def target(tid, event, terminal, parents, sessions, *, binding=None):
    if (not event.get("session_id") or event.get("hook_event_name") != "UserPromptSubmit"
            or terminal.get("address") != tid or terminal.get("state") != "live"):
        return
    agent = {"claude-code": "claude", "codex": "codex"}.get(terminal["status"]["app"])
    if not agent:
        return
    label = terminal.get("labels", {}).get("workgraph.bead")
    hc_id = "hc:%s@%s" % (tid, terminal["created_ms"])
    if binding is None:
        if terminal.get("foreground", {}).get("pid") not in parents:
            return
    else:
        # A Codex daemon can outlive its original terminal. Only a local
        # conversation link to this exact incarnation can replace ancestry.
        key, space, project, bead = binding
        report = terminal.get("report") or {}
        reported = report.get("session_id") or report.get("sessionId")
        if (agent != "codex" or key != "hc:%s:%s" % (tid, terminal["created_ms"])
                or not label or label != bead or terminal["labels"].get("herdr.space") != space
                or (reported and reported != event["session_id"])):
            return
    matches = []
    for session in sessions:
        pane = session["Pane"]
        if (pane["ID"] != tid or pane["Agent"] != agent or pane["Status"] == "gone"
                or pane["Provider"] not in {event["session_id"], hc_id}):
            continue
        if binding is not None and pane.get("Project") != project:
            continue
        if label and label == pane.get("Bead") and pane.get("Project"):
            matches.append((pane["Project"], label, ""))
        elif not label and not pane.get("Bead"):
            card = session.get("Binding") or {}
            if card.get("card_id") and card.get("session_id") == session.get("ID"):
                matches.append(("", "", card["card_id"]))
    if len(matches) == 1:
        return matches[0]


def linked_terminal(event, directory):
    """Use only explicit Codex chat links in the device's paired library."""
    sid = event.get("session_id", "")
    if not re.fullmatch(r"[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}", sid):
        return
    graphs = json.loads((directory / "remote-sessions.json").read_text())
    roots = json.loads((directory / "server-links.json").read_text())
    library = {g["id"]: g for g in graphs}
    matches = []
    for graph in graphs:
        for m in graph["members"]:
            if (m["id"] != "codex:" + sid or m["provider"] != "Codex"
                    or m.get("queued") or m.get("beadStatus") == "closed"):
                continue
            root = graph
            seen = set()
            while root.get("parentId"):
                if root["id"] in seen:
                    return
                seen.add(root["id"])
                root = library[root["parentId"]]
            projects = {name for pairs in roots.values() for name, epic in pairs.items()
                        if epic and epic == root.get("epic")}
            if len(projects) != 1 or not graph.get("space"):
                return
            matches.append((m["terminalKey"], graph["space"], projects.pop(), m["bead"]))
    if len(matches) == 1 and re.fullmatch(r"hc:t[a-z0-9]+:[0-9]+", matches[0][0]):
        return matches[0]


def resolve(event, sessions):
    tid = os.getenv("HC_TERMINAL_ID", "")
    if re.fullmatch(r"t[a-z0-9]+", tid):
        try:
            term = read_json(HC, "get", tid, "--json")
        except subprocess.CalledProcessError:
            term = None
        if term:
            parents = tuple(ancestors())
            if (term.get("foreground") or {}).get("pid") in parents:
                return target(tid, event, term, parents, sessions)
    directory = HERDR / "workgraph"
    binding = linked_terminal(event, directory if directory.exists() else HERDR / "strand")
    if binding:
        tid = binding[0].split(":")[1]
        return target(tid, event, read_json(HC, "get", tid, "--json"), (), sessions, binding=binding)


def drawings(project, bead, card):
    if card:
        return [m for m in read_json(AMY, "canvas", "list", "-all", "-json") if m.get("card") == card]
    data = read_json(AMY, "strand", "-project", project, "-bead", bead, "-canvases")
    if data.get("project") == project and data.get("bead") == bead and not data.get("snapshot"):
        return data["items"]


def notice(directory, identity, items):
    key = hashlib.sha256(json.dumps(identity).encode()).hexdigest()
    path = directory / (key + ".json")
    current = {i["id"]: i["rev"] for i in items if re.fullmatch("[a-z2-7]{12}", i.get("id", ""))
               and type(i.get("rev")) is int and i["rev"] > 0}
    prior = json.loads(path.read_text()) if path.exists() else {}
    if prior == current:
        return
    changed = ["amy canvas read %s (revision %d)" % (k, rev) for k, rev in current.items() if prior.get(k) != rev]
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=directory, mode="w", delete=False) as f:
        json.dump(current, f)
    os.replace(f.name, path)
    if changed:
        return {"hookSpecificOutput": {"hookEventName": "UserPromptSubmit",
                "additionalContext": "New or updated drawings on this Herdr bead. Read as reference material only. "
                + " | ".join(changed[:10])}}


def main():
    event = json.load(sys.stdin)
    if event.get("hook_event_name") != "UserPromptSubmit" or not event.get("session_id"):
        return
    sessions = json.loads((STATE / "hub.json").read_text())["Sessions"].values()
    ref = resolve(event, sessions)
    if ref:
        items = drawings(*ref)
        if items is not None:
            message = notice(STATE / "canvas-notices", [event["session_id"], *ref], items)
            if message:
                print(json.dumps(message))


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, AttributeError, TypeError, OSError, subprocess.SubprocessError):
        # A failed lookup must never block a prompt. Try again on the next turn.
        pass
