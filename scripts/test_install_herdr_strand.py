import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().with_name("install-herdr-strand.py")
SOURCE = SCRIPT.parents[1] / "herdr/mods/strand"


class StrandInstall(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name).resolve()
        self.app = self.home / "custom app"
        self.app.mkdir()
        self.keys = self.app / "keys.json"
        self.mod = self.app / "mods/strand"
        self.cli = self.home / ".local/bin/strand-herdr"

    def install(self, *args, check=True):
        return subprocess.run([sys.executable, str(SCRIPT), *args], check=check, capture_output=True,
                              env=dict(os.environ, HOME=str(self.home), HERDR_APP_HOME=str(self.app), PATH=""))

    def test_new_and_repeat(self):
        self.keys.write_text('{"global":{"key":"action"}}')
        self.install()
        self.assertEqual(self.mod.resolve(), SOURCE)
        self.assertEqual(self.cli.resolve(), SOURCE / "strand.py")
        self.assertEqual(json.loads(self.keys.read_text())["global"], {"key":"action", "cmd-shift-g":"mod.open:strand"})
        before = [p.stat().st_ino for p in (self.keys, self.mod, self.cli)]
        self.install()
        self.assertEqual(before, [p.stat().st_ino for p in (self.keys, self.mod, self.cli)])
        self.assertEqual(len(list((self.app / ".strand-backup").iterdir())), 1)

    def test_upgrade_and_copy_keep_session_store_and_old_mod_backup(self):
        old = '{"global":{"cmd-shift-g":"mod.open:workgraph"}}'
        self.keys.write_text(old)
        self.mod.mkdir(parents=True)
        (self.mod / "local").write_text("original")
        data = self.app / "data/workgraph"
        data.mkdir(parents=True)
        (data / "queue").write_text("existing")
        self.install("--copy")
        self.assertFalse(self.mod.is_symlink())
        self.assertEqual(self.cli.read_bytes(), (SOURCE / "strand.py").read_bytes())
        self.assertEqual(json.loads(self.keys.read_text())["global"]["cmd-shift-g"], "mod.open:strand")
        self.assertEqual((data / "queue").read_text(), "existing")
        backup, = (self.app / ".strand-backup").iterdir()
        self.assertEqual((backup / "keys.json").read_text(), old)
        self.assertEqual((backup / "strand/local").read_text(), "original")

    def test_user_shortcut_and_cli_are_kept(self):
        old = '{"global":{"cmd-shift-g":"custom"}}'
        self.keys.write_text(old)
        self.cli.parent.mkdir(parents=True)
        self.cli.write_text("mine")
        self.install()
        self.assertEqual(self.keys.read_text(), old)
        self.assertEqual(self.cli.read_text(), "mine")

    def test_optional_canvas_preserves_keys_and_backs_up_the_previous_mod(self):
        self.keys.write_text('{"global":{"cmd-shift-c":"mine"}}')
        self.install("--copy", "--canvas", sys.executable)
        mod = self.app / "mods/amythest-canvas"
        self.assertIn("Attach to bead", (mod / "main.js").read_text())
        self.assertTrue((mod / "beads.js").is_file())
        self.assertIn(json.dumps(sys.executable), (mod / "config.js").read_text())
        self.assertEqual(json.loads(self.keys.read_text())["global"]["cmd-shift-c"], "mine")
        self.install("--copy", "--canvas", sys.executable)
        self.assertTrue(list((self.app / ".strand-backup").glob("*/amythest-canvas/main.js")))

    def test_missing_or_invalid_defaults_stop_before_install(self):
        for invalid in (None, "{", '{"global":[]}'):
            if invalid:
                self.keys.write_text(invalid)
            self.assertNotEqual(self.install(check=False).returncode, 0)
            self.assertFalse(self.mod.exists())
            self.assertFalse(self.cli.exists())
