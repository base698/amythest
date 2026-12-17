"""Local recording manifests. No remote, upload, Git hooks or source edits."""
from hashlib import sha256
import json
import re
from pathlib import Path
import shutil

import vault

VIDEO = {".avi", ".m4v", ".mov", ".mp4", ".webm", ".mkv"}


def pointer(root, target):
    file, sig = vault.entry(root, target)
    if file:
        return dict(oid="sha256:" + file.parent.name, size=sig[2])
    return {}


def manifest(root, graphs, graph, recursive=False):
    ids = {graph["id"]}
    if recursive:
        stack = [graph["id"]]
        while stack:
            current = stack.pop()
            for child in graphs:
                if child.get("parentId") == current and child["id"] not in ids:
                    ids.add(child["id"])
                    stack.append(child["id"])
    files = {}
    for g in graphs:
        if g["id"] not in ids or g.get("machine"):
            continue
        for a in g["files"] + g.get("outputs", []):
            target = a["target"]
            if not target.startswith("/") or Path(target).suffix.lower() not in VIDEO:
                continue
            if target not in files:
                # A later edit at the same source path must not silently
                # replace the recording selected by this Beads membership.
                ref = dict(oid=a["oid"], size=a["size"]) if "oid" in a else pointer(root, target)
                files[target] = dict(target=target, title=a["title"], graphs=[], **ref)
            if g["id"] not in files[target]["graphs"]:
                files[target]["graphs"].append(g["id"])
    return dict(graph=graph["id"], recursive=recursive, files=list(files.values()))


def check(root, data, restore=None):
    # A recovery directory is always new. Stream a verified copy per digest,
    # never link writable exports back into the vault.
    if restore:
        restore.mkdir(mode=0o700, parents=True, exist_ok=False)
    seen, size = {}, 0
    for record in data["files"]:
        oid = record.get("oid", "")
        if not re.fullmatch("sha256:[0-9a-f]{64}", oid):
            raise ValueError("Missing recording: " + record["target"])
        saved = root / "vault/objects" / oid[7:] / Path(record["target"]).name
        if not saved.is_file() or saved.resolve() != saved or saved.stat().st_size != record["size"]:
            raise ValueError("Missing or invalid recording: " + record["target"])
        if oid in seen:
            if restore:
                record["restored"] = seen[oid]
            continue
        h = sha256()
        with saved.open("rb") as f:
            for chunk in iter(lambda: f.read(1024 * 1024), b""):
                h.update(chunk)
        if "sha256:" + h.hexdigest() != oid or saved.stat().st_size != record["size"]:
            raise ValueError("Recording failed integrity check: " + record["target"])
        if restore:
            dest = restore / h.hexdigest()
            dest.mkdir(mode=0o700)
            shutil.copyfile(saved, dest / saved.name)
            record["restored"] = str((dest / saved.name).relative_to(restore))
        seen[oid] = record.get("restored")
        size += record["size"]
    if restore:
        (restore / "recordings.json").write_text(json.dumps(data, ensure_ascii=False, indent=2))
    return len(seen), size
