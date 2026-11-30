import unittest
from build_review import BuildError, parse_book


class TestBuildReviewCurrency(unittest.TestCase):
    def test_worked_example_37315_usd(self):
        text = """currency = MOP
USD = 8.05
2026-11-28, 373.15 USD (security+ voucher) #course [[2026-11-28]]
"""
        entries, rules, cur = parse_book(text)
        self.assertEqual(cur, "MOP")
        self.assertEqual(len(entries), 1)
        e = entries[0]
        self.assertEqual(e["date"], "2026-11-28")
        self.assertEqual(e["month"], "2026-11")
        self.assertEqual(e["cents"], 300386)
        self.assertEqual(e["cat"], "course")
        self.assertEqual(e["note"], "security+ voucher")
        self.assertEqual(e["orig"], "USD 373.15 @8.05")

    def test_worked_example_item_rate(self):
        text = """currency = MOP
2026-11-28, 10 USD @8.1
"""
        entries, rules, cur = parse_book(text)
        self.assertEqual(len(entries), 1)
        e = entries[0]
        self.assertEqual(e["cents"], 8100)
        self.assertEqual(e["orig"], "USD 10 @8.1")

    def test_worked_example_rounding_half_up(self):
        text = """currency = MOP
USD = 0.5
2026-11-28, 0.01 USD
"""
        entries, rules, cur = parse_book(text)
        self.assertEqual(len(entries), 1)
        e = entries[0]
        self.assertEqual(e["cents"], 1)
        self.assertEqual(e["orig"], "USD 0.01 @0.5")

    def test_item_rate_overrides_file_rate(self):
        text = """currency = MOP
USD = 8.05
2026-11-28, 10 USD @8.1
"""
        entries, rules, cur = parse_book(text)
        self.assertEqual(len(entries), 1)
        e = entries[0]
        self.assertEqual(e["cents"], 8100)
        self.assertEqual(e["orig"], "USD 10 @8.1")

    def test_last_directive_wins(self):
        text = """currency = MOP
USD = 8.00
USD = 8.05
2026-11-28, 373.15 USD (security+ voucher) #course
"""
        entries, rules, cur = parse_book(text)
        self.assertEqual(len(entries), 1)
        e = entries[0]
        self.assertEqual(e["cents"], 300386)
        self.assertEqual(e["orig"], "USD 373.15 @8.05")

    def test_parentheses_note_not_currency(self):
        text = """currency = MOP
2026-11-28, 10 (usd (x))
"""
        entries, rules, cur = parse_book(text)
        self.assertEqual(len(entries), 1)
        e = entries[0]
        self.assertEqual(e["cents"], 1000)
        self.assertEqual(e["note"], "usd (x)")
        self.assertNotIn("orig", e)

    def test_same_as_file_currency_no_conversion(self):
        text = """currency = MOP
2026-11-28, 44 MOP (lunch) #daily
"""
        entries, rules, cur = parse_book(text)
        self.assertEqual(len(entries), 1)
        e = entries[0]
        self.assertEqual(e["cents"], 4400)
        self.assertEqual(e["note"], "lunch")
        self.assertEqual(e["cat"], "daily")
        self.assertNotIn("orig", e)

    def test_missing_rate_raises_build_error(self):
        text = """currency = MOP
2026-11-28, 10 USD
"""
        with self.assertRaises(BuildError) as ctx:
            parse_book(text)
        self.assertIn("Line 2", str(ctx.exception))
        self.assertIn("USD", str(ctx.exception))

    def test_missing_file_currency_raises_build_error(self):
        text = """USD = 8.05
2026-11-28, 10 USD
"""
        with self.assertRaises(BuildError) as ctx:
            parse_book(text)
        self.assertIn("Line 2", str(ctx.exception))

    def test_unconverted_entries_unchanged(self):
        text = """currency = MOP
2026-11-28, 44 (lunch) #daily + 12.50 (bus) #transport
"""
        entries, rules, cur = parse_book(text)
        self.assertEqual(len(entries), 2)
        self.assertEqual(entries[0]["cents"], 4400)
        self.assertEqual(entries[0]["note"], "lunch")
        self.assertNotIn("orig", entries[0])
        self.assertEqual(entries[1]["cents"], 1250)
        self.assertEqual(entries[1]["note"], "bus")
        self.assertNotIn("orig", entries[1])

    def test_build_data_preserves_orig(self):
        import datetime as dt
        import tempfile
        from pathlib import Path
        from build_review import build_data

        with tempfile.TemporaryDirectory() as tmpdir:
            vault = Path(tmpdir)
            (vault / "ledger").mkdir()
            plan_content = """{
  "currency": "MOP",
  "salary": 16000,
  "default_tag": "daily",
  "buckets": [
    {
      "id": "needs",
      "name": "Needs",
      "kind": "spend",
      "budget": 6000,
      "tags": [{"tag": "daily"}, {"tag": "course"}]
    }
  ]
}"""
            (vault / "ledger" / "plan.json").write_text(plan_content, encoding="utf-8")
            book_content = """currency = MOP
USD = 8.05
2026-11-28, 373.15 USD (security+ voucher) #course + 44 (lunch) #daily
"""
            (vault / "bookkeeping.md").write_text(book_content, encoding="utf-8")
            data = build_data(vault, None, "month", "2026-11", dt.date.fromisoformat("2026-11-30"))
            ents = data["entries"]
            self.assertEqual(len(ents), 2)
            self.assertEqual(ents[0]["orig"], "USD 373.15 @8.05")
            self.assertEqual(ents[0]["amount"], 3003.86)
            self.assertNotIn("orig", ents[1])
            self.assertEqual(ents[1]["amount"], 44.0)


if __name__ == "__main__":
    unittest.main()
