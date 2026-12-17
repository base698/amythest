"""Run the real bridge with a synthetic amy in an isolated home folder."""
import copy
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

import workspace

DESK, LAB = ({"machine": m, "id": "studio"} for m in ("desk", "lab"))
GRAPH, BEAD = ({"project_id": "verified-a", "bead": b} for b in ("g", "x"))
DATA = {
    "base": "https://example.invalid/kanban",
    "spaces": [{"space": DESK, "online": True}, {"space": LAB, "online": False}],
    "projects": [{"alias": "Alpha", "project_id": "verified-a"}],
    "view": {"space": DESK, "graphs": [{"graph": GRAPH, "title": "Compiler", "available": True, "paired": True,
                                          "pinned": True, "launch": False, "stale": False}],
             "current": {"graph": GRAPH, "bead": BEAD, "draft": "SECRET text", "beads": [{"ref": BEAD, "title": "Parser"}]}},
}


def changed(edit):
    data = copy.deepcopy(DATA)
    edit(data)
    return data


class WorkspaceTest(unittest.TestCase):
    def run_bridge(self, request, stdout="", stderr="", code=0):
        with tempfile.TemporaryDirectory() as home:
            home = Path(home)
            if code is not None:
                (home / "bin").mkdir()
                (home / "out").write_text(stdout)
                (home / "err").write_text(stderr)
                amy = home / "bin/amy"
                amy.write_text(f'#!/bin/sh\nprintf "%s\\n" "$@" > "$HOME/args"\ncat "$HOME/out"\ncat "$HOME/err" >&2\nexit {code}\n')
                amy.chmod(0o700)
            before = {p.name for p in home.iterdir()}
            result = subprocess.run([sys.executable, "-B", str(Path(__file__).with_name("bridge.py")), json.dumps(request)],
                                    env={"HOME": str(home), "PATH": "/usr/bin:/bin"}, text=True, capture_output=True)
            args = (home / "args").read_text().split("\n")[:-1] if (home / "args").exists() else None
            self.assertLessEqual({p.name for p in home.iterdir()} - before, {"args"})
            return result, args

    def test_exact_workspace_without_the_draft(self):
        result, args = self.run_bridge({"op": "workspace", "space": DESK}, json.dumps(DATA))
        self.assertEqual(args, ["workspace", "strand", "-json", "-machine", "desk", "-space", "studio"])
        value = json.loads(result.stdout)
        self.assertEqual(value["space"], {**DESK, "online": True})
        self.assertEqual(value["pairing"], {"state": "selected", "project": "Alpha", "projectId": "verified-a", "graph": "g",
            "title": "Compiler", "bead": {"id": "x", "title": "Parser"}, "pinned": True, "launch": False, "draft": True})
        self.assertNotIn("SECRET", result.stdout + result.stderr)

    def test_list_does_not_present_the_last_pairing(self):
        result, args = self.run_bridge({"op": "workspace"}, json.dumps(DATA))
        self.assertEqual(args, ["workspace", "strand", "-json"])
        self.assertEqual(json.loads(result.stdout), {"base": DATA["base"], "last": DESK,
            "spaces": [{**DESK, "online": True}, {**LAB, "online": False}]})
        self.assertIsNone(workspace.view(changed(lambda d: d.pop("view")))["last"])

    def test_unselected_and_moved(self):
        self.assertEqual(workspace.view(changed(lambda d: d["view"].pop("current")), DESK)["pairing"], {"state": "none"})
        def move(d):
            d["view"]["graphs"][0]["stale"] = True
            d["view"]["current"].update(draft="", beads=[])
        pairing = workspace.view(changed(move), DESK)["pairing"]
        self.assertEqual((pairing["state"], pairing["bead"]["id"]), ("moved", "x"))

    def test_mismatched_responses_fail(self):
        edits = {
            "no view": lambda d: d.pop("view"),
            "other machine": lambda d: d["view"].update(space=LAB),
            "unlisted space": lambda d: d["spaces"].pop(0),
            "unknown project": lambda d: d["projects"].clear(),
            "unpaired": lambda d: d["view"]["graphs"][0].update(paired=False),
            "missing bead": lambda d: d["view"]["current"]["beads"].clear(),
            "cross project": lambda d: d["view"]["current"].update(bead={"project_id": "b", "bead": "x"}),
            "file link": lambda d: d.update(base="file:///private"),
        }
        for label, edit in edits.items():
            with self.subTest(label):
                result, _ = self.run_bridge({"op": "workspace", "space": DESK}, json.dumps(changed(edit)))
                self.assertEqual((result.returncode, result.stdout, result.stderr.strip()), (1, "", workspace.FAILED))

    def test_missing_or_unconfigured_picker(self):
        for message in workspace.KNOWN:
            result, _ = self.run_bridge({"op": "workspace"}, stderr=message + "\n", code=1)
            self.assertEqual((result.returncode, result.stderr.strip()), (1, message))
        for stdout, stderr, code in (("", "SECRET detail", 2), ("SECRET dashboard", "", 0), ("[]", "", 0)):
            result, _ = self.run_bridge({"op": "workspace"}, stdout, stderr, code)
            self.assertEqual((result.returncode, result.stderr.strip()), (1, workspace.FAILED))
        result, _ = self.run_bridge({"op": "workspace"}, code=None)
        self.assertIn("Install amy", result.stderr)


if __name__ == "__main__":
    unittest.main()
