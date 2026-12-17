"""Local content-addressed fallback files. The index can be discarded independently."""
from hashlib import sha256
import json
import os
from pathlib import Path
import stat
import tempfile


def signature(st):
    return [st.st_dev, st.st_ino, st.st_size, st.st_mtime_ns, st.st_ctime_ns]


def local(target):
    path = Path(target)
    try:
        if path.is_absolute() and path.resolve() == path:
            st = path.stat()
            if stat.S_ISREG(st.st_mode):
                return signature(st)
    except (ValueError, OSError, RuntimeError):
        pass


def ref(root, target):
    return root / "vault/refs" / (sha256(target.encode()).hexdigest() + ".json")


def entry(root, target):
    try:
        data = json.loads(ref(root, target).read_bytes())
        key = data["sha256"]
        if len(key) == 64 and all(c in "0123456789abcdef" for c in key):
            path = root / "vault/objects" / key / Path(target).name
            if path.is_file() and not path.is_symlink() and path.stat().st_size == data["stat"][2]:
                return path, data["stat"]
    except (OSError, ValueError, KeyError, TypeError, IndexError):
        pass
    return None, None


def linked_copy(root, target, saved):
    """Keep relative URLs between registered files working in an offline review."""
    if not saved:
        return None
    vault = root / "vault"
    original = Path(target)
    if (not original.is_absolute() or ".." in original.parts or vault in original.parents):
        return str(saved)
    # Recreate only the registered paths. Never follow links in a report to
    # discover more files, or link a mutable source into the archive.
    dest = vault / "files" / target.lstrip("/")
    try:
        if dest.resolve() != dest:
            return str(saved)
        if dest.exists() and dest.samefile(saved):
            return str(dest)
        (vault / "files").mkdir(mode=0o700, exist_ok=True)
        dest.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(dir=vault) as temp:
            link = Path(temp) / "file"
            os.link(saved, link)
            os.replace(link, dest)
        return str(dest)
    except (OSError, RuntimeError):
        # A long path or file/directory conflict need not block recovery.
        return str(saved)


def resolve(root, target):
    if local(target):
        return target
    path, _ = entry(root, target)
    return linked_copy(root, target, path)


def capture(root, target):
    """Hash a stable read once. Never hardlink the mutable source into the archive."""
    st = local(target)
    saved, previous = entry(root, target)
    if st is None:
        return linked_copy(root, target, saved)
    if st == previous:
        linked_copy(root, target, saved)
        return target
    vault = root / "vault"
    vault.mkdir(mode=0o700, exist_ok=True)
    (vault / "objects").mkdir(mode=0o700, exist_ok=True)
    pointer = ref(root, target)
    pointer.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    digest = sha256()
    with tempfile.NamedTemporaryFile(dir=vault, delete=False) as tmp:
        stage = Path(tmp.name)
    try:
        with open(target, "rb", opener=lambda p, f: os.open(p, f | os.O_NOFOLLOW | os.O_NONBLOCK)) as src:
            if signature(os.fstat(src.fileno())) != st:
                return target
            with stage.open("wb") as out:
                for chunk in iter(lambda: src.read(1024 * 1024), b""):
                    out.write(chunk)
                    digest.update(chunk)
            if signature(os.fstat(src.fileno())) != st or local(target) != st:
                return target
        key = digest.hexdigest()
        folder = vault / "objects" / key
        folder.mkdir(mode=0o700, parents=True, exist_ok=True)
        dest = folder / Path(target).name
        if not dest.exists():
            # Different names for identical bytes share one inode, retaining extensions.
            other = next(folder.iterdir(), None)
            stage.chmod(0o400)
            try:
                os.link(other or stage, dest)
            except FileExistsError:
                pass
        with tempfile.NamedTemporaryFile(dir=pointer.parent, delete=False) as record:
            record.write(json.dumps({"sha256": key, "stat": st}).encode())
        os.replace(record.name, pointer)
        linked_copy(root, target, dest)
        return target
    finally:
        stage.unlink(missing_ok=True)


def materialize(root, refs, strict=False):
    """Return usable input paths without rewriting the original artifact identities."""
    result = []
    for item in refs:
        target = item.get("originalTarget", item["target"])
        if not target.startswith("/"):
            result.append(item)
            continue
        path = capture(root, target)
        if not path and strict:
            raise ValueError("Missing input. Edit dependencies to omit " + target)
        output = dict(item)
        saved, _ = entry(root, target)
        if saved:
            output["savedTarget"] = str(saved)
            output.update(oid="sha256:" + saved.parent.name, size=saved.stat().st_size)
        if path and path != target:
            output.update(originalTarget=target, target=path)
        result.append(output)
    return result
