from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from strand_canvas_notice import notice, target


class NoticeTests(unittest.TestCase):
    def test_exact_terminal_and_bead(self):
        event = dict(hook_event_name="UserPromptSubmit", session_id="abc")
        term = dict(address="t1", state="live", foreground={"pid": 51}, status={"app": "codex"},
                    labels={"workgraph.bead": "wg-a"}, created_ms=100)
        pane = dict(ID="t1", Agent="codex", Status="idle", Provider="hc:t1@100", Project="Lab", Bead="wg-a")
        sessions = [{"Pane": pane}]
        self.assertEqual(target("t1", event, term, [51], sessions), ("Lab", "wg-a", ""))
        self.assertIsNone(target("t1", event, term, [52], sessions))
        self.assertIsNone(target("t1", event, term, [51], sessions * 2))
        pane["Bead"] = "wg-b"
        self.assertIsNone(target("t1", event, term, [51], sessions))
        pane.update(Agent="claude", Provider="abc", Bead="wg-a")
        term["status"]["app"] = "claude-code"
        self.assertEqual(target("t1", event, term, [51], sessions), ("Lab", "wg-a", ""))
        del term["labels"]["workgraph.bead"]
        pane["Bead"] = ""
        sessions[0].update(ID="s", Binding={"session_id": "s", "card_id": "card-1"})
        self.assertEqual(target("t1", event, term, [51], sessions), ("", "", "card-1"))
        sessions[0]["ID"] = "other"
        self.assertIsNone(target("t1", event, term, [51], sessions))

    def test_no_prompt_text_and_once_per_revision(self):
        with TemporaryDirectory() as tmp:
            def check(rev, bead="wg-a"):
                return notice(Path(tmp), ["session", "Lab", bead],
                              [dict(id="abcdefghijkl", title="user content", rev=rev),
                               dict(id="invalid; command", rev=rev)])
            self.assertIsNone(check(0))
            text = check(1)["hookSpecificOutput"]["additionalContext"]
            self.assertIn("amy canvas read abcdefghijkl", text)
            self.assertNotIn("user content", text)
            self.assertNotIn("command", text)
            self.assertIsNone(check(1))
            self.assertTrue(check(2))
            self.assertTrue(check(2, "wg-b"))


if __name__ == "__main__":
    unittest.main()
