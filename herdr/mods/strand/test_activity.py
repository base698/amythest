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
