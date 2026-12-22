#!/usr/bin/env python3
"""Build local Amythest archives from a clean checkout with verified web/dist assets."""
import argparse
import gzip
import hashlib
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile

ROOT = Path(__file__).resolve().parents[1]
PROGRAMS = ("amythest", "amy", "amythest-collector", "strand", "strand-boards", "strand-areas")
TARGETS = ("darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64")


def output(*args):
    return subprocess.check_output(args, cwd=ROOT, text=True).strip()


def payload(version):
    files = ["LICENSE", "NOTICE", "deploy/install-collector.py", "deploy/collector_migration.py",
             "scripts/install-herdr-strand.py",
             "scripts/strand_canvas_notice.py", "examples/amy-21-review.html", "docs/authentication.md", "docs/collector.md",
             f"docs/releases/v{version}.md"]
    for name in output("git", "ls-files", "herdr/mods/strand", "docs/strand*.md").splitlines():
        path = Path(name)
        if path.suffix in (".py", ".js", ".svg", ".json", ".md") and not path.name.startswith("test_"):
            files.append(name)
    for name in output("git", "ls-files", "integrations/herdr-app/canvas").splitlines():
        if name.endswith((".js", ".swift", "/mod.json")) and not name.endswith((".test.js", "/config.js")):
            files.append(name)
    for name in files:
        path = ROOT / name
        if path.is_symlink() or not path.is_file():
            raise SystemExit(f"Missing or unsafe release input: {name}")
    return sorted(files)


def build(stage, target, revision):
    system, arch = target.split("-")
    env = dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED="0", GOWORK="off")
    subprocess.run(["go", "build", "-mod=readonly", "-trimpath", "-buildvcs=true",
                    "-ldflags=-s -w", "-o", str(stage) + os.sep,
                    *("./cmd/" + program for program in PROGRAMS)], cwd=ROOT, env=env, check=True)
    for program in PROGRAMS:
        meta = output("go", "version", "-m", stage / program).splitlines()
        settings = {line.strip() for line in meta}
        for value in (f"GOOS={system}", f"GOARCH={arch}", "CGO_ENABLED=0",
                      f"vcs.revision={revision}", "vcs.modified=false"):
            if "build\t" + value not in settings:
                raise SystemExit(f"Unexpected build metadata for {target}/{program}: {value}")
    (stage / "st").symlink_to("strand")


def archive(path, stage, files, timestamp):
    # Avoid local usernames, filesystem timestamps and extended attributes.
    def normalize(member):
        member.uid = member.gid = 0
        member.uname = member.gname = ""
        member.mtime = timestamp
        member.mode = 0o777 if member.issym() else (0o755 if member.mode & 0o111 else 0o644)
        return member

    with path.open("xb") as raw, gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as stream:
        with tarfile.open(fileobj=stream, mode="w|") as tar:
            for name in (*PROGRAMS, "st", "BUILD_INFO.txt"):
                tar.add(stage / name, arcname=name, recursive=False, filter=normalize)
            for name in files:
                tar.add(ROOT / name, arcname=name, recursive=False, filter=normalize)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version", help="release number without v, e.g. 2.0.0")
    parser.add_argument("--out", type=Path, help="new destination (defaults to dist/vVERSION)")
    args = parser.parse_args()
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", args.version):
        parser.error("expected a three-part version")
    dest = (args.out or ROOT / "dist" / ("v" + args.version)).absolute()
    if dest.exists() or dest.is_symlink():
        parser.error(f"destination already exists: {dest}")
    revision = output("git", "rev-parse", "HEAD")
    timestamp = int(output("git", "show", "-s", "--format=%ct", revision))
    files = payload(args.version)

    def check_source():
        if output("git", "status", "--porcelain") or output("git", "rev-parse", "HEAD") != revision:
            raise SystemExit("Release source must be clean and stay on the same commit")

    check_source()
    dest.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=dest.parent) as folder:
        folder = Path(folder)
        packages = folder / "packages"
        packages.mkdir()
        checksums = []
        for target in TARGETS:
            print("Building", target, flush=True)
            stage = folder / target
            stage.mkdir()
            build(stage, target, revision)
            (stage / "BUILD_INFO.txt").write_text(
                f"Amythest {args.version}\ncommit {revision}\n{target.replace('-', '/')}\n"
                f"{output('go', 'env', 'GOVERSION')}\nnotes docs/releases/v{args.version}.md\n")
            path = packages / f"amythest-{args.version}-{target}.tar.gz"
            archive(path, stage, files, timestamp)
            checksums.append(f"{hashlib.sha256(path.read_bytes()).hexdigest()}  {path.name}\n")
        (packages / "checksums.txt").write_text("".join(checksums))
        check_source()
        packages.rename(dest)
    print(dest)


if __name__ == "__main__":
    main()
