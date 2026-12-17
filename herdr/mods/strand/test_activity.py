"""Check local session identity matching without opening a database."""
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import bridge
import store


class ActivityTest(unittest.TestCase):
    def test_direct_matches_only(self):
        member = dict(bead="task", id="session", provider="Claude", terminalKey="hc:t1:42",
                      title="Private title", cwd="/private", prompt="Private text")
        root = dict(id="root", epic="one", members=[], space="studio", name="Plan")
        branch = dict(root, id="group", parentId="root", members=[
            member, dict(member, bead="later", queued=True), dict(member, bead="manual", provider="Test")])
        other = dict(root, id="other", epic="two", members=[dict(member, bead="unrelated")])
        graphs = [root, branch, other]
        self.assertEqual(bridge.session_matches(graphs, {"Plan": "one"}), [
            dict(bead="task", space="studio", id="session", provider="Claude", terminalKey="hc:t1:42")])
        self.assertEqual(bridge.session_matches(graphs, {"Plan": "one"}, []), [])

    def test_unverified_requests_do_not_open_the_store(self):
        with tempfile.TemporaryDirectory() as folder, patch.object(store, "ROOT", Path(folder)), \
                patch.object(store, "bd") as bd:
            key = "a" * 32
            (store.ROOT / "server-links.json").write_text(json.dumps({key: {"Plan": "one"}}))
            for keys in ({"Other": key}, {"Plan": "b" * 32}, {}):
                self.assertEqual(bridge.bridge(dict(op="activity-links", keys=keys)), [])
            bd.assert_not_called()

    def test_remote_terminal_links_do_not_reopen_retired_store(self):
        with tempfile.TemporaryDirectory() as folder, patch.object(store, "ROOT", Path(folder)), \
                patch.object(store, "OLD", Path(folder) / "history.json"), patch.object(store, "REPO", Path(folder) / "beads"):
            key = "c" * 32
            (store.ROOT / "server-links.json").write_text(json.dumps({key: {"Plan": "one"}}))
            member = dict(bead="task", id="session", provider="Claude", terminalKey="hc:t1:42", title="Example")
            root = dict(id="root", epic="one", space="lab", name="Example", members=[member])
            store.remote_sessions().write_text(json.dumps([root]))
            with self.assertRaisesRegex(ValueError, "amy strand"):
                with store.library():
                    self.fail("local writer opened")
            data = bridge.bridge(dict(op="session-links", key=key, refs=[dict(project="Plan", bead="task")]))
            self.assertEqual(data[0]["id"], "session")
            self.assertEqual(bridge.bridge(dict(op="activity-links", keys={"Plan": key}))[0][1][0]["bead"], "task")
            self.assertEqual(bridge.bridge(dict(op="agent-tree"))[0]["key"], "hc:t1:42")
            self.assertFalse(store.REPO.exists())
