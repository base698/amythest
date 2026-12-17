#!/usr/bin/env python3
"""Install Amythest's Strand mod without moving any Herdr data or queues."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time


def install(app, source, cli, copy=False):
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
            if target.exists() or target.is_symlink():
                backup.mkdir(parents=True)
                target.rename(backup / target.name)
            try:
                new.rename(target)
            except OSError:
                if (backup / target.name).is_symlink() or (backup / target.name).exists():
                    (backup / target.name).rename(target)
                raise

    cli.parent.mkdir(parents=True, exist_ok=True)
    if not cli.exists() and not cli.is_symlink():
        cli.symlink_to(target / "strand.py")
    elif cli.resolve() != (target / "strand.py").resolve():
        print(f"Keeping existing {cli}")

    key = "cmd-shift-g"
    if key not in bindings or bindings[key] == "mod.open:workgraph":
        bindings[key] = "mod.open:strand"
        backup.mkdir(parents=True, exist_ok=True)
        shutil.copy2(keys, backup / keys.name)
        with tempfile.NamedTemporaryFile("w", dir=app, delete=False) as new:
            json.dump(config, new, indent=2, ensure_ascii=False)
            new.write("\n")
        os.replace(new.name, keys)
    elif bindings[key] != "mod.open:strand":
        print(f"Keeping custom {key}. Open Strand from the command palette.")
    print(f"Installed Strand in {target}")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--copy", action="store_true", help="copy the mod instead of linking the checkout")
    args = parser.parse_args()
    install(Path(os.environ.get("HERDR_APP_HOME") or Path.home() / ".config/herdr-app").absolute(),
            Path(__file__).resolve().parents[1] / "herdr/mods/strand",
            Path.home() / ".local/bin/strand-herdr", args.copy)
