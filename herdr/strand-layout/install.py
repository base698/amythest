#!/usr/bin/env python3
"""Install the optional Strand sidebar in a copy of Herdr's main layout."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
HOME = Path(os.environ.get("HERDR_APP_HOME", Path.home() / ".config/herdr-app"))
MODS = HOME / "mods"
SOURCE = HERE.parent / "mods/strand"
LAYOUT = "strand-active"
COPIES = (("sheet-side", "strand-agents", "agents.js"), ("sheet-tabs", "strand-tabs", "main.js"))


def app(*args):
    subprocess.run(["herdr-app", *args], check=True)


def select_panels(layout):
    touched = []
    def visit(item):
        if isinstance(item, dict):
            if item.get("mod") == "sheet-side" and item.get("props", {}).get("part") == "agents":
                item["mod"] = "strand-agents"
                touched.append("agents")
            if item.get("mod") == "sheet-tabs":
                item["mod"] = "strand-tabs"
                touched.append("tabs")
            for child in item.values():
                visit(child)
        elif isinstance(item, list):
            for child in item:
                visit(child)
    visit(layout)
    if sorted(touched) != ["agents", "tabs"]:
        raise SystemExit("Expected the standard main layout with one tab bar and Agents sidebar.")
    return layout


def prepare(tmp):
    # Mirror the two path rewrites made by Herdr's mod.clone. Validate
    # against copies of the shipped files before changing a running app.
    replacements = {}
    for src, dest, file in COPIES:
        path = Path(dest) / file
        (tmp / dest).mkdir()
        text = (MODS / src / file).read_text()
        text = text.replace("mods/" + src + "/", "mods/" + dest + "/")
        text = text.replace('mod: "' + src + '"', 'mod: "' + dest + '"')
        (tmp / path).write_text(text)
        replacements[path] = text
    subprocess.run(["git", "apply", "--no-index", str(HERE / "sidebar.patch")], cwd=tmp, check=True)
    shutil.copyfile(SOURCE / "teams.js", tmp / "strand-agents/teams.js")
    return replacements


def install(apply):
    layout = HOME / "layouts" / (LAYOUT + ".json")
    select_panels(json.loads((HOME / "layouts/main.json").read_text()))
    with tempfile.TemporaryDirectory() as tmpdir:
        tmp = Path(tmpdir)
        replacements = prepare(tmp)
        files = [*replacements, Path("strand-agents/teams.js")]
        destinations = [layout, *(MODS / dest for _, dest, _ in COPIES)]
        if any(d.exists() for d in destinations):
            if not layout.is_file() or not all((MODS / f).is_file() and
                    (MODS / f).read_bytes() == (tmp / f).read_bytes() for f in files):
                raise SystemExit("A Strand layout or mod already exists with different files. No changes made.")
            names = json.dumps(json.loads(layout.read_text()))
            if not all('"' + dest + '"' in names for _, dest, _ in COPIES):
                raise SystemExit("The installed layout does not select both Strand panels.")
            print("Installed Strand panels match this checkout.")
            return
        if not apply:
            print("Compatible. Run with --install to create the Strand layout.")
            return
        if not (MODS / "strand/bridge.py").is_file():
            raise SystemExit("Install the Strand mod first. See docs/strand.md.")
        for src, dest, _ in COPIES:
            app("do", "mod.clone", json.dumps({"name": src, "as": dest}))
        if not all((MODS / file).read_text() == before for file, before in replacements.items()):
            raise SystemExit("Herdr produced different clones. Original layout is unchanged.")
        for file in files:
            shutil.copyfile(tmp / file, MODS / file)
        for _, dest, _ in COPIES:
            app("check", str(MODS / dest))
        app("do", "layout.clone", json.dumps({"name": "main", "as": LAYOUT}))
        try:
            contents = select_panels(json.loads(layout.read_text()))
            with tempfile.NamedTemporaryFile("w", dir=layout.parent, delete=False) as f:
                json.dump(contents, f, indent=2)
                f.write("\n")
            Path(f.name).replace(layout)
        except Exception:
            app("do", "layout.switch", "--name", "main")
            raise
        print("Strand layout installed. Choose Grouped by space in the Agents sort menu.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--install", action="store_true", help="create the layout after checking compatibility")
    install(parser.parse_args().install)
