#!/usr/bin/env python3
"""Check a saved web page that comes as a folder (index.html + img/ ...), and pack it into one HTML file.

  check  <folder | page.html>              read-only report; the first line is the VERDICT
  bundle <folder | page.html> [-o OUT]     write one self-contained page: every local file the page uses becomes a
                                           data: URI inside it. Default OUT: <folder>.html beside the folder.

Verdicts (first line of `check`, and the exit code of both commands):
  0 PACK      local files can be packed into the page without loss   -> bundle it
  0 SINGLE    the page uses no local file: it is already one file     -> nothing to bundle
  3 ASK       packing would lose something; each reason is listed     -> decide, or `bundle --force` after the user agreed
  4 NOT-PAGE  the folder has no page (no .html)                        -> not for this tool
  1           error (message on stderr)

Safety: the page is untrusted input. A reference that leaves the folder (../, absolute path, symlink) is never read.
The source folder is never changed. `bundle` decodes its own output and compares every embedded file by sha256 before
it reports success, and never overwrites a different file. Standard library only: run with `python3 -I`.
"""
import argparse
import base64
import hashlib
import html
import mimetypes
import os
import re
import sys
from html.parser import HTMLParser
from pathlib import Path
from urllib.parse import unquote, urlsplit

JUNK = {".ds_store", "thumbs.db", "desktop.ini"}
MIME = {".js": "text/javascript", ".mjs": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml",
        ".webp": "image/webp", ".avif": "image/avif", ".woff": "font/woff", ".woff2": "font/woff2",
        ".ttf": "font/ttf", ".otf": "font/otf", ".ico": "image/x-icon", ".json": "application/json"}
# tag -> attributes whose value is a file the page loads (a plain <a href> is a link, handled apart)
LOADS = {"img": ("src", "srcset"), "source": ("src", "srcset"), "video": ("src", "poster"), "audio": ("src",),
         "track": ("src",), "script": ("src",), "input": ("src",), "embed": ("src",), "object": ("data",),
         "iframe": ("src",), "image": ("href", "xlink:href"), "use": ("href", "xlink:href")}
LINK_RELS = {"stylesheet", "icon", "apple-touch-icon", "mask-icon", "preload", "modulepreload", "manifest"}
# the blocks lw's HTML extractor keeps, and the subtrees it drops (internal/extract/html.go)
LW_KEEPS = {"h1", "h2", "h3", "h4", "h5", "h6", "p", "pre", "ul", "ol", "table"}
LW_DROPS = {"script", "style", "nav", "footer", "aside", "head"}
VOID = {"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr"}
ATTR = re.compile(r"""([^\s=/>"']+)(?:(\s*=\s*)("[^"]*"|'[^']*'|[^\s>]+))?""")
CSS_REF = re.compile(r"""url\(\s*(?:"([^"]*)"|'([^']*)'|([^)"'\s]+))\s*\)|@import\s+(?:"([^"]*)"|'([^']*)')""", re.I)
MODULE_IMPORT = re.compile(r"""(?:\bfrom|\bimport)\s*\(?\s*["'](\.{0,2}/[^"']+)["']""")


class Stop(Exception):
    """An error for the user; nothing was written."""


def sha(data):
    return hashlib.sha256(data).hexdigest()


def value(raw):
    """An attribute value as the browser reads it: its own quotes off, entities decoded."""
    raw = raw or ""
    return html.unescape(raw[1:-1] if raw[:1] in ("'", '"') else raw)


def is_junk(rel):
    return rel.name.lower() in JUNK or rel.name.startswith("._") or "__MACOSX" in rel.parts


class Page:
    """One page, the local files it uses, and everything that would be lost by packing it."""

    def __init__(self, target):
        target = Path(os.path.abspath(target))
        if not target.exists():
            raise Stop(f"{target} does not exist")
        self.folder = target if target.is_dir() else None
        self.root = (target if target.is_dir() else target.parent).resolve()
        self.used, self.missing, self.outside, self.remote, self.links = {}, [], [], [], []
        self.reasons, self.unused, self.junk, self.path = [], [], [], None
        if self.folder:
            files = sorted(p.relative_to(self.root) for p in self.root.rglob("*") if p.is_file() or p.is_symlink())
            self.junk = [f for f in files if is_junk(f)]
            self.files = [f for f in files if not is_junk(f)]
            self.path = self.pick_entry()
        else:
            if target.suffix.lower() not in (".html", ".htm"):
                raise Stop(f"{target} is not a folder or an .html file")
            self.files, self.path = [], target.resolve()
        if not self.path:
            return
        self.raw = self.path.read_bytes()
        if self.raw[:2] in (b"\xff\xfe", b"\xfe\xff"):
            raise Stop(f"{self.path} is UTF-16; save it as UTF-8 first")
        self.packed = self.pack()
        self.judge()

    def pick_entry(self):
        pages = [f for f in self.files if f.suffix.lower() in (".html", ".htm")]
        top = [f for f in pages if len(f.parts) == 1]
        index = [f for f in top if f.stem.lower() == "index"]
        if not pages:
            return None
        if len(index) != 1 and len(top) != 1:
            raise Stop("cannot tell which page is the main one; pass it by path. Pages: "
                       + ", ".join(str(f) for f in pages))
        return self.root / (index[0] if len(index) == 1 else top[0])

    # -- reading references -------------------------------------------------------------------------------------

    def local(self, ref, base):
        """The file a reference names, or None when it is not a readable file inside the folder (and why is recorded)."""
        ref = ref.strip()
        if not ref or ref.startswith("#"):
            return None
        try:
            parts = urlsplit(ref)
        except ValueError:
            self.note(self.missing, ref)
            return None
        if parts.scheme.lower() in ("data", "blob", "javascript", "mailto", "tel", "about"):
            return None
        if parts.scheme or parts.netloc:
            self.note(self.outside if parts.scheme.lower() == "file" else self.remote, ref)
            return None
        path = unquote(parts.path)
        if not path:
            return None
        full = Path(os.path.realpath(base / path))
        if path.startswith("/") or not full.is_relative_to(self.root):
            self.note(self.outside, ref)
            return None
        if not full.is_file():
            self.note(self.missing, ref)
            return None
        return full

    @staticmethod
    def note(where, item):
        if item not in where:
            where.append(item)

    def uri(self, ref, base, seen=()):
        """data: URI for a local reference, or None to leave the reference as it is."""
        full = self.local(ref, base)
        if full is None:
            return None
        data = full.read_bytes()
        ext = full.suffix.lower()
        if ext == ".css":
            if full in seen:
                return None  # a stylesheet that imports itself
            data = self.css(data.decode("utf-8", "surrogateescape"), full.parent, (*seen, full)).encode(
                "utf-8", "surrogateescape")
        elif ext in (".js", ".mjs") and MODULE_IMPORT.search(data.decode("utf-8", "replace")):
            self.note(self.reasons, f"{full.relative_to(self.root)} imports other script files; a packed script cannot")
        mime = MIME.get(ext) or mimetypes.guess_type(full.name)[0] or "application/octet-stream"
        self.used[full] = sha(data)
        frag = urlsplit(ref.strip()).fragment
        return f"data:{mime};base64,{base64.b64encode(data).decode()}" + (f"#{frag}" if frag else "")

    def css(self, text, base, seen=()):
        def sub(m):
            ref = next(g for g in m.groups() if g is not None)
            new = self.uri(ref, base, seen)
            if new is None:
                return m.group(0)
            return f'@import "{new}"' if m.group(0).lower().startswith("@import") else f'url("{new}")'
        return CSS_REF.sub(sub, text)

    def srcset(self, value, base):
        if "data:" in value:
            return value
        out = []
        for cand in value.split(","):
            bits = cand.split()
            if bits:
                out.append(" ".join([self.uri(bits[0], base) or bits[0], *bits[1:]]))
        return ", ".join(out)

    def tag(self, name, text, base):
        """The start tag with its local file references replaced; unchanged text when there are none."""
        head = re.match(r"<[^\s/>]+", text).end()
        attrs = {m[1].lower(): value(m[3]) for m in ATTR.finditer(text, head)}
        wanted = set(LOADS.get(name, ()))
        if name == "link" and LINK_RELS & set(attrs.get("rel", "").lower().split()):
            wanted.add("href")
        if name in ("a", "area") and attrs.get("href"):
            full = self.local_link(attrs["href"], base)
            if full:
                self.note(self.links, str(full.relative_to(self.root)))
        if name == "iframe" and self.local_link(attrs.get("src", ""), base):
            self.note(self.reasons, f"it shows another local page in a frame: {attrs['src']}")
            wanted.discard("src")
        if name == "base" and attrs.get("href"):
            self.note(self.reasons, f"<base href={attrs['href']}> changes what every reference means")
        if name == "meta" and attrs.get("http-equiv", "").lower() == "content-security-policy":
            self.note(self.reasons, "it has a Content-Security-Policy, which can block packed files")

        def sub(m):
            key = m[1].lower()
            if not m[3] or (key not in wanted and key != "style"):
                return m.group(0)
            old = value(m[3])
            if key == "style":
                new = self.css(old, base)
            elif key == "srcset":
                new = self.srcset(old, base)
            else:
                new = self.uri(old, base) or old
            return m.group(0) if new == old else f'{m[1]}{m[2]}"{html.escape(new)}"'
        return text[:head] + ATTR.sub(sub, text[head:])

    def local_link(self, ref, base):
        parts = urlsplit(ref)
        if parts.scheme or parts.netloc or not parts.path:
            return None
        full = Path(os.path.realpath(base / unquote(parts.path)))
        return full if full.is_relative_to(self.root) and full.is_file() and full != self.path else None

    def pack(self):
        text = self.raw.decode("utf-8", "surrogateescape")
        scan = Scan(text)
        out, pos, base = [], 0, self.path.parent
        for start, end, name in scan.edits:
            old = text[start:end]
            new = self.css(old, base) if name == "#style" else self.tag(name, old, base)
            out += [text[pos:start], new]
            pos = end
        out.append(text[pos:])
        self.lost, self.words, self.images = scan.lost, scan.words, scan.images
        return "".join(out).encode("utf-8", "surrogateescape")

    # -- the verdict --------------------------------------------------------------------------------------------

    def judge(self):
        if self.folder:
            used = {f.relative_to(self.root) for f in self.used} | {self.path.relative_to(self.root)}
            self.unused = [str(f) for f in self.files if f not in used]
        for items, why in ((self.missing, "files the page uses are not there"),
                           (self.outside, "references leave the folder and were not read"),
                           (self.links, "the page links to other local files, so it is a site, not one page"),
                           (self.unused, "files in the folder are never used by the page's HTML or CSS (a script may "
                                         "load them, or they are extras)")):
            if items:
                self.reasons.append(f"{why}: {', '.join(items)}")
        self.verdict = "ASK" if self.reasons else "PACK" if self.used else "SINGLE"

    def report(self):
        if not self.path:
            kinds = sorted({f.suffix.lower() or f.name for f in self.files})
            print(f"NOT-PAGE  no .html in {self.root} ({len(self.files)} files: {' '.join(kinds) or 'empty'})")
            return 4
        print(f"{self.verdict:8}  {self.path}")
        for r in self.reasons:
            print(f"  reason    {r}")
        for f in sorted(self.used):
            print(f"  packs     {f.relative_to(self.root)}  ({f.stat().st_size / 1024:.0f} KB)")
        for r in self.remote:
            print(f"  network   {r}  (stays a web address: needs a connection when the page is opened)")
        for j in self.junk:
            print(f"  ignored   {j}")
        print(f"  text      {self.words} characters of visible text, {self.images} image(s)")
        if self.lost:
            print(f"  not in lw's text (lw keeps only headings, paragraphs, lists, code and tables): {' | '.join(self.lost)}")
        return 3 if self.verdict == "ASK" else 0


class Scan(HTMLParser):
    """Offsets of every start tag and <style> body, plus the visible text that lw's extractor will not keep."""

    def __init__(self, text):
        super().__init__(convert_charrefs=True)
        self.text, self.edits, self.stack, self.lost, self.words, self.images = text, [], [], [], 0, 0
        self.starts = [0] + [m.end() for m in re.finditer("\n", text)]
        self.style_at, self.last = None, None
        self.feed(text)
        self.close()

    def here(self):
        line, col = self.getpos()
        return self.starts[line - 1] + col

    def handle_starttag(self, tag, attrs):
        at, raw = self.here(), self.get_starttag_text()
        if self.text[at:at + len(raw)] != raw:
            raise Stop(f"lost track of the page at character {at}; pack it by hand")
        self.edits.append((at, at + len(raw), tag))
        if tag == "img":
            self.images += 1
        if tag not in VOID:
            self.stack.append(tag)
        if tag == "style":
            self.style_at = at + len(raw)

    def handle_startendtag(self, tag, attrs):
        self.handle_starttag(tag, attrs)
        if tag not in VOID and self.stack and self.stack[-1] == tag and tag in ("image", "use", "path", "rect", "circle"):
            self.stack.pop()  # SVG elements may close themselves; HTML ones may not

    def handle_endtag(self, tag):
        if tag == "style" and self.style_at is not None:
            self.edits.append((self.style_at, self.here(), "#style"))
            self.style_at = None
        if tag in self.stack:
            while self.stack.pop() != tag:
                pass

    def handle_data(self, data):
        data = " ".join(data.split())
        inside = set(self.stack)
        if not data or inside & {"script", "style", "head", "title"}:
            return
        self.words += len(data)
        if not inside & LW_KEEPS or inside & LW_DROPS:
            self.lost.append(data)


def verify(page, packed):
    """Re-read the packed page from its own bytes: every file used must be in it, byte for byte."""
    found, todo = set(), [packed]
    while todo:  # a packed stylesheet holds its own data: URIs
        for m in re.finditer(rb"data:([\w.+/-]*);base64,([A-Za-z0-9+/=]+)", todo.pop()):
            data = base64.b64decode(m[2])
            found.add(sha(data))
            if m[1] == b"text/css":
                todo.append(data)
    gone = [str(f.relative_to(page.root)) for f, digest in page.used.items() if digest not in found]
    if gone:
        raise Stop(f"self-check failed, not in the packed page: {', '.join(gone)}; nothing written")


def bundle(page, out, force):
    if page.verdict == "SINGLE":
        print(f"nothing to pack: use {page.path} as it is")
        return 0
    if page.verdict == "ASK" and not force:
        print("nothing written: settle the reasons above, or pass --force once the user accepts them")
        return 3
    out = Path(os.path.abspath(out or f"{page.folder or page.path.with_suffix('')}{'' if page.folder else '-packed'}.html"))
    verify(page, page.packed)
    if out.exists() and out.read_bytes() != page.packed:
        raise Stop(f"{out} exists with different content; pass another -o")
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_bytes(page.packed)
    print(f"packed    {len(page.used)} file(s), each checked byte for byte; {len(page.packed) / 1024:.0f} KB")
    print(f"sha256    {sha(page.packed)}")
    print(f"FINAL\t{out}")
    return 0


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("command", choices=("check", "bundle"))
    ap.add_argument("target", help="the folder, or the page inside it")
    ap.add_argument("-o", "--out", help="bundle: where to write the packed page")
    ap.add_argument("--force", action="store_true", help="bundle: pack although the verdict is ASK")
    args = ap.parse_args(argv)
    try:
        page = Page(args.target)
        code = page.report()
        return code if args.command == "check" or code == 4 else bundle(page, args.out, args.force)
    except (Stop, OSError) as err:
        print(f"error: {err}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
