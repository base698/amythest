"""Small JSON interface for the native panel. No file contents in the library."""
import json
import re
import sys
import shutil
import subprocess
from pathlib import Path

import catalog
import flows
import runner
import reviews
import structure
import store
from index import index


def bridge(req):
    op = req["op"]
    if op == "viewer":
        amy = Path.home() / "bin/amy"
        binary = str(amy) if amy.is_file() else shutil.which("amy")
        if not binary:
            return {"viewer": "local"}
        args = [binary, "strand"]
        if req.get("project"):
            args.extend(["-project", req["project"]])
        if req.get("canvases"):
            args.extend(["-bead", req["bead"], "-canvases"])
        result = subprocess.run(args, stdin=subprocess.DEVNULL, text=True,
                                capture_output=True, timeout=16)
        if result.returncode:
            raise ValueError("Cannot load Strand. Check amy strand and your connection.")
        return json.loads(result.stdout)
    if op == "root":
        return {"root": str(store.ROOT)}
    if op == "resolve":
        target = reviews.resolve(store.ROOT, req["target"])
        if not target:
            raise ValueError("No original or saved copy is available.")
        return {"target": target}
    if op == "search":
        return [{"target": a["target"], "words": a["words"], "snippet": a["snippet"]}
                for a in catalog.search(store.ROOT, req["id"], req["q"]) if a["words"]]
    response = {}
    if op == "refresh":
        response["history"] = index(req["scope"])
    with store.library() as lib:
        if op in ("publish", "approve"):
            g = store.pick(lib.graphs, req["id"])
            if g["version"] != req["version"]:
                raise ValueError("Graph changed. Refresh first.")
            if op == "publish":
                flows.publish(g, [req["target"]], req["remove"])
            else:
                flows.approve(g, store.ROOT, req["remove"])
            lib.save(g)
        elif op in ("review", "pin"):
            g = store.pick(lib.graphs, req["id"])
            m = reviews.session(g, req["key"])
            if op == "review":
                return {"target": str(reviews.browser_page(store.ROOT, g, m, lib.graphs, req.get("summary")))}
            if req.get("target"):
                reviews.publish(g, m, req["target"])
            else:
                m.pop("review", None)
            lib.save(g)
        elif op == "nest":
            g = store.pick(lib.graphs, req["child"])
            if g["version"] != req["version"]:
                raise ValueError("Graph changed. Refresh first.")
            g["parentId"] = req.get("parent")
            lib.save(g)
        elif op == "control":
            g = store.pick(lib.graphs, req["id"])
            if g["version"] != req["version"]:
                raise ValueError("Graph changed. Refresh first.")
            m = req["member"]
            structure.set_controller(g, next((s for s in g["members"] if structure.same(s, m)), m))
            lib.save(g)
        elif op == "save":
            g = req["graph"]
            if not req.get("remove"):
                if any(m.get("queued") for m in g["members"]) and not runner.AGENT.is_file():
                    raise ValueError("Run strand-herdr install-runner to enable queued sessions.")
                catalog.collect(g, {"artifacts": []})
            lib.save(g, req.get("remove", False))
        elif op == "refresh":
            g = store.pick(lib.graphs, req["id"])
            lib.refresh(g, response["history"])
        elif op == "status":
            lib.status(req["bead"], req["close"])
        elif op != "list":
            raise ValueError("Unknown Strand operation")
        if op in ("save", "status"):
            response["started"] = runner.run_ready(lib)
        response["graphs"] = lib.graphs
    return response


if __name__ == "__main__":
    try:
        arg = sys.argv[1]
        if re.fullmatch(r"request-[a-z0-9-]+\.json", arg):
            path = store.ROOT / arg
            arg = path.read_bytes()
            path.unlink()
        print(store.encode(bridge(json.loads(arg))))
    except Exception as exc:
        sys.exit(" ".join(str(exc).split())[:360])
