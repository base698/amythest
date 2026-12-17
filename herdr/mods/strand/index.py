"""Local projections of Codex and Claude Code history for the Herdr Strand."""
import collections
import html
import json
import os
from pathlib import Path
import re
import sqlite3
import sys
from urllib.parse import unquote

UUID = re.compile(r"[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}", re.I)
PR = re.compile(r"https://(?:github\.com/[\w.-]+/[\w.-]+/pull/|gitlab\.com/(?:[\w.-]+/)+-/merge_requests/)[0-9]+\b", re.I)
MEDIA = "png jpg jpeg gif webp svg mov mp4 webm m4v wav mp3 m4a".split()
DOCS = "md pdf txt csv pptx xlsx docx".split()
SIM = "npz npy mcap bag glb gltf stl usd usdz mjb".split()
EXT = "|".join(MEDIA + DOCS + SIM + ["html?", "ipynb"])
# Accept Markdown destinations (including spaces), quoted paths and bare filenames.
LINK = re.compile(r"\]\(<?([^\n<>]+?)>?(?:\s+\"[^\"]*\")?\)|`([^`\n]+)`|((?:file://)?[\w~./%+-]+\.(?:" + EXT + r"))\b", re.I)
SIM_PATH = re.compile(r"(?:^|[/_.-])(?:sim(?:ulation)?s?|gait|replay|mujoco|physics|rollouts?)(?:$|[/_.-])", re.I)
MAX_SESSIONS = 500
MAX_ARTIFACTS = 3000


def clean(value, limit=135):
    return " ".join((value or "").split())[:limit]


def inside(path, root):
    return path == root or root in path.parents


def obj(value):
    try:
        result = json.loads(value)
        return result if isinstance(result, dict) else {}
    except (ValueError, TypeError, UnicodeError):
        return {}


def records(path, keys):
    """Skip tool output, large attachments and unfinished lines in live logs."""
    try:
        with path.open("rb") as f:
            for line in f:
                if len(line) > 1_000_000 or not any(key in line[:1024] for key in keys):
                    continue
                yield obj(line)
    except OSError:
        return


def artifact(target, cwd, roots):
    if not target or len(target) > 2048:
        return None
    if PR.fullmatch(target):
        repo = target.split("/")[4]
        return dict(target=target, title=repo + " #" + target.rsplit("/", 1)[1], kind="pr")
    path = unquote(target.removeprefix("file://").split("#")[0].split("?")[0])
    path = re.sub(r":\d+(?::\d+)?$", "", path)
    if "://" in path or any(ord(c) < 32 for c in path):
        return None
    try:
        file = (cwd / Path(path).expanduser()).resolve()
        # A linked path is only evidence within this space. Do not follow links
        # to another project or treat the entire home directory as a workspace.
        if not any(inside(file, r) for r in roots) or not file.is_file():
            return None
        suffix = file.suffix[1:].lower()
        title = file.name
        if suffix in ("htm", "html"):
            kind = "review"
            with file.open("rb") as f:
                head = f.read(16384).decode("utf8", "replace")
            match = re.search(r"<title[^>]*>(.*?)</title>", head, re.I | re.S)
            if match:
                title = clean(html.unescape(match[1])) or title
        elif suffix in SIM:
            kind = "sim"
        elif suffix in MEDIA:
            kind = "media"
        elif suffix in DOCS + ["ipynb"]:
            kind = "doc"
            if suffix == "md" and file.stem.lower() == "readme":
                with file.open("rb") as f:
                    heading = re.search(r"^#\s+(.+)$", f.read(4096).decode("utf8", "replace"), re.M)
                title = clean(heading[1]) if heading else file.parent.name
        else:
            return None
        return dict(target=str(file), title=title, kind=kind, sim=kind != "doc" and bool(SIM_PATH.search(str(file))),
                    modified=file.stat().st_mtime_ns // 1_000_000)
    except (OSError, ValueError, RuntimeError):
        return None


def codex_sessions(base, matches, warnings):
    db = base / "state_5.sqlite"
    if not db.is_file():
        return
    try:
        con = sqlite3.connect(db.as_uri() + "?mode=ro", uri=True, timeout=1)
        con.row_factory = sqlite3.Row
        try:
            columns = {r[1] for r in con.execute("pragma table_info(threads)")}
            wanted = "id name title cwd rollout_path source git_branch updated_at agent_path agent_nickname attached_thread_parent_id archived".split()
            fields = ", ".join(k if k in columns else "NULL AS " + k for k in wanted)
            parents = {}
            if con.execute("select 1 from sqlite_master where name='thread_spawn_edges'").fetchone():
                parents.update(con.execute("select child_thread_id, parent_thread_id from thread_spawn_edges"))
            for row in con.execute(f"select {fields} from threads order by updated_at desc"):
                if row["archived"] or not UUID.fullmatch(row["id"]) or not row["cwd"]:
                    continue
                cwd = Path(row["cwd"])
                if not matches(cwd):
                    continue
                log = Path(row["rollout_path"] or "").resolve()
                if not inside(log, base.resolve()) or not log.is_file():
                    continue
                source = obj(row["source"])
                spawn = (source.get("subagent") or {}).get("thread_spawn", {}) if isinstance(source.get("subagent"), dict) else {}
                parent = parents.get(row["id"]) or spawn.get("parent_thread_id") or row["attached_thread_parent_id"]
                task = (row["agent_path"] or "").split("/")[-1].replace("_", " ")
                title = clean(row["name"] or task or row["title"] or row["agent_nickname"])
                if not title and not parent:
                    continue
                yield dict(id="codex:" + row["id"], title=title or "Codex helper", provider="Codex",
                           cwd=str(cwd), branch=row["git_branch"] or "", time=(row["updated_at"] or 0) * 1000,
                           parent="codex:" + parent if parent else None, helper=bool(spawn or row["agent_path"]),
                           log=log, nickname=row["agent_nickname"])
        finally:
            con.close()
    except (sqlite3.Error, OSError) as error:
        warnings.append("Could not read Codex history. " + str(error))


def claude_sessions(base, roots, matches):
    # Claude encodes project directories lossily. Verify the original cwd
    # from a record before accepting a directory with a matching name.
    prefixes = [re.sub(r"[^a-zA-Z0-9]", "-", str(r)) for r in roots]
    for project in base.glob("*"):
        if not any(project.name == p or project.name.startswith(p + "-") and matches(r / "subdir")
                   for p, r in zip(prefixes, roots)):
            continue
        for log in project.glob("*.jsonl"):
            if not UUID.fullmatch(log.stem) or log.is_symlink():
                continue
            first = next((r for r in records(log, [b'"cwd"']) if r.get("cwd")), None)
            if not first or not matches(Path(first["cwd"])):
                continue
            node = dict(id="claude:" + log.stem, provider="Claude", title="", cwd=first["cwd"],
                        time=int(log.stat().st_mtime * 1000), branch=first.get("gitBranch", ""), log=log)
            yield node
            for child in log.with_suffix("").glob("subagents/agent-*.jsonl"):
                if child.is_symlink():
                    continue
                try:
                    meta = obj(child.with_suffix(".meta.json").read_bytes())
                except OSError:
                    meta = {}
                yield dict(node, id=node["id"] + "/" + child.stem, parent=node["id"], helper=True,
                           log=child, time=int(child.stat().st_mtime * 1000),
                           title=clean(meta.get("description") or meta.get("agentType") or "Claude helper"))


def messages(node):
    """Yield visible assistant text or explicit output records, never tool bodies."""
    if node["provider"] == "Codex":
        for row in records(node["log"], [b'"assistant"', b'"patch_apply_end"']):
            msg = row.get("payload") or {}
            if msg.get("role") == "assistant" and msg.get("type") == "message" and msg.get("phase") != "commentary":
                for block in msg.get("content", []):
                    if block.get("type") == "output_text":
                        yield "text", block["text"]
            if msg.get("type") == "patch_apply_end" and msg.get("success"):
                for path in msg.get("changes") or {}:
                    yield "file", path
        return
    keys = [b'"assistant"', b'"ai-title"', b'"custom-title"', b'"pr-link"', b'"user"']
    custom = fallback = ""
    for row in records(node["log"], keys):
        kind = row.get("type")
        msg = row.get("message") or {}
        if kind == "assistant":
            for b in msg.get("content", []):
                if isinstance(b, dict) and b.get("type") == "text":
                    yield "text", b["text"]
        elif kind == "pr-link":
            yield "file", row.get("prUrl")
        elif kind == "user" and not fallback and not row.get("isMeta") and isinstance(msg.get("content"), str):
            fallback = clean(msg["content"])
        elif kind == "ai-title" and not node.get("helper"):
            node["title"] = clean(row.get("aiTitle"))
        elif kind == "custom-title":
            custom = clean(row.get("customTitle"))
    node["title"] = custom or node["title"] or fallback or "Claude session"


def references(text):
    yield from PR.findall(text)
    for match in LINK.finditer(text):
        value = next(v for v in match.groups() if v)
        if re.search(r"\.(?:" + EXT + r")(?:[?#:].*)?$", value, re.I):
            yield value


def index(request):
    home = Path.home()
    root = Path(request["root"] or home).resolve()
    roots = {root} | {Path(p).resolve() for p in request.get("folders", []) if p and Path(p).is_absolute()}
    # Shared launch folders include unrelated projects. Only match them exactly.
    broad = {home, Path("/"), home / "workspaces", home / "Documents", home / "Desktop"}
    projects = roots - broad

    def matches(path):
        return path in roots or any(inside(path, r) for r in projects)

    warnings = []
    codex = Path(os.getenv("CODEX_HOME", home / ".codex")).resolve()
    claude = Path(os.getenv("CLAUDE_CONFIG_DIR", home / ".claude"))
    sessions = list(codex_sessions(codex, matches, warnings))
    sessions.extend(claude_sessions(claude / "projects", sorted(roots), matches))
    if request.get("lookup"):
        # Exact provider record, before truncating the history or scanning
        # messages for artifacts. A stale terminal alone is never resumable.
        node = next((n for n in sessions if n["id"] == request["lookup"]), None)
        return {"found": bool(node and not node.get("helper") and Path(node["cwd"]).resolve() == root)}
    sessions.sort(key=lambda s: -s["time"])
    if request.get("read"):
        node = next((n for n in sessions if n["id"] == request["read"]), None)
        if not node:
            return {"text": "This session is no longer available."}
        parts = collections.deque((v for kind, v in messages(node) if kind == "text"), maxlen=100)
        return {"text": "\n\n".join(parts)[-80000:] or "No saved assistant messages."}
    if "only" in request:
        ids = set(request["only"])
        sessions = [m for m in sessions if m["id"] in ids]
    elif len(sessions) > MAX_SESSIONS:
        warnings.append(f"Showing the latest {MAX_SESSIONS} sessions.")
        sessions = sessions[:MAX_SESSIONS]
    items = {}
    for node in sessions:
        cwd = Path(node["cwd"])
        seen = set()
        for kind, value in messages(node):
            for target in ([value] if kind == "file" else references(value)):
                if not target or target in seen:
                    continue
                seen.add(target)
                out = artifact(target, cwd, projects)
                if out:
                    item = items.setdefault(out["target"], dict(out, owners=[], time=node["time"]))
                    if node["id"] not in item["owners"]:
                        item["owners"].append(node["id"])
        node.pop("log")
        node["missing"] = not cwd.is_dir()
    if "only" in request:
        return dict(sessions=sessions, artifacts=list(items.values()), warnings=warnings)
    if len(items) > MAX_ARTIFACTS:
        warnings.append(f"Showing the first {MAX_ARTIFACTS} artifacts.")
    return dict(sessions=sessions, artifacts=list(items.values())[:MAX_ARTIFACTS], warnings=warnings)


if __name__ == "__main__":
    print(json.dumps(index(json.loads(sys.argv[1])), ensure_ascii=False, separators=(",", ":")))
