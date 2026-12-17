"""Rebuildable, local full-text search and artifact provenance."""
import contextlib
from html.parser import HTMLParser
import json
import os
from pathlib import Path
import re
import sqlite3

from index import index, PR
import vault

LIMIT = 4 * 1024 * 1024
TEXT = set("txt md markdown rst csv tsv log json jsonl yaml yml toml xml py js ts css c cpp h rs go sh tex".split())


class VisibleText(HTMLParser):
    def __init__(self):
        super().__init__()
        self.hidden = 0
        self.parts = []

    def handle_starttag(self, tag, attrs):
        if tag in ("script", "style", "template", "noscript"):
            self.hidden += 1

    def handle_endtag(self, tag):
        if tag in ("script", "style", "template", "noscript"):
            self.hidden = max(0, self.hidden - 1)

    def handle_data(self, data):
        if not self.hidden:
            self.parts.append(data)


def fingerprint(target):
    if PR.fullmatch(target):
        return "url"
    try:
        path = Path(target)
        if path.is_absolute() and path.resolve() == path and path.is_file():
            st = path.stat()
            return f"{st.st_ino}:{st.st_mtime_ns}:{st.st_size}"
    except (RuntimeError, ValueError, OSError):
        pass
    return "missing"


def body(target):
    path = Path(target)
    ext = path.suffix.lower().lstrip(".")
    if ext not in TEXT | {"html", "htm"}:
        return ""
    try:
        with open(path, "rb", opener=lambda p, f: os.open(p, f | os.O_NOFOLLOW | os.O_NONBLOCK)) as f:
            raw = f.read(LIMIT)
        if b"\0" in raw[:4096]:
            return ""
        text = raw.decode("utf-8", "replace")
        if ext in ("html", "htm"):
            parser = VisibleText()
            parser.feed(text)
            parser.close()
            text = " ".join(parser.parts)
        return " ".join(text.split())
    except (OSError, ValueError, AssertionError):
        return ""


def collect(graph, history=None):
    """Store durable paths and owners. Never put document text in Dolt."""
    ids = {m["id"] for m in graph["members"]}
    if history is None:
        history = index({"root": graph["root"], "folders": [m.get("cwd") for m in graph["members"]],
                         "only": list(ids)}) if ids and not graph.get("machine") else {"artifacts": [], "sessions": [], "warnings": []}
    outputs = {(a["owner"], a["target"]): a for a in graph.get("outputs", []) if a["owner"] in ids}
    for a in history["artifacts"]:
        for owner in ids.intersection(a["owners"]):
            existing = outputs.get((owner, a["target"]), {})
            refs = {k:existing[k] for k in ("oid","size") if k in existing}
            outputs[owner, a["target"]] = dict({k: a[k] for k in ("target", "title", "kind", "sim") if k in a}, owner=owner, **refs)
    order = {m["id"]: i for i, m in enumerate(graph["members"])}
    graph["outputs"] = sorted(outputs.values(), key=lambda a: (order[a["owner"]], a["target"]))
    graph["count"] = len({a["target"] for a in graph["outputs"] + graph["files"]})
    return history


def artifacts(graph):
    found = {}
    for a in graph.get("outputs", []) + graph["files"]:
        item = found.setdefault(a["target"], dict(target=a["target"], kind=a["kind"], title=a["title"], owners=[]))
        if a.get("sim"):
            item["sim"] = True
        if a["owner"] not in item["owners"]:
            item["owners"].append(a["owner"])
    return found


@contextlib.contextmanager
def connection(root):
    with contextlib.closing(sqlite3.connect(root / "index.sqlite3", timeout=15)) as db:
        db.executescript("""
            CREATE TABLE IF NOT EXISTS documents (
                id INTEGER PRIMARY KEY, graph TEXT, target TEXT, stamp TEXT, meta TEXT,
                UNIQUE(graph,target));
            CREATE VIRTUAL TABLE IF NOT EXISTS words USING fts5(description, body, prefix='2 3');
        """)
        with db:
            yield db


def sync(root, graph, remove=False, force=False):
    names = {m["id"]: m["title"] + " " + m.get("provider", "") for m in graph["members"]}
    for m in graph.get("priorControllers", []) + ([graph["controller"]] if graph.get("controller") else []):
        names.setdefault(m["id"], m["title"] + " " + m.get("provider", ""))
    with connection(root) as db:
        rows = {t: (i, s, m) for i, t, s, m in db.execute(
            "SELECT id,target,stamp,meta FROM documents WHERE graph=?", (graph["id"],))}
        for target, item in ({} if remove else artifacts(graph)).items():
            old = rows.pop(target, None)
            source = target
            remote = graph.get("machine")
            if not remote and not PR.fullmatch(target):
                source = vault.capture(root, target) or target
            stamp = "remote" if remote else fingerprint(source)
            data = json.dumps([item, [names[o] for o in item["owners"]]], ensure_ascii=False)
            if not force and old and old[1:] == (stamp, data):
                continue
            if old:
                db.execute("DELETE FROM words WHERE rowid=?", (old[0],))
                db.execute("DELETE FROM documents WHERE id=?", (old[0],))
            key = db.execute("INSERT INTO documents(graph,target,stamp,meta) VALUES(?,?,?,?)",
                             (graph["id"], target, stamp, data)).lastrowid
            text = "" if stamp in ("remote", "missing", "url") else body(source)
            db.execute("INSERT INTO words(rowid,description,body) VALUES(?,?,?)", (key, data, text))
        for key, _, _ in rows.values():
            db.execute("DELETE FROM words WHERE rowid=?", (key,))
            db.execute("DELETE FROM documents WHERE id=?", (key,))


def search(root, graph, query):
    terms = list(dict.fromkeys(query.lower().split()))
    kinds = {s[3:] for s in terms if s in ("is:pr", "is:sim", "is:review", "is:media", "is:doc")}
    terms = [w for w in terms if w[3:] not in kinds or not w.startswith("is:")]
    with connection(root) as db:
        rows = {i: (t, json.loads(m)) for i, t, m in db.execute(
            "SELECT id,target,meta FROM documents WHERE graph=?", (graph,))}
        matches = {i: [] for i in rows}
        snippets = {}
        for word in terms:
            if not re.search(r"\w", word):
                continue
            # Treat the query as literal text, including FTS operators.
            expr = 'body : "' + word.replace('"', '""') + '"*'
            for key, snippet in db.execute("""SELECT words.rowid,snippet(words,1,'[',']','…',14)
                    FROM words JOIN documents ON documents.id=words.rowid
                    WHERE documents.graph=? AND words MATCH ?""", (graph, expr)):
                matches[key].append(word)
                snippets.setdefault(key, snippet[:240])
        results = []
        for i, (target, (a, names)) in rows.items():
            if kinds and a["kind"] not in kinds and not ("sim" in kinds and a.get("sim")):
                continue
            meta = " ".join([target, a["title"], a["kind"], *a["owners"], *names]).lower()
            full = all(t in meta or t in matches[i] for t in terms)
            if full or matches[i]:
                results.append(dict(a, words=matches[i], snippet=snippets.get(i, ""), full=full))
        return results


def inputs(graph, member):
    """One-hop imports only. A delivered manifest pins the set of references."""
    if "delivered" in member:
        return member["delivered"]
    found = {}
    items = artifacts(graph)
    for start, end, selected in graph["links"]:
        if end != member["id"]:
            continue
        targets = selected if selected is not None else [t for t, a in items.items() if start in a["owners"]]
        for target in targets:
            item = items.get(target)
            if not item or start not in item["owners"]:
                raise ValueError("An input was detached. Edit dependencies before starting.")
            ref = found.setdefault(target, {**item, "owners": []})
            if start not in ref["owners"]:
                ref["owners"].append(start)
    for handoff in graph.get("_incoming", {}).get(member["id"], []):
        if not handoff["ready"]:
            continue
        for item in handoff["items"]:
            ref = found.setdefault(item["target"], dict(item, owners=[]))
            ref["owners"] = list(dict.fromkeys(ref["owners"] + item["owners"]))
            ref.setdefault("sources", []).append(handoff["label"])
    return list(found.values())
