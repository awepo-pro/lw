#!/usr/bin/env python3
"""Unit tests for skills/lw-cctv/scripts/jobs.py."""

from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from textwrap import dedent

SCRIPT_DIR = Path(__file__).resolve().parent
SCRIPT = SCRIPT_DIR / "jobs.py"
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

import jobs  # noqa: E402


SAMPLE_NAMES = {
    "sites": {
        "Harbour Mall": ["harbor mall", "\u6d77\u6e2f"],
        "Pier 9": [],
    },
    "clients": {
        "Acme": ["acme co"],
    },
}


def _write_file(path: Path, content: str) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(content, encoding="utf-8", newline="\n")
    return path


def _make_job_text(
    *,
    date: str,
    end: str = "null",
    time: str = "null",
    site: str = "Harbour Mall",
    client: str = "Acme",
    kind: str = "service-call",
    amount: str = "500",
    currency: str = "MOP",
    status: str = "pending",
    paid_on: str = "null",
    check: str = "[]",
    notion: str = "null",
    body: str = "Checked cameras.",
) -> str:
    fm = dedent(f"""\
        ---
        type: cctv-job
        date: {date}
        end: {end}
        time: {time}
        site: {site}
        client: {client}
        kind: {kind}
        amount: {amount}
        currency: {currency}
        status: {status}
        paid_on: {paid_on}
        check: {check}
        notion: {notion}
        ---
    """)
    if body:
        return fm + "\n" + body.rstrip("\n") + "\n"
    return fm


def _create_e1_sample(base_dir: Path) -> dict[str, Path]:
    _write_file(base_dir / "names.json", json.dumps(SAMPLE_NAMES, indent=2, ensure_ascii=False) + "\n")
    (base_dir / "sites").mkdir(parents=True, exist_ok=True)
    (base_dir / "media").mkdir(parents=True, exist_ok=True)

    files: dict[str, Path] = {}
    # J1: 2026-01-10 Harbour Mall/Acme 500 pending
    files["J1"] = _write_file(
        base_dir / "jobs" / "2026" / "2026-01-10-harbour-mall-acme.md",
        _make_job_text(
            date="2026-01-10",
            site="Harbour Mall",
            client="Acme",
            amount="500",
            status="pending",
            body="Replaced BNC connector on ch 2.",
        ),
    )
    # J2: 2026-01-20 Harbour Mall/Acme 500 partial
    files["J2"] = _write_file(
        base_dir / "jobs" / "2026" / "2026-01-20-harbour-mall-acme.md",
        _make_job_text(
            date="2026-01-20",
            site="Harbour Mall",
            client="Acme",
            amount="500",
            status="partial",
            body="Pulled new Cat6 run to back corridor.",
        ),
    )
    # J3: 2026-02-01 Pier 9/Acme 700 paid
    files["J3"] = _write_file(
        base_dir / "jobs" / "2026" / "2026-02-01-pier-9-acme.md",
        _make_job_text(
            date="2026-02-01",
            site="Pier 9",
            client="Acme",
            amount="700",
            status="paid",
            paid_on="2026-02-05",
            body="Swapped 4TB NVR drive and verified playback.",
        ),
    )
    # J4: 2026-02-15 Harbour Mall/no client null pending
    files["J4"] = _write_file(
        base_dir / "jobs" / "2026" / "2026-02-15-harbour-mall.md",
        _make_job_text(
            date="2026-02-15",
            site="Harbour Mall",
            client="null",
            amount="null",
            status="pending",
            body="Site survey for loading bay camera.",
        ),
    )
    # J5: 2026-02-20 Pier 9/Acme 250 cancelled
    files["J5"] = _write_file(
        base_dir / "jobs" / "2026" / "2026-02-20-pier-9-acme.md",
        _make_job_text(
            date="2026-02-20",
            site="Pier 9",
            client="Acme",
            amount="250",
            status="cancelled",
            body="Customer rescheduled; cancelled visit.",
        ),
    )
    return files


def _run_cli(
    *args: str,
    stdin_text: str | None = None,
    cwd: Path | None = None,
) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, "-I", str(SCRIPT), *args],
        input=stdin_text,
        cwd=cwd,
        capture_output=True,
        text=True,
        encoding="utf-8",
        check=False,
    )


class TestJobsFrozenE1(unittest.TestCase):
    def test_e1b_unpaid_sample_footer_and_grouping(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)
            res = _run_cli("unpaid", "--dir", str(d))
            self.assertEqual(res.returncode, 0, res.stderr)
            lines = res.stdout.strip().splitlines()
            self.assertEqual(lines[-1], "3 jobs, MOP 1,000.00, 1 without an amount")
            self.assertIn("Harbour Mall", lines[0])
            self.assertNotIn("2026-02-01", res.stdout)
            self.assertNotIn("2026-02-20", res.stdout)

    def test_e1c_list_site_cjk_alias_json_order(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)
            res = _run_cli("list", "--dir", str(d), "--site", "\u6d77\u6e2f", "--json")
            self.assertEqual(res.returncode, 0, res.stderr)
            data = json.loads(res.stdout)
            paths = [row["path"] for row in data]
            self.assertEqual(
                paths,
                [
                    "jobs/2026/2026-02-15-harbour-mall.md",
                    "jobs/2026/2026-01-20-harbour-mall-acme.md",
                    "jobs/2026/2026-01-10-harbour-mall-acme.md",
                ],
            )
            self.assertIsNone(data[0]["amount"])
            self.assertEqual(data[1]["amount"], 500)
            self.assertEqual(data[2]["status"], "pending")

    def test_e1d_check_clean_sample(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)
            res = _run_cli("check", "--dir", str(d))
            self.assertEqual(res.returncode, 0, res.stdout + res.stderr)
            self.assertEqual(res.stdout.strip(), "5 jobs, 0 problems")

    def test_e1e_check_password_in_body_redacted(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            files = _create_e1_sample(d)
            j1 = files["J1"]
            j1.write_text(j1.read_text(encoding="utf-8") + "password: Abcd1234\n", encoding="utf-8")
            res = _run_cli("check", "--dir", str(d))
            self.assertEqual(res.returncode, 1)
            self.assertIn("jobs/2026/2026-01-10-harbour-mall-acme.md:18:", res.stdout)
            self.assertNotIn("Abcd1234", res.stdout)
            self.assertNotIn("Abcd1234", res.stderr)
            self.assertIn("5 jobs, 1 problem", res.stdout)

    def test_e1f_new_twice_canonical_and_suffix(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)
            body = "Replaced dome camera lens.\nTested night vision.\n"
            res1 = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-03-05",
                "--site",
                "harbor mall",
                "--client",
                "ACME",
                "--amount",
                "500",
                stdin_text=body,
            )
            self.assertEqual(res1.returncode, 0, res1.stderr)
            self.assertEqual(res1.stdout.strip(), "jobs/2026/2026-03-05-harbour-mall-acme.md")

            res2 = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-03-05",
                "--site",
                "harbor mall",
                "--client",
                "ACME",
                "--amount",
                "500",
                stdin_text=body,
            )
            self.assertEqual(res2.returncode, 0, res2.stderr)
            self.assertEqual(res2.stdout.strip(), "jobs/2026/2026-03-05-harbour-mall-acme-2.md")

            raw1 = (d / "jobs/2026/2026-03-05-harbour-mall-acme.md").read_bytes()
            self.assertNotIn(b"\r\n", raw1)
            text1 = raw1.decode("utf-8")
            self.assertIn("site: Harbour Mall\n", text1)
            self.assertIn("client: Acme\n", text1)
            self.assertIn("status: pending\n", text1)
            self.assertIn(body, text1)

            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 0, chk.stdout)
            self.assertEqual(chk.stdout.strip(), "7 jobs, 0 problems")

    def test_e1g_new_unknown_site_exits_2_writes_nothing(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)
            before = sorted(p.relative_to(d).as_posix() for p in d.rglob("*"))
            res = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-03-05",
                "--site",
                "Nowhere",
                stdin_text="test\n",
            )
            self.assertEqual(res.returncode, 2)
            self.assertIn("Nowhere", res.stderr)
            self.assertIn("Harbour Mall", res.stderr)
            self.assertIn("Pier 9", res.stderr)
            after = sorted(p.relative_to(d).as_posix() for p in d.rglob("*"))
            self.assertEqual(before, after)

    def test_e1h_obsidian_rewritten_front_matter(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            files = _create_e1_sample(d)
            # Rewrite J1, J2, J4 in Obsidian style: reordered keys, blank nulls,
            # mixed quotes, block lists, extra unknown properties, CRLF endings.
            files["J1"].write_bytes(
                (
                    "---\r\n"
                    "status: pending\r\n"
                    'site: "Harbour Mall"\r\n'
                    "client: 'Acme'\r\n"
                    "date: 2026-01-10\r\n"
                    "end:\r\n"
                    "time: 09:30-11:00\r\n"
                    "amount: 500\r\n"
                    "currency: MOP\r\n"
                    "kind: service-call\r\n"
                    "paid_on:\r\n"
                    "check:\r\n"
                    "notion:\r\n"
                    "type: cctv-job\r\n"
                    "tags:\r\n"
                    "  - cctv\r\n"
                    "---\r\n\r\n"
                    "Replaced BNC connector on ch 2.\r\n"
                ).encode("utf-8")
            )
            files["J2"].write_text(
                dedent("""\
                    ---
                    type: "cctv-job"
                    kind: service-call
                    date: "2026-01-20"
                    site: Harbour Mall
                    client: Acme
                    amount: "500"
                    currency: MOP
                    status: partial
                    check:
                      - amount
                    cssclasses: [wide]
                    ---

                    Pulled new Cat6 run to back corridor.
                """),
                encoding="utf-8",
            )
            files["J4"].write_text(
                dedent("""\
                    ---
                    type: cctv-job
                    date: 2026-02-15
                    end: ~
                    time:
                    site: Harbour Mall
                    client:
                    kind: service-call
                    amount:
                    currency: MOP
                    status: pending
                    paid_on:
                    check: []
                    notion:
                    ---

                    Site survey for loading bay camera.
                """),
                encoding="utf-8",
            )

            res = _run_cli("unpaid", "--dir", str(d))
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual(res.stdout.strip().splitlines()[-1], "3 jobs, MOP 1,000.00, 1 without an amount")

            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 0, chk.stdout)
            self.assertEqual(chk.stdout.strip(), "5 jobs, 0 problems")


class TestJobsEdgeCases(unittest.TestCase):
    def test_cjk_canonical_site_name(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            names = {
                "sites": {"\u6d77\u6e2f\u4e2d\u5fc3": ["\u6d77\u6e2f\u5e97", "Harbour Center"]},
                "clients": {"\u5357\u6e2f\u7269\u696d": ["south prop"]},
            }
            _write_file(d / "names.json", json.dumps(names, ensure_ascii=False))
            res = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-04-01",
                "--site",
                "\u6d77\u6e2f\u5e97",
                "--client",
                "south prop",
                "--amount",
                "880",
                stdin_text="\u66f4\u63db\u93e1\u982d\n",
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            rel = res.stdout.strip()
            self.assertTrue(rel.startswith("jobs/2026/2026-04-01-"))
            self.assertTrue(rel.isascii())

            listed = _run_cli("list", "--dir", str(d), "--site", "\u6d77\u6e2f\u4e2d\u5fc3", "--json")
            self.assertEqual(listed.returncode, 0, listed.stderr)
            rows = json.loads(listed.stdout)
            self.assertEqual(len(rows), 1)
            self.assertEqual(rows[0]["site"], "\u6d77\u6e2f\u4e2d\u5fc3")
            self.assertEqual(rows[0]["client"], "\u5357\u6e2f\u7269\u696d")

            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 0, chk.stdout)

    def test_both_list_styles_flow_and_block(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            _write_file(
                d / "jobs/2026/2026-01-01-harbour-mall.md",
                _make_job_text(
                    date="2026-01-01",
                    site="Harbour Mall",
                    client="null",
                    check='[amount, "site"]',
                ),
            )
            _write_file(
                d / "jobs/2026/2026-01-02-pier-9.md",
                dedent("""\
                    ---
                    type: cctv-job
                    date: 2026-01-02
                    end: null
                    time: null
                    site: Pier 9
                    client: null
                    kind: service-call
                    amount: 300
                    currency: MOP
                    status: pending
                    paid_on: null
                    check:
                      - amount
                      - site
                    notion: null
                    ---
                """),
            )
            _write_file(
                d / "jobs/2026/2026-01-03-pier-9.md",
                dedent("""\
                    ---
                    type: cctv-job
                    date: 2026-01-03
                    end: null
                    time: null
                    site: Pier 9
                    client: null
                    kind: service-call
                    amount: 300
                    currency: MOP
                    status: pending
                    paid_on: null
                    check:
                    - kind
                    notion: null
                    ---
                """),
            )
            res = _run_cli("list", "--dir", str(d), "--json")
            self.assertEqual(res.returncode, 0, res.stderr)
            rows = json.loads(res.stdout)
            self.assertEqual(rows[0]["check"], ["kind"])
            self.assertEqual(rows[1]["check"], ["amount", "site"])
            self.assertEqual(rows[2]["check"], ["amount", "site"])
            self.assertEqual(_run_cli("check", "--dir", str(d)).returncode, 0)

    def test_missing_quotes_on_time_and_strings(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            _write_file(
                d / "jobs/2026/2026-01-12-pier-9-acme.md",
                _make_job_text(
                    date="2026-01-12",
                    time="08:15-10:45",
                    site="Pier 9",
                    client="Acme",
                    amount="420",
                ),
            )
            res = _run_cli("list", "--dir", str(d), "--json")
            self.assertEqual(res.returncode, 0, res.stderr)
            rows = json.loads(res.stdout)
            self.assertEqual(rows[0]["time"], "08:15-10:45")
            self.assertEqual(_run_cli("check", "--dir", str(d)).returncode, 0)

    def test_amount_zero_against_null_and_singular_job(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            _write_file(
                d / "jobs/2026/2026-01-05-pier-9.md",
                _make_job_text(date="2026-01-05", site="Pier 9", client="null", amount="0", status="pending"),
            )
            res_one = _run_cli("list", "--dir", str(d))
            self.assertEqual(res_one.returncode, 0, res_one.stderr)
            self.assertEqual(res_one.stdout.strip().splitlines()[-1], "1 job, MOP 0.00, 0 without an amount")

            _write_file(
                d / "jobs/2026/2026-01-06-pier-9.md",
                _make_job_text(date="2026-01-06", site="Pier 9", client="null", amount="null", status="pending"),
            )
            res_two = _run_cli("list", "--dir", str(d))
            self.assertEqual(res_two.returncode, 0, res_two.stderr)
            self.assertEqual(res_two.stdout.strip().splitlines()[-1], "2 jobs, MOP 0.00, 1 without an amount")

            res_json = _run_cli("list", "--dir", str(d), "--json")
            rows = json.loads(res_json.stdout)
            self.assertIsNone(rows[0]["amount"])
            self.assertEqual(rows[1]["amount"], 0)
            self.assertIsNotNone(rows[1]["amount"])

    def test_decimal_precision_and_thousands_separator(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            _write_file(
                d / "jobs/2026/2026-01-01-pier-9.md",
                _make_job_text(date="2026-01-01", site="Pier 9", client="null", amount="0.10"),
            )
            _write_file(
                d / "jobs/2026/2026-01-02-pier-9.md",
                _make_job_text(date="2026-01-02", site="Pier 9", client="null", amount="0.20"),
            )
            _write_file(
                d / "jobs/2026/2026-01-03-pier-9.md",
                _make_job_text(date="2026-01-03", site="Pier 9", client="null", amount="12345.55"),
            )
            res = _run_cli("list", "--dir", str(d))
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual(res.stdout.strip().splitlines()[-1], "3 jobs, MOP 12,345.85, 0 without an amount")

    def test_date_range_with_end_valid_and_invalid(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            ok = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-03-01",
                "--end",
                "2026-03-04",
                "--site",
                "Pier 9",
                "--kind",
                "project",
                "--amount",
                "4500",
                stdin_text="Installed 8 IP cameras.\n",
            )
            self.assertEqual(ok.returncode, 0, ok.stderr)
            text = (d / ok.stdout.strip()).read_text(encoding="utf-8")
            self.assertIn("date: 2026-03-01\n", text)
            self.assertIn("end: 2026-03-04\n", text)
            self.assertIn("kind: project\n", text)
            self.assertEqual(_run_cli("check", "--dir", str(d)).returncode, 0)

            bad = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-03-10",
                "--end",
                "2026-03-05",
                "--site",
                "Pier 9",
                stdin_text="",
            )
            self.assertEqual(bad.returncode, 2)

            _write_file(
                d / "jobs/2026/2026-03-10-pier-9.md",
                _make_job_text(date="2026-03-10", end="2026-03-05", site="Pier 9", client="null"),
            )
            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 1)
            self.assertIn("before date", chk.stdout)

    def test_duplicate_notion_ids(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            nid = "0123456789abcdef0123456789abcdef"
            _write_file(
                d / "jobs/2026/2026-01-01-pier-9.md",
                _make_job_text(date="2026-01-01", site="Pier 9", client="null", notion=nid),
            )
            _write_file(
                d / "jobs/2026/2026-01-02-pier-9.md",
                _make_job_text(date="2026-01-02", site="Pier 9", client="null", notion=nid.upper()),
            )
            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 1)
            self.assertIn("duplicate notion id", chk.stdout)
            self.assertIn("2026-01-02-pier-9.md:14:", chk.stdout)

    def test_missing_and_present_embedded_media(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            _write_file(d / "media/2026/2026-01-10-pier-9-01.jpg", "fakejpg")
            _write_file(d / "jobs/2026/local-sketch.png", "fakepng")
            _write_file(
                d / "jobs/2026/2026-01-10-pier-9.md",
                _make_job_text(
                    date="2026-01-10",
                    site="Pier 9",
                    client="null",
                    body=(
                        "![[2026-01-10-pier-9-01.jpg|600]]\n"
                        "![[local-sketch.png]]\n"
                        "![[missing-shot.jpg]]\n"
                    ),
                ),
            )
            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 1)
            self.assertIn("missing embedded media: missing-shot.jpg", chk.stdout)
            self.assertIn("1 job, 1 problem", chk.stdout)
            self.assertNotIn("2026-01-10-pier-9-01.jpg", chk.stdout)
            self.assertNotIn("local-sketch.png", chk.stdout)

    def test_stem_mismatch_and_wrong_year_folder(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            _write_file(
                d / "jobs/2026/2026-01-10-wrong-name.md",
                _make_job_text(date="2026-01-10", site="Pier 9", client="Acme"),
            )
            _write_file(
                d / "jobs/2025/2026-01-11-pier-9.md",
                _make_job_text(date="2026-01-11", site="Pier 9", client="null"),
            )
            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 1)
            self.assertIn("2026-01-10-wrong-name.md:0: file stem", chk.stdout)
            self.assertIn("2026-01-11-pier-9.md:0: expected path under jobs/2026/", chk.stdout)

    def test_broken_file_in_list_warns_and_continues(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)
            _write_file(d / "jobs/2026/2026-02-28-broken.md", "No front matter at all!\n")
            res = _run_cli("list", "--dir", str(d))
            self.assertEqual(res.returncode, 0)
            self.assertIn("warning: jobs/2026/2026-02-28-broken.md:", res.stderr)
            self.assertEqual(res.stdout.strip().splitlines()[-1], "5 jobs, MOP 1,950.00, 1 without an amount")

            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 1)
            self.assertIn("jobs/2026/2026-02-28-broken.md:1:", chk.stdout)

    def test_password_variants_and_safe_exclusions(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            _write_file(
                d / "jobs/2026/2026-01-10-pier-9.md",
                _make_job_text(
                    date="2026-01-10",
                    site="Pier 9",
                    client="null",
                    body=(
                        'login: see "Pier 9 NVR"\n'
                        'password: see "Pier 9 NVR"\n'
                        "[password removed, see password manager]\n"
                        "Reset NVR password on camera 3.\n"
                        "8-pin connector replaced.\n"
                    ),
                ),
            )
            self.assertEqual(_run_cli("check", "--dir", str(d)).returncode, 0)

            leaks = [
                ("PIN 0482", "0482"),
                ("master code: 9988", "9988"),
                ("pw=Secret77", "Secret77"),
                ("passcode - 4321", "4321"),
                ("\u5bc6\u78bc\uff1a123456", "123456"),
                ("\u5bc6\u78018888", "8888"),
                ("passwd: root99", "root99"),
            ]
            for line, secret in leaks:
                _write_file(d / "sites/pier-9.md", f"# Pier 9\n\n{line}\n")
                chk = _run_cli("check", "--dir", str(d))
                self.assertEqual(chk.returncode, 1, f"expected failure for {line!r}")
                self.assertIn("sites/pier-9.md:3:", chk.stdout)
                self.assertNotIn(secret, chk.stdout)
                self.assertNotIn(secret, chk.stderr)

    def test_list_filters_client_status_dates_and_text(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)

            by_client = _run_cli("list", "--dir", str(d), "--client", "acme co", "--json")
            self.assertEqual(by_client.returncode, 0, by_client.stderr)
            self.assertEqual(len(json.loads(by_client.stdout)), 4)

            by_status = _run_cli("list", "--dir", str(d), "--status", "paid,cancelled", "--json")
            self.assertEqual(by_status.returncode, 0, by_status.stderr)
            self.assertEqual([r["status"] for r in json.loads(by_status.stdout)], ["cancelled", "paid"])

            by_dates = _run_cli(
                "list", "--dir", str(d), "--since", "2026-01-15", "--until", "2026-02-15", "--json"
            )
            self.assertEqual(by_dates.returncode, 0, by_dates.stderr)
            self.assertEqual(
                [r["date"] for r in json.loads(by_dates.stdout)],
                ["2026-02-15", "2026-02-01", "2026-01-20"],
            )

            by_body = _run_cli("list", "--dir", str(d), "--text", "cat6", "--json")
            self.assertEqual(len(json.loads(by_body.stdout)), 1)
            self.assertEqual(json.loads(by_body.stdout)[0]["date"], "2026-01-20")

            by_fm = _run_cli("list", "--dir", str(d), "--text", "CANCELLED", "--json")
            self.assertEqual(len(json.loads(by_fm.stdout)), 1)
            self.assertEqual(json.loads(by_fm.stdout)[0]["date"], "2026-02-20")

    def test_list_unknown_site_and_client_exit_2(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)
            r1 = _run_cli("list", "--dir", str(d), "--site", "Ghost Shop")
            self.assertEqual(r1.returncode, 2)
            self.assertIn("Harbour Mall", r1.stderr)
            self.assertIn("Pier 9", r1.stderr)

            r2 = _run_cli("list", "--dir", str(d), "--client", "No Corp")
            self.assertEqual(r2.returncode, 2)
            self.assertIn("Acme", r2.stderr)

    def test_new_no_site_with_time_and_project(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            res = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-05-01",
                "--time",
                "09:00-11:30",
                "--no-site",
                "--kind",
                "project",
                stdin_text="Bench testing NVR firmware.\n",
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual(res.stdout.strip(), "jobs/2026/2026-05-01-unknown-site.md")
            text = (d / res.stdout.strip()).read_text(encoding="utf-8")
            self.assertIn("site: null\n", text)
            self.assertIn('time: "09:00-11:30"\n', text)
            self.assertIn("amount: null\n", text)
            self.assertEqual(_run_cli("check", "--dir", str(d)).returncode, 0)

    def test_same_date_sorts_by_filename_descending(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            _write_file(
                d / "jobs/2026/2026-03-05-harbour-mall.md",
                _make_job_text(date="2026-03-05", site="Harbour Mall", client="null"),
            )
            _write_file(
                d / "jobs/2026/2026-03-05-pier-9.md",
                _make_job_text(date="2026-03-05", site="Pier 9", client="null"),
            )
            res = _run_cli("list", "--dir", str(d), "--json")
            paths = [r["path"] for r in json.loads(res.stdout)]
            self.assertEqual(
                paths,
                [
                    "jobs/2026/2026-03-05-pier-9.md",
                    "jobs/2026/2026-03-05-harbour-mall.md",
                ],
            )

    def test_unpaid_json_and_empty_dir(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)
            res = _run_cli("unpaid", "--dir", str(d), "--json")
            self.assertEqual(res.returncode, 0, res.stderr)
            rows = json.loads(res.stdout)
            self.assertEqual(len(rows), 3)
            self.assertNotIn("without an amount", res.stdout)

            empty = Path(tmp) / "empty"
            empty.mkdir()
            _write_file(empty / "names.json", json.dumps(SAMPLE_NAMES))
            r_empty = _run_cli("unpaid", "--dir", str(empty))
            self.assertEqual(r_empty.returncode, 0)
            self.assertEqual(r_empty.stdout.strip(), "0 jobs, MOP 0.00, 0 without an amount")

    def test_runs_from_arbitrary_cwd(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            other_cwd = Path(tmp) / "elsewhere"
            other_cwd.mkdir()
            _create_e1_sample(d)
            res = _run_cli("unpaid", "--dir", str(d), cwd=other_cwd)
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual(res.stdout.strip().splitlines()[-1], "3 jobs, MOP 1,000.00, 1 without an amount")

    def test_check_non_canonical_and_unknown_site_in_front_matter(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            _write_file(
                d / "jobs/2026/2026-01-10-harbor-mall.md",
                _make_job_text(date="2026-01-10", site="harbor mall", client="null"),
            )
            _write_file(
                d / "jobs/2026/2026-01-11-nowhere.md",
                _make_job_text(date="2026-01-11", site="Nowhere", client="null"),
            )
            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 1)
            self.assertIn('use "Harbour Mall"', chk.stdout)
            self.assertIn('site "Nowhere" not in names.json', chk.stdout)

    def test_check_site_note_missing_media(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _create_e1_sample(d)
            _write_file(d / "sites/harbour-mall.md", "# Harbour Mall\n\n![[rack-photo.jpg]]\n")
            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 1)
            self.assertIn("sites/harbour-mall.md:3: missing embedded media: rack-photo.jpg", chk.stdout)

    def test_slugify_helper(self) -> None:
        self.assertEqual(jobs.slugify("Harbour Mall"), "harbour-mall")
        self.assertEqual(jobs.slugify("Pier 9"), "pier-9")
        self.assertEqual(jobs.slugify("  Shop A & B! "), "shop-a-b")
        cjk_slug = jobs.slugify("\u6d77\u6e2f\u4e2d\u5fc3")
        self.assertTrue(cjk_slug.isascii() and len(cjk_slug) > 0)

    def test_new_rejects_password_before_writing_anything(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            before = sorted(p.relative_to(d).as_posix() for p in d.rglob("*"))
            body = "Checked NVR channels 1-8.\npassword: swordfish\nDone.\n"
            res = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-06-10",
                "--site",
                "Harbour Mall",
                "--client",
                "Acme",
                stdin_text=body,
            )
            self.assertEqual(res.returncode, 2)
            self.assertEqual(res.stdout, "")
            self.assertIn("2", res.stderr)
            self.assertIn("password manager", res.stderr.lower())
            self.assertIn('login: see "<entry name>"', res.stderr)
            self.assertNotIn("swordfish", res.stderr)
            self.assertNotIn("swordfish", res.stdout)
            self.assertFalse((d / "jobs").exists())
            self.assertFalse((d / "jobs" / "2026").exists())
            after = sorted(p.relative_to(d).as_posix() for p in d.rglob("*"))
            self.assertEqual(before, after)

    def test_new_rejects_multiple_password_lines_and_allows_clean_body(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            bad_body = (
                "Line 1 ok\n"
                "login: admin / swordfish\n"
                "Line 3 ok\n"
                "user admin pass swordfish1\n"
            )
            bad = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-06-11",
                "--site",
                "Pier 9",
                stdin_text=bad_body,
            )
            self.assertEqual(bad.returncode, 2)
            self.assertIn("line 2", bad.stderr.lower())
            self.assertIn("line 4", bad.stderr.lower())
            self.assertIn('login: see "<entry name>"', bad.stderr)
            self.assertNotIn("swordfish", bad.stderr)
            self.assertNotIn("swordfish1", bad.stderr)
            self.assertFalse((d / "jobs").exists())

            clean_body = (
                'login: see "Harbour Mall NVR"\n'
                "reset NVR password on camera 3\n"
                "password changed by the manager\n"
                "[password removed, see password manager]\n"
                "8-pin connector\n"
                "add user and password in both Main and remote\n"
                "\u5bc6\u78bc\u5df2\u7531\u7d93\u7406\u66f4\u6539\n"
            )
            ok = _run_cli(
                "new",
                "--dir",
                str(d),
                "--date",
                "2026-06-11",
                "--site",
                "Harbour Mall",
                stdin_text=clean_body,
            )
            self.assertEqual(ok.returncode, 0, ok.stderr)
            self.assertEqual(ok.stdout.strip(), "jobs/2026/2026-06-11-harbour-mall.md")
            self.assertEqual(_run_cli("check", "--dir", str(d)).returncode, 0)

    def test_password_scanner_non_digit_and_structured_hits(self) -> None:
        hit_cases = [
            ("password: swordfish", "swordfish"),
            ("password\uff1aswordfish", "swordfish"),
            ("password=swordfish", "swordfish"),
            ("password: swordfish.", "swordfish"),
            ("password: swordfish, changed today", "swordfish"),
            ("(password: swordfish)", "swordfish"),
            ("password: swordfish\uff0c\u5df2\u66f4\u65b0", "swordfish"),
            ("\u5bc6\u78bc swordfish", "swordfish"),
            ("\u5bc6\u7801 swordfish", "swordfish"),
            ("\u5bc6\u78bc swordfish.", "swordfish"),
            ("\u5bc6\u7801 swordfish, ok", "swordfish"),
            ("\u5bc6\u78bc\uff1aswordfish", "swordfish"),
            ("\u5bc6\u7801=swordfish", "swordfish"),
            ("old password: swordfish", "swordfish"),
            ("new password: hunter", "hunter"),
            ("old password:", None),
            ("new password:", None),
            ("login: admin / swordfish", "swordfish"),
            ("login: admin/swordfish", "swordfish"),
            ("user admin pass swordfish1", "swordfish1"),
            ("user admin pass swordfish", "swordfish"),
            ("pass: swordfish", "swordfish"),
            ("old password: `[password removed, see password manager]` new password: swordfish", "swordfish"),
            ("\u5bc6\u78bc\u662f hello1234", "hello1234"),
            ("\u5bc6\u7801\u662f hello1234", "hello1234"),
            ("\u5bc6\u78bc\u4fc2swordfish", "swordfish"),
            ("\u5bc6\u7801\u4fc2swordfish", "swordfish"),
            ("\u5bc6\u7801\u4e3aswordfish", "swordfish"),
            ("\u5bc6\u78bc\u70ba swordfish", "swordfish"),
            ("\u5bc6\u78bc \u53eb swordfish", "swordfish"),
            ("installer code 5555", "5555"),
            ("alarm code: 4821", "4821"),
            ("user code 1234", "1234"),
            ("access code: 9876", "9876"),
            ("door code 2468", "2468"),
            ("security code: 7788", "7788"),
            ("duress code 4321", "4321"),
        ]
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            for line, secret in hit_cases:
                with self.subTest(line=line):
                    self.assertTrue(jobs._line_has_password(line), f"expected hit for {line!r}")
                    _write_file(d / "sites/harbour-mall.md", f"# Harbour Mall\n\n{line}\n")
                    chk = _run_cli("check", "--dir", str(d))
                    self.assertEqual(chk.returncode, 1, f"expected check failure for {line!r}")
                    self.assertIn("sites/harbour-mall.md:3:", chk.stdout)
                    if secret is not None:
                        self.assertNotIn(secret, chk.stdout)
                        self.assertNotIn(secret, chk.stderr)

    def test_password_scanner_clean_lines(self) -> None:
        clean_lines = [
            "reset NVR password on camera 3",
            "password changed by the manager",
            'login: see "Harbour Mall NVR"',
            "[password removed, see password manager]",
            "8-pin connector",
            "add user and password in both Main and remote",
            "\u5bc6\u78bc\u5df2\u7531\u7d93\u7406\u66f4\u6539",
            "\u5bc6\u78bc \u5df2\u7531\u7d93\u7406\u66f4\u6539",
            "\u5bc6\u7801\uff1a\u5ba2\u6237\u5df2\u4fee\u6539",
            "\u5bc6\u7801\u5df2\u7ecf\u57283\u53f7\u955c\u5934\u91cd\u7f6e",
            'old password: see "Harbour Mall NVR"',
            "old password: [password removed, see password manager]",
            "new password: [password removed, see password manager]",
            "password: changed by the manager",
            "password: abc",
            "password: abc.",
            "pass 3 cables through conduit",
            "login to camera 3 failed",
            "old password: `[password removed, see password manager]`",
            'new password: "[password removed, see password manager]"',
            "password `[password removed, see password manager]`",
            "\u5bc6\u78bc `[password removed, see password manager]`",
            'login: `see "Harbour Mall NVR"`',
            'login: `see "Pier 9 NVR"`',
            "\u5bc6\u78bc\u4fc2\u7d93\u7406\u6539\u5497",
            "\u5bc6\u7801\u4fc2 \u7531\u5ba2\u6237\u4fdd\u7ba1",
            "use the installer code to look it up",
            "master code, \u7528 installer code \u67e5\u770b",
            "changed the alarm code",
            "error code 5555",
        ]
        with tempfile.TemporaryDirectory() as tmp:
            d = Path(tmp) / "cctv"
            _write_file(d / "names.json", json.dumps(SAMPLE_NAMES))
            for line in clean_lines:
                with self.subTest(line=line):
                    self.assertFalse(jobs._line_has_password(line), f"expected clean for {line!r}")
            _write_file(d / "sites/harbour-mall.md", "# Harbour Mall\n\n" + "\n".join(clean_lines) + "\n")
            chk = _run_cli("check", "--dir", str(d))
            self.assertEqual(chk.returncode, 0, chk.stdout + chk.stderr)


if __name__ == "__main__":
    unittest.main()
