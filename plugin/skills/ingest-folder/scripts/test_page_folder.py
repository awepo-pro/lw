import base64
import contextlib
import io
import os
import re
import tempfile
import unittest
from pathlib import Path

import page_folder

PNG = b"\x89PNG\r\n\x1a\n" + bytes(range(256))


def b64(data):
    return base64.b64encode(data).decode()


class Folder(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.top = Path(tmp.name)
        self.dir = self.top / "My page"
        self.dir.mkdir()

    def put(self, name, data):
        path = self.dir / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data if isinstance(data, bytes) else data.encode())
        return path

    def run_tool(self, *args):
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = page_folder.main([str(a) for a in args])
        return code, out.getvalue() + err.getvalue()

    def packed(self, *extra):
        code, out = self.run_tool("bundle", self.dir, *extra)
        self.assertEqual(code, 0, out)
        return (self.top / "My page.html").read_bytes().decode()

    # -- packing ------------------------------------------------------------------------------------------------

    def test_images_are_packed_and_the_rest_is_untouched(self):
        self.put("img/a b&c.png", PNG)
        self.put("index.html", "<!doctype html>\r\n<p title='x > y'>café &amp; tea</p>\r\n"
                               "<IMG alt=one SRC='img/a%20b&amp;c.png' data-src=\"img/zz.png\">\r\n<img src=img/plain.png>")
        self.put("img/plain.png", PNG + b"2")
        html = self.packed()
        self.assertEqual(html, "<!doctype html>\r\n<p title='x > y'>café &amp; tea</p>\r\n"
                               f"<IMG alt=one SRC=\"data:image/png;base64,{b64(PNG)}\" data-src=\"img/zz.png\">\r\n"
                               f"<img src=\"data:image/png;base64,{b64(PNG + b'2')}\">")

    def test_stylesheets_scripts_srcset_and_inline_styles(self):
        self.put("index.html", '<link rel="stylesheet" href="css/a.css?v=3"><script src="app.js"></script>'
                               "<style>h1{background:url(bg.png)}</style>"
                               """<div style="background:url('bg.png');font-family:'A'">x</div>"""
                               '<img srcset="bg.png 1x, big.png 2x">')
        self.put("css/a.css", '@import "b.css"; i{background:url("../bg.png")}')
        self.put("css/b.css", "@font-face{src:url(../f.woff2)}")
        self.put("app.js", "document.title='<img src=\"nope.png\">'")
        for name in ("bg.png", "big.png", "f.woff2"):
            self.put(name, PNG + name.encode())
        html = self.packed()
        self.assertIsNone(re.search(r"(bg|big)\.png|app\.js|a\.css", html))
        self.assertIn("font-family:&#x27;A&#x27;", html)  # the closing quote inside a style value survives
        css = base64.b64decode(re.search(r"data:text/css;base64,([^\"]+)", html)[1]).decode()
        inner = base64.b64decode(re.search(r"data:text/css;base64,([^\"]+)", css)[1]).decode()
        self.assertIn(b64(PNG + b"bg.png"), css)
        self.assertIn(f"data:font/woff2;base64,{b64(PNG + b'f.woff2')}", inner)

    def test_text_in_a_script_is_not_a_reference(self):
        self.put("index.html", "<script>x='<img src=\"gone.png\">'</script><p>hi</p>")
        code, out = self.run_tool("check", self.dir)
        self.assertEqual(code, 0, out)
        self.assertTrue(out.startswith("SINGLE"), out)

    def test_web_addresses_stay_and_are_reported(self):
        self.put("a.png", PNG)
        self.put("index.html", '<img src="a.png"><img src="https://example.com/x.png"><img src="//cdn.test/y.png">')
        html = self.packed()
        self.assertIn('src="https://example.com/x.png"', html)
        self.assertIn("network   //cdn.test/y.png", self.run_tool("check", self.dir)[1])

    # -- what must never happen ---------------------------------------------------------------------------------

    def test_nothing_outside_the_folder_is_read(self):
        (self.top / "secret.txt").write_text("TOP-SECRET")
        os.symlink(self.top / "secret.txt", self.dir / "link.png")
        for ref in ("../secret.txt", "%2e%2e/secret.txt", str(self.top / "secret.txt"), "link.png",
                    f"file://{self.top}/secret.txt"):
            with self.subTest(ref=ref):
                self.put("index.html", f'<img src="{ref}">')
                code, out = self.run_tool("check", self.dir)
                self.assertEqual(code, 3, out)
                self.assertIn("leave the folder", out)
                self.run_tool("bundle", self.dir, "--force", "-o", self.top / "forced.html")
                self.assertNotIn(b64(b"TOP-SECRET"), (self.top / "forced.html").read_text())
                (self.top / "forced.html").unlink()

    def test_a_different_output_file_is_not_overwritten(self):
        self.put("a.png", PNG)
        self.put("index.html", '<img src="a.png">')
        (self.top / "My page.html").write_text("mine")
        code, out = self.run_tool("bundle", self.dir)
        self.assertEqual(code, 1, out)
        self.assertEqual((self.top / "My page.html").read_text(), "mine")

    # -- verdicts -----------------------------------------------------------------------------------------------

    def ask(self, why):
        code, out = self.run_tool("bundle", self.dir)
        self.assertEqual(code, 3, out)
        self.assertIn(why, out)
        self.assertFalse((self.top / "My page.html").exists())

    def test_missing_file_asks(self):
        self.put("index.html", '<img src="img/gone.png">')
        self.ask("not there: img/gone.png")

    def test_unused_file_asks_but_system_junk_does_not(self):
        self.put("a.png", PNG)
        self.put(".DS_Store", b"x")
        self.put("index.html", '<img src="a.png">')
        self.assertEqual(self.run_tool("check", self.dir)[0], 0)
        self.put("data.json", "{}")
        self.ask("never used by the page's HTML or CSS")

    def test_linked_pages_ask(self):
        self.put("index.html", '<a href="two.html#x">next</a>')
        self.put("two.html", "<p>two</p>")
        self.ask("it is a site, not one page")

    def test_script_with_local_imports_asks(self):
        self.put("index.html", '<script type="module" src="m.js"></script>')
        self.put("m.js", 'import {a} from "./n.js"')
        self.ask("m.js imports other script files")

    def test_folder_without_a_page(self):
        self.put("notes.md", "# hi")
        code, out = self.run_tool("check", self.dir)
        self.assertEqual(code, 4)
        self.assertTrue(out.startswith("NOT-PAGE"), out)

    def test_several_pages_and_no_index(self):
        self.put("a.html", "<p>a</p>")
        self.put("b.html", "<p>b</p>")
        code, out = self.run_tool("check", self.dir)
        self.assertEqual(code, 1)
        self.assertIn("a.html, b.html", out)

    def test_single_page_passed_by_path(self):
        page = self.put("Saved.html", '<img src="Saved_files/a.png">')
        self.put("Saved_files/a.png", PNG)
        self.put("unrelated.pdf", b"x")
        code, out = self.run_tool("bundle", page)
        self.assertEqual(code, 0, out)
        self.assertIn(b64(PNG), (self.dir / "Saved-packed.html").read_text())

    def test_text_lw_drops_is_listed(self):
        self.put("index.html", "<title>T</title><p>kept</p><div>chip <b>SYN</b></div><figcaption>Fig 1</figcaption>"
                               "<ul><li>kept too</ul><div>after</div>")
        out = self.run_tool("check", self.dir)[1]
        self.assertIn("chip | SYN | Fig 1 | after", out)
        self.assertNotIn("kept", out.split("tables): ")[1])


if __name__ == "__main__":
    unittest.main()
