"""Explicit agent reviews and a portable, local session summary."""
from datetime import datetime
from hashlib import sha256
from html import escape as esc
import os
from pathlib import Path
import re
import tempfile

import catalog
import flows
from index import PR, artifact
import structure
import vault


def session(g, key=None):
    if key:
        if key == "controller":
            key = None
        else:
            match = next((m for m in g["members"] if key in (m["id"], m.get("bead"))), None)
            if match:
                return match
            if (g.get("controller") or {}).get("id") != key:
                raise ValueError("Unknown session in this graph.")
    root = structure.controller(g)
    if root:
        return root
    raise ValueError("Choose a controller or specify a session bead.")


def publish(g, m, path):
    path = Path(path).expanduser().resolve(strict=True)
    if not path.is_file() or path.suffix.lower() not in (".htm", ".html") or g.get("machine"):
        raise ValueError("Choose a local HTML review file.")
    a = artifact(str(path), path.parent, {path.parent})
    if not a or a["target"] != str(path):
        raise ValueError("Use an HTML file with a plain local path.")
    if not any(i["target"] == str(path) and i["owner"] == m["id"] for i in g["files"]):
        g["files"].append(dict(a, owner=m["id"]))
    m["review"] = str(path)


def files(g, m):
    root = structure.same(structure.controller(g), m)
    return [a for a in catalog.artifacts(g).values() if root or m["id"] in a["owners"]]


def resolve(root, target):
    if PR.fullmatch(target) or re.fullmatch(r"https://[a-zA-Z0-9.-]+/[^\s<>]*", target):
        return target
    return vault.resolve(root, target)


def overview_path(root, g, m):
    key = sha256((g["id"] + "/" + (m.get("bead") or m["id"])).encode()).hexdigest()[:24]
    return root / "reviews" / (key + ".html")


def refresh_existing(root, graphs):
    """Keep previously opened summaries current on local saves and handoffs."""
    if not (root / "reviews").is_dir():
        return
    for g in graphs:
        members = list(g["members"])
        owner = structure.controller(g)
        if owner and owner not in members:
            members.append(owner)
        for m in members:
            if overview_path(root, g, m).is_file():
                browser_page(root, g, m, graphs, summary=True)


def browser_page(root, g, m, graphs, summary=False):
    if g.get("machine"):
        raise ValueError("Session review is available for local spaces.")
    custom = m.get("review")
    if custom and not summary and re.search(r"\.html?$", custom, re.I):
        if any(a["target"] == custom and m["id"] in a["owners"] for a in files(g, m)):
            if vault.capture(root, custom):
                return Path(vault.resolve(root, custom))
    directory = root / "reviews"
    directory.mkdir(mode=0o700, exist_ok=True)
    dest = overview_path(root, g, m)
    body = render(root, g, m, graphs)
    with tempfile.NamedTemporaryFile(mode="w", encoding="utf8", dir=directory, delete=False) as tmp:
        tmp.write(body)
    os.replace(tmp.name, dest)
    return dest


def render(root, g, m, graphs):
    main = structure.same(structure.controller(g), m)
    outputs = [a for a in files(g, m) if a["target"] != str(overview_path(root, g, m))]
    task = {n["id"]: n for n in g["members"]}
    names = {k: n["title"] for k, n in task.items()}
    names.update({n["id"]: n["title"] for n in g.get("priorControllers", [])})
    names[m["id"]] = m["title"]
    done = sum(n["beadStatus"] == "closed" for n in task.values())
    checklist = []
    for n in task.values():
        waiting = sum(b == n["id"] and task[a]["beadStatus"] != "closed" for a, b, _ in g["links"])
        waiting += len(flows.blocked(g, n))
        state = "Done" if n["beadStatus"] == "closed" else "Waiting" if waiting else "Queued" if n.get("queued") else n["beadStatus"].replace("_", " ").capitalize()
        focus = "active" if m["id"] == n["id"] else ""
        mark = "✓" if state == "Done" else "○"
        checklist.append(f'<li class="{focus}" data-state="{state}"><b>{mark}</b><span>{esc(n["title"])}</span><small>{state}</small></li>')
    for child in graphs:
        if child.get("parentId") == g["id"]:
            total = len(child["members"])
            closed = sum(n["beadStatus"] == "closed" for n in child["members"])
            checklist.append(f'<li><b>↳</b><span>{esc(child["name"])}</span><small>{closed} / {total}</small></li>')

    def row(a):
        target = a["target"]
        resolved = resolve(root, target)
        url = resolved if resolved and resolved.startswith("https://") else Path(resolved).as_uri() if resolved else None
        state = "Unavailable" if not url else "Saved copy" if resolved != target else "Open ↗"
        label = {"review": "HTML", "doc": "File", "sim": "Sim", "media": "Media", "pr": "PR"}.get(a["kind"], "File")
        path = "/".join(target.split("/")[-3:])
        authors = a.get("sourceTitle") or ", ".join(names.get(i, i) for i in a.get("owners", []))
        body = (f'<em>{label}</em><span><strong>{esc(a["title"])}</strong><small>{esc(path)}</small>'
                f'<small>{esc(authors)}</small></span><b>{state}</b>')
        if url:
            return f'<a href="{esc(url)}" rel="noreferrer" title="{esc(target)}">{body}</a>'
        return f'<div class="gone">{body}</div>'

    primary = [a for a in outputs if m["id"] in a["owners"]]
    others = [a for a in outputs if m["id"] not in a["owners"]]
    published = [a for a in outputs if a["target"] in g.get("published", [])]
    if published:
        primary = [a for a in primary if a not in published]
        others = [a for a in others if a not in published]
    def group(title, items, required=False):
        if not items and not required:
            return ""
        items = sorted(items, key=lambda a: (a["target"] != m.get("review"), a["kind"] != "review", a["title"].lower()))
        rows = "".join(map(row, items)) or "<p>No outputs have been recorded yet.</p>"
        return f'<section><h2>{title} <small>{len(items)}</small></h2><div class="files">{rows}</div></section>'

    received = [dict(a, target=a.get("originalTarget", a["target"])) for a in m.get("delivered", [])]
    incoming = g.get("_incoming", {}).get(m["id"], [])
    if not received and incoming:
        received = catalog.inputs(g, m)
    states = incoming
    if main:
        states = list(g.get("_flowStates", [])) + [f for rows in g.get("_incoming", {}).values()
            for f in rows if f["board"] != g["id"]]
        received = list({a["target"]: a for a in received + [
            a for rows in g.get("_incoming", {}).values() for f in rows if f["ready"]
            for a in f["items"]]}.values())
    handoffs = "".join(f'<p><strong>{"Ready" if f["ready"] else "Waiting"}</strong> · {esc(f["label"])} → {esc(f["destination"])}<br><small>{esc(f["reason"])} · {f["count"]} artifacts</small></p>' for f in states)
    following = [names[b] for a, b, _ in g["links"] if a == m["id"]]
    downstream = f'<p>Hands off to {esc(", ".join(following))}</p>' if following else ""
    state = m.get("beadStatus", "").replace("_", " ").capitalize()
    role = "Controlling session" if main else "Session"
    stamp = datetime.now().astimezone().strftime("%b %d, %Y · %H:%M %Z")
    return f'''<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; base-uri 'none'; form-action 'none'">
<title>{esc(m["title"])} · {esc(g["name"])}</title>
<style>{STYLE}</style>
<header><strong>Workgraph</strong> <span>{esc(g["name"])}</span><time>{stamp}</time></header>
<main><aside><h2>Progress</h2><progress max="{max(len(task), 1)}" value="{done}"></progress>
<p>{done} of {len(task)} complete</p><ol>{"".join(checklist)}</ol></aside>
<article><div class="role">{role} &nbsp; / &nbsp; {esc(m["provider"])} &nbsp; {esc(state)}</div>
<h1>{esc(m["title"])}</h1>{downstream}{handoffs}
<input type="search" placeholder="Filter by name, file or source" aria-label="Filter artifacts">
{group("Published locally", published)}{group("Session artifacts", primary, not published)}{group("Other workgraph artifacts", others)}
{group("Received at handoff", received)}
<p id="empty" hidden>No matching artifacts.</p></article></main>
<script>const query=document.querySelector('input');
query.addEventListener('input',()=>{{
 const term=query.value.trim().toLowerCase();
 let hits=0;
 for(const s of document.querySelectorAll('section')){{
   let shown=0;
   for(const r of s.querySelectorAll('.files > a,.files > div')){{
     r.hidden=!r.textContent.toLowerCase().includes(term);
     if(!r.hidden) shown++;
   }}
   s.hidden=!!term&&!shown;
   s.querySelector('h2 small').textContent=shown;
   hits+=shown;
 }}
 document.getElementById('empty').hidden=!term||!!hits;
}});</script></html>'''


STYLE = """
*{box-sizing:border-box}body{margin:0;font:15px/1.48 -apple-system,BlinkMacSystemFont,Arial,sans-serif;color:#102b40;background:#fff}
header,main{max-width:1240px;margin:auto;padding:20px 4vw}header{display:flex;align-items:center;gap:18px;border-bottom:1px solid #d5e1e8}
header strong{color:#0061a9;font-size:19px}header span{border-left:1px solid #a2bacb;padding-left:18px;font-weight:600}
time{margin-left:auto}time,small{font-size:12px;color:#48657a;font-weight:400}
main{display:grid;grid-template-columns:minmax(250px,31%) minmax(0,1fr);gap:5%;padding-top:36px}
aside{padding-right:20px;border-right:1px solid #d5e1e8}ol{padding:0}li{display:flex;gap:10px;align-items:baseline;border-top:1px solid #dae6ed;padding:12px 0;font-size:14px}
li span{flex:1;overflow-wrap:anywhere}li[data-state=Done],li[data-state=Done] small,aside p{color:#00745f}
progress{width:100%;accent-color:#00745f;height:10px}aside p{margin:5px 0 16px;font-weight:600}
.active,.role{color:#005ba2;font-weight:600}h1{font-size:clamp(26px,3.4vw,44px);letter-spacing:-.035em;line-height:1.08;margin:10px 0 24px;overflow-wrap:anywhere}
h2{font-size:19px;margin:0 0 12px}section{margin:25px 0}input{width:100%;padding:11px;font:inherit;border-radius:6px;border:1px solid #a1bfce}
.files>a,.gone{display:grid;grid-template-columns:52px minmax(0,1fr) 78px;align-items:center;gap:10px;padding:14px 0;border-top:1px solid #d5e1e8;color:inherit;text-decoration:none}
.files small{display:block;overflow-wrap:anywhere}.files strong{overflow-wrap:anywhere}.files b{font-size:13px;text-align:right;color:#005ba2}
a:hover{background:#f2f8fc}em{font-size:12px;font-weight:600;font-style:normal;color:#006a6b}.gone b{color:#954a23}
[hidden]{display:none!important}@media(max-width:740px){main{display:flex;flex-direction:column;padding-top:20px}aside{order:2;border:0;padding:0}header{gap:10px;flex-wrap:wrap}time{margin:0}.files>a,.gone{grid-template-columns:minmax(0,1fr) 70px}em{display:none}}
"""
