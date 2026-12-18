import contextlib
import io
import json
from pathlib import Path
import subprocess
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch
import strand_canvas_notice as hook
from strand_canvas_notice import notice, target


class NoticeTests(unittest.TestCase):
    def test_daemon_prompt_requires_one_paired_chat_and_current_incarnation(self):
        sid = "01234567-89ab-cdef-0123-456789abcdef"
        event = dict(hook_event_name="UserPromptSubmit", session_id=sid)
        term = dict(address="t2", state="live", status={"app": "codex"}, created_ms=100,
                    labels={"herdr.space": "space", "workgraph.bead": "wg-a"})
        pane = dict(ID="t2", Agent="codex", Status="idle", Provider="hc:t2@100", Project="Lab", Bead="wg-a")
        member = dict(id="codex:" + sid, provider="Codex", terminalKey="hc:t2:100", bead="wg-a")
        root = dict(id="graph", epic="root", members=[])
        child = dict(id="sub", parentId="graph", space="space", members=[member])

        def lookup(binary, *args):
            if binary == hook.HC:
                if args[1] == "t1":
                    raise subprocess.CalledProcessError(1, args)
                self.assertEqual(args, ("get", "t2", "--json"))
                return term
            self.assertEqual(args, ("strand", "-project", "Lab", "-bead", "wg-a", "-canvases"))
            return dict(project="Lab", bead="wg-a", items=[dict(id="abcdefghijkl", rev=2)])

        with TemporaryDirectory() as tmp, patch.object(hook, "HERDR", Path(tmp)), \
                patch.object(hook, "STATE", Path(tmp)), patch.dict(hook.os.environ, HC_TERMINAL_ID="t1"), \
                patch.object(hook, "read_json", side_effect=lookup):
            library = Path(tmp) / "workgraph"
            library.mkdir()
            (library / "server-links.json").write_text(json.dumps({"key": {"Lab": "root"}}))

            def prompt():
                (library / "remote-sessions.json").write_text(json.dumps([root, child]))
                (Path(tmp) / "hub.json").write_text(json.dumps({"Sessions": {"s": {"Pane": pane}}}))
                with patch("sys.stdin", io.StringIO(json.dumps(event))), contextlib.redirect_stdout(io.StringIO()) as out:
                    hook.main()
                return out.getvalue()

            for obj, key, value in [(term, "created_ms", 101), (term["labels"], "herdr.space", "elsewhere"),
                                    (term["labels"], "workgraph.bead", "wg-b"), (pane, "Project", "Other"),
                                    (member, "id", "codex:other"), (member, "beadStatus", "closed"),
                                    (term, "report", {"session_id": "another-user-session"}),
                                    (child, "members", [member, member]), (root, "epic", "wrong")]:
                with self.subTest(key=key), patch.dict(obj, {key: value}):
                    self.assertEqual(prompt(), "")
            self.assertIn("amy canvas read abcdefghijkl (revision 2)", prompt())
            self.assertEqual(prompt(), "")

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
