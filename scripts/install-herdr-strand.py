#!/usr/bin/env python3
"""Install Amythest's Strand mod without moving any Herdr data or queues."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time


def install_canvas(app, source, binary, backup):
    target = app / "mods/amythest-canvas"
    with tempfile.TemporaryDirectory(dir=app) as staging:
        new = Path(staging) / target.name
        new.mkdir()
        for name in ("mod.json", "main.js", "beads.js", "edit.js", "geometry.js", "draw.js", "png.js", "copy-png.swift"):
            shutil.copy2(source / name, new / name)
        (new / "config.js").write_text("export const binary = " + json.dumps(str(binary)) + ";\n")
        if sys.platform == "darwin" and shutil.which("xcrun"):
            subprocess.run(["xcrun", "swiftc", "-O", str(new / "copy-png.swift"), "-o", str(new / "copy-png")], check=True)
        if shutil.which("herdr-app"):
            subprocess.run(["herdr-app", "check", str(new)], check=True)
        replace_mod(new, target, backup)
    print(f"Installed Canvas in {target}")


def replace_mod(new, target, backup):
    if target.exists() or target.is_symlink():
        backup.mkdir(parents=True, exist_ok=True)
        target.rename(backup / target.name)
    try:
        new.rename(target)
    except OSError:
        if (backup / target.name).is_symlink() or (backup / target.name).exists():
            (backup / target.name).rename(target)
        raise


def install(app, source, cli, copy=False, canvas_binary=None):
    keys = app / "keys.json"
    if not keys.is_file() or keys.is_symlink():
        raise SystemExit(f"Expected a regular {keys}. Open Herdr App once to create its defaults.")
    config = json.loads(keys.read_text())
    if not isinstance(config, dict) or not isinstance(config.get("global", {}), dict):
        raise SystemExit(f"Invalid key bindings in {keys}")
    bindings = config.setdefault("global", {})
    target = app / "mods/strand"
    if not (source / "strand.py").is_file() or not (source / "mod.json").is_file():
        raise SystemExit(f"Missing Strand mod in {source}")
    if shutil.which("herdr-app"):
        subprocess.run(["herdr-app", "check", str(source)], check=True)

    backup = app / ".strand-backup" / str(time.time_ns())
    target.parent.mkdir(parents=True, exist_ok=True)
    if target.resolve() != source or (copy and target.is_symlink()):
        with tempfile.TemporaryDirectory(dir=app) as staging:
            new = Path(staging) / "strand"
            if copy:
                shutil.copytree(source, new, ignore=shutil.ignore_patterns("__pycache__", "*.pyc"))
            else:
                new.symlink_to(source, target_is_directory=True)
            replace_mod(new, target, backup)

    if canvas_binary:
        install_canvas(app, source.parents[2] / "integrations/herdr-app/canvas", canvas_binary, backup)

    cli.parent.mkdir(parents=True, exist_ok=True)
    if not cli.exists() and not cli.is_symlink():
        cli.symlink_to(target / "strand.py")
    elif cli.resolve() != (target / "strand.py").resolve():
        print(f"Keeping existing {cli}")

    original = bindings.copy()
    if canvas_binary:
        bindings.setdefault("cmd-shift-c", "mod.open:amythest-canvas")
    key = "cmd-shift-g"
    if key not in bindings or bindings[key] == "mod.open:workgraph":
        bindings[key] = "mod.open:strand"
    elif bindings[key] != "mod.open:strand":
        print(f"Keeping custom {key}. Open Strand from the command palette.")
    if bindings != original:
        backup.mkdir(parents=True, exist_ok=True)
        shutil.copy2(keys, backup / keys.name)
        with tempfile.NamedTemporaryFile("w", dir=app, delete=False) as new:
            json.dump(config, new, indent=2, ensure_ascii=False)
            new.write("\n")
        os.replace(new.name, keys)
    print(f"Installed Strand in {target}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--copy", action="store_true", help="copy the mod instead of linking the checkout")
    parser.add_argument("--canvas", type=Path, metavar="AMY", help="also install Canvas using this installed amy binary")
    args = parser.parse_args()
    if args.canvas:
        args.canvas = args.canvas.expanduser().absolute()
        if not args.canvas.is_file() or not os.access(args.canvas, os.X_OK):
            parser.error("--canvas requires an executable amy client")
    install(Path(os.environ.get("HERDR_APP_HOME") or Path.home() / ".config/herdr-app").absolute(),
            Path(__file__).resolve().parents[1] / "herdr/mods/strand",
            Path.home() / ".local/bin/strand-herdr", args.copy, args.canvas)
