import contextlib
import io
import tempfile
import unittest
from pathlib import Path

import archive_notes


class Archive(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.v = Path(tmp.name).resolve() / "vault"
        (self.v / "notes").mkdir(parents=True)
        self.put("SCHEMA.md", "# SCHEMA\n")

    def put(self, name, text=""):
        p = self.v / name
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)

    def files(self):
        return {p.relative_to(self.v).as_posix(): p.read_text() for p in self.v.rglob("*") if p.is_file()}

    def run_tool(self, *args):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            code = archive_notes.main([str(self.v), *args])
        return code, out.getvalue()

    def test_plan_changes_nothing(self):
        self.put("notes/a b.md", "![[p 1.png]]")
        self.put("notes/p 1.png", "x")
        before = self.files()
        code, out = self.run_tool("a b")
        self.assertEqual(code, 0)
        self.assertIn("MOVE   notes/p 1.png -> notes/archived/p 1.png", out)
        self.assertEqual(self.files(), before)

    def test_apply_moves_note_and_its_images_unchanged(self):
        self.put("notes/a b.md", "![[p 1.png|300]] ![x](q%202.png)")
        self.put("notes/p 1.png", "one")
        self.put("notes/q 2.png", "two")
        code, out = self.run_tool("--apply", "a b")
        self.assertEqual(code, 0, out)
        self.assertEqual(self.files(), {
            "SCHEMA.md": "# SCHEMA\n",
            "notes/archived/a b.md": "![[p 1.png|300]] ![x](q%202.png)",
            "notes/archived/p 1.png": "one",
            "notes/archived/q 2.png": "two",
        })

    def test_image_another_note_embeds_stays(self):
        self.put("notes/a.md", "![[p.png]]")
        self.put("notes/b.md", "![[p.png]]")
        self.put("notes/p.png", "x")
        _, out = self.run_tool("--apply", "a")
        self.assertIn("KEEP   notes/p.png: also embedded by notes/b.md", out)
        self.assertEqual(set(self.files()), {"SCHEMA.md", "notes/archived/a.md", "notes/b.md", "notes/p.png"})

    def test_image_shared_only_by_archived_notes_moves_once(self):
        self.put("notes/a.md", "![[p.png]]")
        self.put("notes/b.md", "![[p.png]]")
        self.put("notes/p.png", "x")
        code, out = self.run_tool("--apply", "a", "b")
        self.assertEqual(code, 0, out)
        self.assertEqual(set(self.files()), {"SCHEMA.md", "notes/archived/a.md", "notes/archived/b.md",
                                             "notes/archived/p.png"})

    def test_image_shared_with_a_blocked_note_stays(self):
        self.put("notes/a.md", "![[p.png]]")
        self.put("notes/b.md", "![[p.png]] ![[q.png]]")
        self.put("notes/p.png", "x")
        self.put("notes/q.png", "new")
        self.put("notes/archived/q.png", "old")
        code, _ = self.run_tool("--apply", "a", "b")
        self.assertEqual(code, 1)
        self.assertEqual(set(self.files()), {"SCHEMA.md", "notes/archived/a.md", "notes/b.md", "notes/p.png",
                                             "notes/q.png", "notes/archived/q.png"})
        self.assertEqual(self.files()["notes/archived/q.png"], "old")

    def test_note_name_clash_changes_nothing(self):
        self.put("notes/a.md", "new")
        self.put("notes/archived/a.md", "old")
        before = self.files()
        code, out = self.run_tool("--apply", "a")
        self.assertEqual(code, 1)
        self.assertIn("BLOCK", out)
        self.assertEqual(self.files(), before)

    def test_tag_is_exact_and_ignores_code_and_other_folders(self):
        self.put("notes/yes.md", "#Sec-plus \n")
        self.put("notes/front.md", "---\ntags: [x, sec-plus]\n---\nhi")
        self.put("notes/list.md", "---\ntags:\n  - sec-plus\n---\nhi")
        self.put("root.md", "#sec-plus")
        self.put("notes/longer.md", "#sec-plus-2")
        self.put("notes/code.md", "```\n#sec-plus\n```")
        self.put("notes/url.md", "https://x.y/z#sec-plus")
        self.put("raw/notes/r.md", "#sec-plus")
        self.put("notes/cctv/jobs/j.md", "#sec-plus")
        self.put("2026-12-01.md", "#sec-plus")
        code, out = self.run_tool("--apply", "--tag", "#sec-plus")
        self.assertEqual(code, 0, out)
        moved = {f for f in self.files() if f.startswith("notes/archived/")}
        self.assertEqual(moved, {f"notes/archived/{n}.md" for n in ("yes", "front", "list", "root")})

    def test_warnings(self):
        self.put("notes/a b.md", "#finished ![[gone.png]]")
        self.put("notes/md.md", "[x](a%20b.md)")
        self.put("notes/wiki.md", "[[notes/a b|x]]")
        self.put("notes/fine.md", "[[a b]] and [y](xa%20b.md)")
        _, out = self.run_tool("a b")
        for want in ("#finished", "gone.png is not in the vault", "notes/md.md links", "notes/wiki.md links"):
            self.assertIn(want, out)
        self.assertNotIn("fine.md", out)

    def test_refuses_what_is_not_a_plain_note(self):
        for name in ("bookkeeping.md", "2026-12-01.md", "2026-12.md", "wiki/concepts/w.md", "notes/cctv/jobs/j.md",
                     "ledger/2026/12/2026-12-02.md", "notes/archived/old.md"):
            self.put(name, "x")
            before = self.files()
            code, out = self.run_tool("--apply", name)
            self.assertEqual(code, 1, name)
            self.assertIn("BLOCK", out)
            self.assertEqual(self.files(), before, name)
        self.assertEqual(self.run_tool("nope")[0], 1)
        self.assertEqual(self.run_tool()[0], 1)


if __name__ == "__main__":
    unittest.main()
