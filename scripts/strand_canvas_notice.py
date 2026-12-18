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


def target(tid, event, terminal, parents, sessions):
    # Desktop apps can inherit stale HC_TERMINAL_ID. Require an actual parent
    # process and the collector's live identity, never cwd or tab title alone.
    if (not event.get("session_id") or event.get("hook_event_name") != "UserPromptSubmit"
            or terminal.get("address") != tid or terminal.get("state") != "live"
            or terminal.get("foreground", {}).get("pid") not in parents):
        return
    agent = {"claude-code": "claude", "codex": "codex"}.get(terminal["status"]["app"])
    if not agent:
        return
    label = terminal.get("labels", {}).get("workgraph.bead")
    hc_id = "hc:%s@%s" % (tid, terminal["created_ms"])
    matches = []
    for session in sessions:
        pane = session["Pane"]
        if (pane["ID"] != tid or pane["Agent"] != agent or pane["Status"] == "gone"
                or pane["Provider"] not in {event["session_id"], hc_id}):
            continue
        if label and label == pane.get("Bead") and pane.get("Project"):
            matches.append((pane["Project"], label, ""))
        elif not label and not pane.get("Bead"):
            binding = session.get("Binding") or {}
            if binding.get("card_id") and binding.get("session_id") == session.get("ID"):
                matches.append(("", "", binding["card_id"]))
    if len(matches) == 1:
        return matches[0]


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
    tid = os.getenv("HC_TERMINAL_ID", "")
    if not re.fullmatch(r"t[a-z0-9]+", tid):
        return
    event = json.load(sys.stdin)
    term = read_json(HC, "get", tid, "--json")
    sessions = json.loads((STATE / "hub.json").read_text())["Sessions"].values()
    ref = target(tid, event, term, ancestors(), sessions)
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
