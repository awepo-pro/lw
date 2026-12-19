#!/usr/bin/env python3
"""Helper CLI for managing CCTV job logs in an Obsidian / lw vault."""

from __future__ import annotations

import argparse
import datetime as dt
import errno
import hashlib
import json
import os
import re
import sys
import tempfile
import unicodedata
from dataclasses import dataclass, field
from decimal import Decimal, InvalidOperation
from pathlib import Path
from typing import Any

VALID_KINDS = frozenset({"service-call", "project"})
VALID_STATUSES = frozenset({"pending", "partial", "paid", "cancelled"})
UNPAID_STATUSES = frozenset({"pending", "partial"})
MAX_AMOUNT = Decimal("999999999.99")
_HARDLINK_UNSUPPORTED_ERRNOS = frozenset(
    e
    for e in (
        getattr(errno, "EPERM", None),
        getattr(errno, "EOPNOTSUPP", None),
        getattr(errno, "ENOTSUP", None),
        getattr(errno, "ENOSYS", None),
        getattr(errno, "EXDEV", None),
        getattr(errno, "EMLINK", None),
    )
    if e is not None
)

DATE_RE = re.compile(r"^\d{4}-\d{2}-\d{2}$")
TIME_RE = re.compile(r"^(\d{2}):(\d{2})(?:-(\d{2}):(\d{2}))?$")
NOTION_RE = re.compile(r"^[0-9a-fA-F]{32}$")
KEY_RE = re.compile(r"^[A-Za-z_][A-Za-z0-9_-]*$")
EMBED_RE = re.compile(r"!\[\[([^\[\]]+)\]\]")

REDACTED_MARKER_RE = re.compile(
    r"\[password removed,\s*see password manager\]",
    re.IGNORECASE,
)
SAFE_REF_PREFIX_RE = re.compile(
    r"""^[("'`\u201c\u2018]*see\s+(?:password\s+manager|["'\u201c\u2018][^"'\u201d\u2019]+["'\u201d\u2019])[)"'`\u201d\u2019]*(?:$|[.,;\s\uff0c\u3002\uff1b])""",
    re.IGNORECASE,
)
PASSWORD_KW_RE = re.compile(
    r"(?:(?<![A-Za-z0-9_])(?:(?:old|new)[\s_]+(?:password|passwd|pwd|pw|pass)|password|passwd|pwd|pw|passcode|pass|(?:master|installer|user|alarm|access|door|security|duress)\s+code|login|pin\s+no\.|pin(?:\s+(?:code|no)|\u78bc|\u7801)?)(?![A-Za-z0-9_])|\u5bc6\u78bc|\u5bc6\u7801)",
    re.IGNORECASE,
)
DELIM_VALUE_RE = re.compile(r"^(?:\s*[:\uff1a=]\s*|\s+[-\u2013\u2014]\s+)(.*)$")
IS_WAS_VALUE_RE = re.compile(r"^\s+(?:is|was)\s+(.*)$", re.IGNORECASE)
ASCII_ADJ_VALUE_RE = re.compile(r"^(?:\s+[-\u2013\u2014]\s+|\s+(?:is\s+)?)(\S+)", re.IGNORECASE)
CJK_SPACE_RE = re.compile(r"^[ \t]+(.+)$")
CJK_COPULA_RE = re.compile(r"^\s*[\u662f\u4fc2\u4e3a\u70ba\u53eb]\s*(.+)$")
CJK_ADJ_VALUE_RE = re.compile(
    r"^(?:\s*[-\u2013\u2014]\s*|\s*(?:is\s+|[\u662f\u4fc2\u4e3a\u70ba\u53eb])?\s*)([\x21-\x7e]+)",
    re.IGNORECASE,
)
CRED_PAIR_RE = re.compile(
    r"""^["'`]?([A-Za-z0-9._@+-]{2,})["'`]?(?:\s*[/|:]\s*|\s+-\s+)(.+)$"""
)
USER_PREFIX_RE = re.compile(r"(?<![A-Za-z0-9_])user(?:name)?\s+([A-Za-z0-9._@+-]+)\s+$", re.IGNORECASE)
_USER_STOPWORDS = frozenset({"and", "or", "the", "a", "an", "to", "for", "of", "with", "no", "not"})
_NON_SECRET_WORDS = frozenset(
    {
        "changed",
        "removed",
        "reset",
        "unknown",
        "forgotten",
        "forgot",
        "none",
        "not",
        "missing",
        "lost",
        "same",
        "unchanged",
        "updated",
        "wrong",
        "expired",
        "needed",
        "required",
        "default",
        "with",
        "from",
        "asked",
        "will",
        "only",
        "please",
        "client",
        "manager",
        "customer",
        "they",
        "there",
        "this",
        "that",
        "then",
        "when",
        "kept",
        "stored",
        "saved",
        "still",
        "must",
        "should",
    }
)
_TRAILING_PUNCT = frozenset(".,;:!?)]}>\"'`")
_LEADING_WRAP = frozenset("([{\"'`")
_CJK_PUNCT = frozenset("\uff0c\u3002\uff1b\uff1a\uff01\uff1f\uff09\u3011\u3001\u300d\u300f\u201d\u2019")
_ASCII_PUNCT = frozenset(".,;:!?)]}>")

YAML_SPECIAL_RE = re.compile(r"""[:#\[\]{},&*!|>'"%@`]|^\s|\s$""")
YAML_RESERVED = frozenset({"null", "~", "true", "false", "yes", "no", "on", "off"})

FRONT_MATTER_ORDER = (
    "type",
    "date",
    "end",
    "time",
    "site",
    "client",
    "kind",
    "amount",
    "currency",
    "status",
    "paid_on",
    "check",
    "notion",
)


class FrontMatterError(ValueError):
    """Raised when YAML front matter cannot be parsed."""

    def __init__(self, message: str, line: int = 0) -> None:
        super().__init__(message)
        self.line = line


class NameLookupError(ValueError):
    """Raised when a site or client name is unknown."""

    def __init__(self, kind: str, query: str, known: list[str]) -> None:
        known_text = ", ".join(known) if known else "(none)"
        super().__init__(f'unknown {kind} "{query}"; known {kind}s: {known_text}')
        self.kind = kind
        self.query = query
        self.known = known


@dataclass
class NameRegistry:
    """Canonical site and client names loaded from names.json."""

    sites: dict[str, list[str]] = field(default_factory=dict)
    clients: dict[str, list[str]] = field(default_factory=dict)
    _site_map: dict[str, str] = field(default_factory=dict, repr=False)
    _client_map: dict[str, str] = field(default_factory=dict, repr=False)

    @classmethod
    def load(cls, base_dir: Path) -> NameRegistry:
        path = base_dir / "names.json"
        if not path.is_file():
            raise FileNotFoundError(f"missing {path.name}")
        try:
            raw = json.loads(path.read_text(encoding="utf-8-sig"))
        except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
            raise ValueError(f"invalid names.json: {exc}") from exc
        if not isinstance(raw, dict):
            raise ValueError("invalid names.json: root must be a JSON object")

        sites = _validate_name_section(raw.get("sites"), "sites")
        clients = _validate_name_section(raw.get("clients"), "clients")
        reg = cls(sites=sites, clients=clients)
        reg._site_map = _build_alias_map(sites)
        reg._client_map = _build_alias_map(clients)
        return reg

    def resolve_site(self, query: str) -> str:
        key = str(query).strip().casefold()
        canonical = self._site_map.get(key)
        if canonical is None:
            raise NameLookupError("site", query, sorted(self.sites.keys()))
        return canonical

    def resolve_client(self, query: str) -> str:
        key = str(query).strip().casefold()
        canonical = self._client_map.get(key)
        if canonical is None:
            raise NameLookupError("client", query, sorted(self.clients.keys()))
        return canonical

    def lookup_site(self, value: str) -> str | None:
        return self._site_map.get(str(value).strip().casefold())

    def lookup_client(self, value: str) -> str | None:
        return self._client_map.get(str(value).strip().casefold())


@dataclass
class ParsedFrontMatter:
    """Parsed front matter fields, line numbers, and body text."""

    data: dict[str, Any]
    lines: dict[str, int]
    duplicates: list[tuple[int, str]]
    body: str
    body_start_line: int


@dataclass
class JobRecord:
    """Normalized CCTV job record parsed from a markdown file."""

    path: Path
    rel_path: str
    raw_text: str
    front_matter: dict[str, Any]
    field_lines: dict[str, int]
    date: str
    end: str | None
    time: str | None
    site: str | None
    client: str | None
    kind: str
    amount: Decimal | None
    currency: str
    status: str
    paid_on: str | None
    check: list[str]
    notion: str | None


def _validate_name_section(raw_section: Any, label: str) -> dict[str, list[str]]:
    if not isinstance(raw_section, dict):
        raise ValueError(f'invalid names.json: "{label}" must be an object')
    cleaned: dict[str, list[str]] = {}
    for canonical, aliases in raw_section.items():
        if not isinstance(canonical, str) or not canonical.strip():
            raise ValueError(f'invalid names.json: empty key in "{label}"')
        if not isinstance(aliases, list) or not all(isinstance(a, str) for a in aliases):
            raise ValueError(
                f'invalid names.json: aliases for "{canonical}" in "{label}" must be a list of strings'
            )
        cleaned[canonical] = aliases
    return cleaned


def _build_alias_map(section: dict[str, list[str]]) -> dict[str, str]:
    mapping: dict[str, str] = {}
    for canonical, aliases in section.items():
        mapping[canonical.strip().casefold()] = canonical
        for alias in aliases:
            cleaned = alias.strip().casefold()
            if cleaned:
                mapping[cleaned] = canonical
    return mapping


def slugify(name: str) -> str:
    """Return a lowercase ASCII slug matching the CCTV data contract."""
    ascii_text = unicodedata.normalize("NFKD", name).encode("ascii", "ignore").decode("ascii")
    slug = re.sub(r"[^a-z0-9]+", "-", ascii_text.lower()).strip("-")
    if not slug and name.strip():
        digest = hashlib.sha1(name.strip().encode("utf-8")).hexdigest()[:6]
        return f"u{digest}"
    return slug


def expected_stem_base(date: str, site: str | None, client: str | None) -> str:
    site_slug = "unknown-site" if site is None else slugify(site)
    if client is not None:
        return f"{date}-{site_slug}-{slugify(client)}"
    return f"{date}-{site_slug}"


def stem_matches(file_stem: str, base_stem: str) -> bool:
    if file_stem == base_stem:
        return True
    prefix = f"{base_stem}-"
    if not file_stem.startswith(prefix):
        return False
    suffix = file_stem[len(prefix) :]
    return suffix.isdigit() and int(suffix) >= 2 and not suffix.startswith("0")


def is_valid_date(value: Any) -> bool:
    if not isinstance(value, str) or not DATE_RE.match(value):
        return False
    try:
        dt.date.fromisoformat(value)
    except ValueError:
        return False
    return True


def is_valid_time(value: Any) -> bool:
    if not isinstance(value, str):
        return False
    match = TIME_RE.match(value)
    if not match:
        return False
    h1, m1, h2, m2 = match.groups()
    if not (0 <= int(h1) <= 23 and 0 <= int(m1) <= 59):
        return False
    if h2 is not None and m2 is not None:
        if not (0 <= int(h2) <= 23 and 0 <= int(m2) <= 59):
            return False
    return True


def parse_amount(value: Any) -> Decimal | None:
    if value is None:
        return None
    if isinstance(value, (bool, list, dict)):
        raise ValueError("amount must be a number")
    text = str(value).strip()
    if not text:
        return None
    try:
        dec = Decimal(text)
    except InvalidOperation as exc:
        raise ValueError(f"invalid amount {value!r}") from exc
    if not dec.is_finite():
        raise ValueError(f"non-finite amount {value!r}")
    if dec < 0:
        raise ValueError(f"negative amount {value!r}")
    if dec > MAX_AMOUNT:
        raise ValueError(f"amount {value!r} exceeds maximum {MAX_AMOUNT}")
    exp = dec.as_tuple().exponent
    if isinstance(exp, int) and exp < -2:
        raise ValueError(f"amount {value!r} has more than 2 decimal places")
    if dec == 0:
        return Decimal("0")
    return dec


def _strip_inline_comment(raw: str) -> str:
    in_single = False
    in_double = False
    escaped = False
    idx = 0
    n = len(raw)
    while idx < n:
        ch = raw[idx]
        if escaped:
            escaped = False
            idx += 1
            continue
        if in_double:
            if ch == "\\":
                escaped = True
            elif ch == '"':
                in_double = False
            idx += 1
            continue
        if in_single:
            if ch == "'":
                if idx + 1 < n and raw[idx + 1] == "'":
                    idx += 2
                    continue
                in_single = False
            idx += 1
            continue
        if ch == '"' and (idx == 0 or raw[idx - 1] in (" ", "\t", "[", ",")):
            in_double = True
        elif ch == "'" and (idx == 0 or raw[idx - 1] in (" ", "\t", "[", ",")):
            in_single = True
        elif ch == "#" and (idx == 0 or raw[idx - 1].isspace()):
            return raw[:idx].rstrip()
        idx += 1
    return raw.rstrip()


def _parse_quoted_double(raw: str, line: int) -> str:
    if len(raw) < 2 or not raw.endswith('"'):
        raise FrontMatterError("unclosed double-quoted string", line=line)
    inner = raw[1:-1]
    out: list[str] = []
    idx = 0
    while idx < len(inner):
        ch = inner[idx]
        if ch == "\\":
            idx += 1
            if idx >= len(inner):
                raise FrontMatterError("dangling escape in double-quoted string", line=line)
            esc = inner[idx]
            escape_map = {"n": "\n", "r": "\r", "t": "\t", '"': '"', "\\": "\\"}
            out.append(escape_map.get(esc, esc))
        else:
            out.append(ch)
        idx += 1
    return "".join(out)


def _parse_quoted_single(raw: str, line: int) -> str:
    if len(raw) < 2 or not raw.endswith("'"):
        raise FrontMatterError("unclosed single-quoted string", line=line)
    return raw[1:-1].replace("''", "'")


def _parse_scalar(raw: str, line: int) -> str | None:
    cleaned = _strip_inline_comment(raw.strip())
    if not cleaned:
        return None
    if cleaned.startswith('"'):
        return _parse_quoted_double(cleaned, line)
    if cleaned.startswith("'"):
        return _parse_quoted_single(cleaned, line)
    if cleaned.lower() == "null" or cleaned == "~":
        return None
    return cleaned


def _parse_flow_list(raw: str, line: int) -> list[str]:
    cleaned = _strip_inline_comment(raw.strip())
    if not cleaned.endswith("]"):
        raise FrontMatterError("unclosed flow list", line=line)
    inner = cleaned[1:-1].strip()
    if not inner:
        return []

    items: list[str] = []
    buf: list[str] = []
    in_single = False
    in_double = False
    escaped = False
    idx = 0
    n = len(inner)
    while idx < n:
        ch = inner[idx]
        if escaped:
            buf.append(ch)
            escaped = False
            idx += 1
            continue
        if in_double:
            buf.append(ch)
            if ch == "\\":
                escaped = True
            elif ch == '"':
                in_double = False
            idx += 1
            continue
        if in_single:
            buf.append(ch)
            if ch == "'":
                if idx + 1 < n and inner[idx + 1] == "'":
                    buf.append("'")
                    idx += 2
                    continue
                in_single = False
            idx += 1
            continue
        at_item_start = not "".join(buf).strip()
        if ch == '"' and at_item_start:
            in_double = True
            buf.append(ch)
        elif ch == "'" and at_item_start:
            in_single = True
            buf.append(ch)
        elif ch == ",":
            token = "".join(buf).strip()
            buf = []
            if not token:
                raise FrontMatterError("empty item in flow list", line=line)
            parsed = _parse_scalar(token, line)
            items.append("" if parsed is None else parsed)
        else:
            buf.append(ch)
        idx += 1

    if in_single or in_double:
        raise FrontMatterError("unclosed quote in flow list", line=line)

    tail = "".join(buf).strip()
    if tail:
        parsed = _parse_scalar(tail, line)
        items.append("" if parsed is None else parsed)
    return items


def parse_front_matter(text: str) -> ParsedFrontMatter:
    """Tolerantly parse YAML front matter from a markdown note."""
    if text.startswith("\ufeff"):
        text = text[1:]
    normalized = text.replace("\r\n", "\n").replace("\r", "\n")
    raw_lines = normalized.split("\n")
    if not raw_lines or raw_lines[0].strip() != "---":
        raise FrontMatterError("missing opening front matter delimiter '---'", line=1)

    end_idx: int | None = None
    for idx in range(1, len(raw_lines)):
        stripped = raw_lines[idx].strip()
        if stripped in ("---", "..."):
            end_idx = idx
            break
    if end_idx is None:
        raise FrontMatterError("unclosed front matter (missing closing '---')", line=1)

    data: dict[str, Any] = {}
    field_lines: dict[str, int] = {}
    duplicates: list[tuple[int, str]] = []
    current_list_key: str | None = None

    for idx in range(1, end_idx):
        lineno = idx + 1
        line = raw_lines[idx]
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue

        if stripped == "-" or stripped.startswith(("- ", "-\t")):
            if current_list_key is None:
                raise FrontMatterError("unexpected list item without a preceding key", line=lineno)
            item_raw = stripped[1:].strip()
            item_val = _parse_scalar(item_raw, lineno)
            if not isinstance(data[current_list_key], list):
                data[current_list_key] = []
            data[current_list_key].append("" if item_val is None else item_val)
            continue

        if line[0].isspace():
            raise FrontMatterError("unexpected indented line in front matter", line=lineno)

        if ":" not in line:
            raise FrontMatterError("expected 'key: value' in front matter", line=lineno)

        raw_key, raw_val = line.split(":", 1)
        key = raw_key.strip()
        if not KEY_RE.match(key):
            raise FrontMatterError(f"invalid front matter key {key!r}", line=lineno)

        if key in data:
            duplicates.append((lineno, key))
        else:
            field_lines[key] = lineno

        val_stripped = _strip_inline_comment(raw_val.strip())
        if not val_stripped:
            data[key] = None
            current_list_key = key
        elif val_stripped.startswith("["):
            data[key] = _parse_flow_list(val_stripped, lineno)
            current_list_key = None
        else:
            data[key] = _parse_scalar(val_stripped, lineno)
            current_list_key = None

    body = "\n".join(raw_lines[end_idx + 1 :])
    return ParsedFrontMatter(
        data=data,
        lines=field_lines,
        duplicates=duplicates,
        body=body,
        body_start_line=end_idx + 2,
    )


def _format_yaml_scalar(value: str | None, *, always_quote: bool = False) -> str:
    if value is None:
        return "null"
    if (
        always_quote
        or not value
        or value.lower() in YAML_RESERVED
        or YAML_SPECIAL_RE.search(value)
        or _looks_like_number(value)
    ):
        escaped = value.replace("\\", "\\\\").replace('"', '\\"')
        return f'"{escaped}"'
    return value


def _looks_like_number(text: str) -> bool:
    try:
        Decimal(text)
    except InvalidOperation:
        return False
    return True


def _format_amount_yaml(amount: Decimal | None) -> str:
    if amount is None:
        return "null"
    return format(amount, "f")


def _render_job_markdown(fields: dict[str, Any], body: str) -> str:
    lines = ["---"]
    for key in FRONT_MATTER_ORDER:
        val = fields.get(key)
        if key == "amount":
            rendered = _format_amount_yaml(val)
        elif key == "check":
            items = val if isinstance(val, list) else []
            rendered = "[" + ", ".join(_format_yaml_scalar(str(i)) for i in items) + "]"
        elif key == "time":
            rendered = _format_yaml_scalar(val, always_quote=True)
        elif key in ("date", "end", "paid_on", "type", "kind", "currency", "status", "notion"):
            rendered = "null" if val is None else str(val)
        else:
            rendered = _format_yaml_scalar(val)
        lines.append(f"{key}: {rendered}")
    lines.append("---")

    clean_body = body.replace("\r\n", "\n").replace("\r", "\n")
    if clean_body.strip():
        clean_body = clean_body.lstrip("\n").rstrip("\n")
        return "\n".join(lines) + "\n\n" + clean_body + "\n"
    return "\n".join(lines) + "\n"


def _load_job_record(path: Path, base_dir: Path) -> JobRecord:
    rel_path = path.relative_to(base_dir).as_posix()
    try:
        raw_text = path.read_text(encoding="utf-8-sig")
    except (OSError, UnicodeDecodeError) as exc:
        raise ValueError(f"cannot read UTF-8: {exc}") from exc

    parsed = parse_front_matter(raw_text)
    data = parsed.data

    if data.get("type") != "cctv-job":
        raise ValueError(f'type must be "cctv-job" (got {data.get("type")!r})')

    date_val = data.get("date")
    if not is_valid_date(date_val):
        raise ValueError(f"invalid or missing date {date_val!r}")

    end_val = data.get("end")
    if end_val is not None and not is_valid_date(end_val):
        raise ValueError(f"invalid end date {end_val!r}")

    time_val = data.get("time")
    if time_val is not None and not is_valid_time(time_val):
        raise ValueError(f"invalid time {time_val!r}")

    kind_val = data.get("kind")
    if not isinstance(kind_val, str) or kind_val not in VALID_KINDS:
        raise ValueError(f"invalid kind {kind_val!r}")

    amount_val = parse_amount(data.get("amount"))

    currency_val = data.get("currency")
    if currency_val is None or not isinstance(currency_val, str) or not currency_val.strip():
        raise ValueError("missing currency")

    status_val = data.get("status")
    if not isinstance(status_val, str) or status_val not in VALID_STATUSES:
        raise ValueError(f"invalid status {status_val!r}")

    paid_on_val = data.get("paid_on")
    if paid_on_val is not None and not is_valid_date(paid_on_val):
        raise ValueError(f"invalid paid_on {paid_on_val!r}")

    raw_check = data.get("check")
    if raw_check is None:
        check_list: list[str] = []
    elif isinstance(raw_check, list):
        check_list = [str(item) for item in raw_check]
    else:
        raise ValueError(f"check must be a list (got {raw_check!r})")

    notion_val = data.get("notion")
    if notion_val is not None and not isinstance(notion_val, str):
        raise ValueError(f"invalid notion id {notion_val!r}")

    site_val = data.get("site")
    if site_val is not None and not isinstance(site_val, str):
        raise ValueError(f"invalid site {site_val!r}")

    client_val = data.get("client")
    if client_val is not None and not isinstance(client_val, str):
        raise ValueError(f"invalid client {client_val!r}")

    return JobRecord(
        path=path,
        rel_path=rel_path,
        raw_text=raw_text,
        front_matter=data,
        field_lines=parsed.lines,
        date=date_val,
        end=end_val,
        time=time_val,
        site=site_val,
        client=client_val,
        kind=kind_val,
        amount=amount_val,
        currency=currency_val,
        status=status_val,
        paid_on=paid_on_val,
        check=check_list,
        notion=notion_val,
    )


def _iter_job_files(base_dir: Path) -> list[Path]:
    jobs_dir = base_dir / "jobs"
    if not jobs_dir.is_dir():
        return []
    return sorted(p for p in jobs_dir.rglob("*.md") if p.is_file())


def _iter_site_files(base_dir: Path) -> list[Path]:
    sites_dir = base_dir / "sites"
    if not sites_dir.is_dir():
        return []
    return sorted(p for p in sites_dir.rglob("*.md") if p.is_file())


def _load_all_jobs_tolerant(base_dir: Path) -> list[JobRecord]:
    records: list[JobRecord] = []
    for path in _iter_job_files(base_dir):
        rel = path.relative_to(base_dir).as_posix()
        try:
            rec = _load_job_record(path, base_dir)
        except (FrontMatterError, ValueError) as exc:
            print(f"warning: {rel}: {exc}", file=sys.stderr)
            continue
        if rec.currency != "MOP":
            print(
                f'warning: {rel}: currency is {rec.currency!r} (expected "MOP"); excluded from MOP total',
                file=sys.stderr,
            )
        records.append(rec)
    return records


def _sort_jobs(jobs: list[JobRecord]) -> list[JobRecord]:
    return sorted(jobs, key=lambda j: (j.date, j.path.name), reverse=True)


def _format_amount_cell(amount: Decimal | None, currency: str = "MOP") -> str:
    if amount is None:
        return "-"
    return f"{currency} {amount:,.2f}"


def _format_job_line(job: JobRecord) -> str:
    site = job.site if job.site is not None else "(no site)"
    client = job.client if job.client is not None else "-"
    amt = _format_amount_cell(job.amount, job.currency)
    return f"{job.date}  {site}  {client}  {job.kind}  {job.status}  {amt}  {job.rel_path}"


def format_footer(jobs: list[JobRecord]) -> str:
    count = len(jobs)
    total = sum((j.amount for j in jobs if j.amount is not None and j.currency == "MOP"), Decimal("0"))
    missing = sum(1 for j in jobs if j.amount is None)
    word = "job" if count == 1 else "jobs"
    return f"{count} {word}, MOP {total:,.2f}, {missing} without an amount"


def _job_to_json_obj(job: JobRecord) -> dict[str, Any]:
    obj: dict[str, Any] = dict(job.front_matter)
    obj["check"] = list(job.check)
    if job.amount is None:
        obj["amount"] = None
    elif job.amount == job.amount.to_integral_value():
        obj["amount"] = int(job.amount)
    else:
        obj["amount"] = float(job.amount)
    obj["path"] = job.rel_path
    return obj


def _strip_token_wrappers(token: str) -> str:
    core = token
    while core and core[0] in _LEADING_WRAP:
        core = core[1:]
    while core and core[-1] in _TRAILING_PUNCT:
        core = core[:-1]
    return core


def _first_ascii_token(text: str) -> str | None:
    s = text.lstrip()
    m = re.match(r"^([\x21-\x7e]+)", s)
    if not m:
        return None
    return _strip_token_wrappers(m.group(1))


def _starts_with_ascii_secret_token(text: str) -> bool:
    s = text.lstrip()
    m = re.match(r"^([\x21-\x7e]+)", s)
    if not m:
        return False
    raw_tok = m.group(1)
    after = s[m.end() :]
    at_line_end = after.strip() == ""
    ended_at_punct = raw_tok[-1] in _TRAILING_PUNCT or (
        bool(after) and (after[0] in _CJK_PUNCT or after[0] in _ASCII_PUNCT)
    )
    if not (at_line_end or ended_at_punct):
        return False
    core = _strip_token_wrappers(raw_tok)
    return len(core) >= 4 and bool(re.search(r"[A-Za-z0-9]", core)) and core.lower() not in _NON_SECRET_WORDS


def _starts_with_cred_pair(text: str) -> bool:
    s = text.lstrip()
    m = CRED_PAIR_RE.match(s)
    if not m:
        return False
    rhs = m.group(2).strip()
    if not rhs or SAFE_REF_PREFIX_RE.match(rhs):
        return False
    tok = _first_ascii_token(rhs)
    if not tok:
        return False
    if len(tok) >= 4 and re.search(r"[A-Za-z0-9]", tok) and tok.lower() not in _NON_SECRET_WORDS:
        return True
    return bool(re.search(r"\d", tok))


def _is_secret_token(val: str, *, is_pin: bool = False) -> bool:
    if not val:
        return False
    if _starts_with_cred_pair(val):
        return True
    tok = _first_ascii_token(val)
    if not tok:
        return False
    if is_pin and re.search(r"\d{3,}", tok):
        return True
    return (
        len(tok) >= 4
        and bool(re.search(r"[A-Za-z0-9]", tok))
        and tok.lower() not in _NON_SECRET_WORDS
    )


def _is_login_two_token_secret(val: str) -> bool:
    parts = val.split()
    if len(parts) != 2:
        return False
    if not all(re.fullmatch(r"[\x21-\x7e]+", p) for p in parts):
        return False
    tok2 = _strip_token_wrappers(parts[1])
    return (
        len(tok2) >= 4
        and bool(re.search(r"[A-Za-z0-9]", tok2))
        and tok2.lower() not in _NON_SECRET_WORDS
    )


def _line_has_password(line: str) -> bool:
    cleaned = REDACTED_MARKER_RE.sub("see password manager", line)
    for match in PASSWORD_KW_RE.finditer(cleaned):
        kw = match.group(0)
        kw_lower = kw.lower()
        before = cleaned[: match.start()]
        rest = cleaned[match.end() :]
        if not rest:
            continue

        is_old_new = kw_lower.startswith(("old", "new"))
        is_login = kw_lower == "login"
        is_pass = kw_lower == "pass"
        is_cjk = kw in ("\u5bc6\u78bc", "\u5bc6\u7801")
        is_pin = bool(re.match(r"^pin(?:\s|\u78bc|\u7801|$)", kw_lower))

        delim_match = DELIM_VALUE_RE.match(rest)
        if delim_match:
            val = delim_match.group(1).strip()
            if SAFE_REF_PREFIX_RE.match(val):
                continue
            if is_old_new:
                return True
            if is_login:
                if _starts_with_cred_pair(val) or _is_login_two_token_secret(val):
                    return True
                continue
            if _is_secret_token(val, is_pin=is_pin):
                return True
            continue

        if SAFE_REF_PREFIX_RE.match(rest.strip()):
            continue

        if is_login:
            if _starts_with_cred_pair(rest):
                return True
            continue

        if is_cjk:
            copula_match = CJK_COPULA_RE.match(rest)
            if copula_match:
                after_copula = copula_match.group(1)
                if SAFE_REF_PREFIX_RE.match(after_copula):
                    continue
                if _starts_with_cred_pair(after_copula):
                    return True
                tok = _first_ascii_token(after_copula)
                if tok and len(tok) >= 4 and re.search(r"[A-Za-z0-9]", tok) and tok.lower() not in _NON_SECRET_WORDS:
                    return True
            space_match = CJK_SPACE_RE.match(rest)
            if space_match:
                after_space = space_match.group(1)
                if _starts_with_ascii_secret_token(after_space) or _starts_with_cred_pair(after_space):
                    return True
            adj_match = CJK_ADJ_VALUE_RE.match(rest)
            if adj_match:
                tok = adj_match.group(1)
                after_tok = rest[adj_match.end() :]
                tok_boundary = (
                    not after_tok
                    or after_tok[0].isspace()
                    or after_tok[0] in _CJK_PUNCT
                    or after_tok[0] in _ASCII_PUNCT
                )
                if re.search(r"\d", tok) and (len(tok) >= 4 or tok_boundary):
                    return True
            continue

        is_was_match = IS_WAS_VALUE_RE.match(rest)
        if is_was_match:
            val = is_was_match.group(1).strip()
            if SAFE_REF_PREFIX_RE.match(val):
                continue
            if _is_secret_token(val, is_pin=is_pin):
                return True
            continue

        if is_pass:
            user_match = USER_PREFIX_RE.search(before)
            if user_match and user_match.group(1).lower() not in _USER_STOPWORDS:
                if _starts_with_ascii_secret_token(rest):
                    return True
            adj_match = ASCII_ADJ_VALUE_RE.match(rest)
            if adj_match:
                tok = _strip_token_wrappers(adj_match.group(1))
                if len(tok) >= 4 and re.search(r"\d", tok):
                    return True
            continue

        adj_match = ASCII_ADJ_VALUE_RE.match(rest)
        if adj_match:
            tok = _strip_token_wrappers(adj_match.group(1))
            if is_pin:
                if re.search(r"\d{3,}", tok):
                    return True
            elif re.search(r"\d", tok):
                return True
    return False


def _find_password_lines(text: str) -> list[int]:
    lines = text.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    return [idx for idx, line in enumerate(lines, start=1) if _line_has_password(line)]


def _index_media(base_dir: Path) -> tuple[set[str], set[str]]:
    media_dir = base_dir / "media"
    relpaths: set[str] = set()
    basenames: set[str] = set()
    if not media_dir.is_dir():
        return relpaths, basenames
    for path in media_dir.rglob("*"):
        if path.is_file():
            relpaths.add(path.relative_to(media_dir).as_posix())
            basenames.add(path.name)
    return relpaths, basenames


def _embed_exists(
    target: str,
    note_path: Path,
    base_dir: Path,
    media_relpaths: set[str],
    media_basenames: set[str],
) -> bool:
    if not target:
        return True
    clean = target.replace("\\", "/").lstrip("/")
    if (note_path.parent / clean).is_file():
        return True
    if clean.startswith("media/"):
        sub = clean[len("media/") :]
        if sub in media_relpaths or (base_dir / clean).is_file():
            return True
    if clean in media_relpaths:
        return True
    if "/" not in clean and clean in media_basenames:
        return True
    return False


def _scan_text_problems(
    text: str,
    note_path: Path,
    rel_path: str,
    base_dir: Path,
    media_relpaths: set[str],
    media_basenames: set[str],
) -> list[tuple[str, int, str]]:
    problems: list[tuple[str, int, str]] = []
    lines = text.replace("\r\n", "\n").replace("\r", "\n").split("\n")
    for idx, line in enumerate(lines, start=1):
        if _line_has_password(line):
            problems.append((rel_path, idx, "possible password or PIN (value hidden)"))
        for match in EMBED_RE.finditer(line):
            raw_target = match.group(1)
            target = raw_target.split("|", 1)[0].split("#", 1)[0].strip()
            if not _embed_exists(target, note_path, base_dir, media_relpaths, media_basenames):
                problems.append((rel_path, idx, f"missing embedded media: {target}"))
    return problems


def _check_base_dir(dir_arg: str) -> Path | None:
    base_dir = Path(dir_arg).resolve()
    if not base_dir.is_dir():
        print(f"error: --dir is not a directory: {dir_arg}", file=sys.stderr)
        return None
    return base_dir


def _load_registry_or_exit(base_dir: Path) -> NameRegistry:
    try:
        return NameRegistry.load(base_dir)
    except (FileNotFoundError, ValueError) as exc:
        print(f"error: {exc}", file=sys.stderr)
        sys.exit(2)


def cmd_list(args: argparse.Namespace) -> int:
    base_dir = _check_base_dir(args.dir)
    if base_dir is None:
        return 2
    registry: NameRegistry | None = None
    canonical_site: str | None = None
    canonical_client: str | None = None

    if args.site is not None or args.client is not None:
        registry = _load_registry_or_exit(base_dir)
    if args.site is not None and registry is not None:
        try:
            canonical_site = registry.resolve_site(args.site)
        except NameLookupError as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2
    if args.client is not None and registry is not None:
        try:
            canonical_client = registry.resolve_client(args.client)
        except NameLookupError as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2

    statuses: set[str] | None = None
    if args.status is not None:
        statuses = set()
        for part in args.status.split(","):
            s = part.strip().casefold()
            if not s:
                continue
            if s not in VALID_STATUSES:
                valid = ", ".join(sorted(VALID_STATUSES))
                print(f'error: unknown status "{s}"; valid statuses: {valid}', file=sys.stderr)
                return 2
            statuses.add(s)

    if args.since is not None and not is_valid_date(args.since):
        print(f'error: invalid --since date "{args.since}" (expected YYYY-MM-DD)', file=sys.stderr)
        return 2
    if args.until is not None and not is_valid_date(args.until):
        print(f'error: invalid --until date "{args.until}" (expected YYYY-MM-DD)', file=sys.stderr)
        return 2

    jobs = _load_all_jobs_tolerant(base_dir)
    filtered: list[JobRecord] = []
    text_needle = args.text.casefold() if args.text is not None else None

    for job in jobs:
        if canonical_site is not None and job.site != canonical_site:
            continue
        if canonical_client is not None and job.client != canonical_client:
            continue
        if statuses is not None and job.status not in statuses:
            continue
        if args.since is not None and job.date < args.since:
            continue
        if args.until is not None and job.date > args.until:
            continue
        if text_needle is not None and text_needle not in job.raw_text.casefold():
            continue
        filtered.append(job)

    ordered = _sort_jobs(filtered)
    if args.json:
        print(json.dumps([_job_to_json_obj(j) for j in ordered], indent=2, ensure_ascii=False))
        return 0

    for job in ordered:
        print(_format_job_line(job))
    print(format_footer(ordered))
    return 0


def cmd_unpaid(args: argparse.Namespace) -> int:
    base_dir = _check_base_dir(args.dir)
    if base_dir is None:
        return 2
    jobs = [j for j in _load_all_jobs_tolerant(base_dir) if j.status in UNPAID_STATUSES]
    ordered = _sort_jobs(jobs)

    if args.json:
        print(json.dumps([_job_to_json_obj(j) for j in ordered], indent=2, ensure_ascii=False))
        return 0

    groups: dict[str | None, list[JobRecord]] = {}
    for job in ordered:
        groups.setdefault(job.site, []).append(job)

    site_keys = sorted((k for k in groups if k is not None), key=lambda s: s.casefold())
    if None in groups:
        site_keys.append(None)

    for site_key in site_keys:
        site_jobs = _sort_jobs(groups[site_key])
        label = "(no site)" if site_key is None else site_key
        print(f"{label} ({format_footer(site_jobs)})")
        for job in site_jobs:
            print(f"  {_format_job_line(job)}")
    print(format_footer(ordered))
    return 0


def cmd_check(args: argparse.Namespace) -> int:
    base_dir = _check_base_dir(args.dir)
    if base_dir is None:
        return 2
    problems: list[tuple[str, int, str]] = []

    registry: NameRegistry | None = None
    try:
        registry = NameRegistry.load(base_dir)
    except (FileNotFoundError, ValueError) as exc:
        problems.append(("names.json", 0, str(exc)))

    media_relpaths, media_basenames = _index_media(base_dir)
    job_files = _iter_job_files(base_dir)
    seen_notion: dict[str, tuple[str, int]] = {}

    for path in job_files:
        rel_path = path.relative_to(base_dir).as_posix()
        try:
            raw_text = path.read_text(encoding="utf-8-sig")
        except (OSError, UnicodeDecodeError) as exc:
            problems.append((rel_path, 0, f"cannot read UTF-8: {exc}"))
            continue

        problems.extend(
            _scan_text_problems(raw_text, path, rel_path, base_dir, media_relpaths, media_basenames)
        )

        try:
            parsed = parse_front_matter(raw_text)
        except FrontMatterError as exc:
            problems.append((rel_path, exc.line, str(exc)))
            continue

        for dup_line, dup_key in parsed.duplicates:
            problems.append((rel_path, dup_line, f"duplicate front matter key: {dup_key}"))

        data = parsed.data
        lines = parsed.lines

        def field_line(key: str) -> int:
            return lines.get(key, 0)

        # type
        if data.get("type") != "cctv-job":
            problems.append((rel_path, field_line("type"), 'type must be "cctv-job"'))

        # date
        date_val = data.get("date")
        date_ok = is_valid_date(date_val)
        if not date_ok:
            problems.append((rel_path, field_line("date"), f"invalid or missing date: {date_val!r}"))

        # end
        end_val = data.get("end")
        if end_val is not None:
            if not is_valid_date(end_val):
                problems.append((rel_path, field_line("end"), f"invalid end date: {end_val!r}"))
            elif date_ok and end_val < date_val:
                problems.append((rel_path, field_line("end"), f"end date {end_val} is before date {date_val}"))

        # time
        time_val = data.get("time")
        if time_val is not None and not is_valid_time(time_val):
            problems.append((rel_path, field_line("time"), f"invalid time: {time_val!r}"))

        # site
        site_val = data.get("site")
        if site_val is not None:
            if not isinstance(site_val, str):
                problems.append((rel_path, field_line("site"), "site must be a string or null"))
            elif registry is not None and site_val not in registry.sites:
                canonical = registry.lookup_site(site_val)
                if canonical is not None:
                    problems.append(
                        (
                            rel_path,
                            field_line("site"),
                            f'site "{site_val}" is not canonical in names.json (use "{canonical}")',
                        )
                    )
                else:
                    problems.append((rel_path, field_line("site"), f'site "{site_val}" not in names.json'))

        # client
        client_val = data.get("client")
        if client_val is not None:
            if not isinstance(client_val, str):
                problems.append((rel_path, field_line("client"), "client must be a string or null"))
            elif registry is not None and client_val not in registry.clients:
                canonical = registry.lookup_client(client_val)
                if canonical is not None:
                    problems.append(
                        (
                            rel_path,
                            field_line("client"),
                            f'client "{client_val}" is not canonical in names.json (use "{canonical}")',
                        )
                    )
                else:
                    problems.append((rel_path, field_line("client"), f'client "{client_val}" not in names.json'))

        # kind
        kind_val = data.get("kind")
        if not isinstance(kind_val, str) or kind_val not in VALID_KINDS:
            problems.append((rel_path, field_line("kind"), f"invalid kind: {kind_val!r}"))

        # amount
        if "amount" not in data:
            problems.append((rel_path, 0, "missing amount field"))
        else:
            try:
                parse_amount(data.get("amount"))
            except ValueError as exc:
                problems.append((rel_path, field_line("amount"), str(exc)))

        # currency
        if data.get("currency") != "MOP":
            problems.append((rel_path, field_line("currency"), f'currency must be "MOP" (got {data.get("currency")!r})'))

        # status
        status_val = data.get("status")
        if not isinstance(status_val, str) or status_val not in VALID_STATUSES:
            problems.append((rel_path, field_line("status"), f"invalid status: {status_val!r}"))

        # paid_on
        paid_on_val = data.get("paid_on")
        if paid_on_val is not None and not is_valid_date(paid_on_val):
            problems.append((rel_path, field_line("paid_on"), f"invalid paid_on date: {paid_on_val!r}"))
        elif status_val == "paid" and paid_on_val is None and data.get("notion") is None:
            problems.append(
                (
                    rel_path,
                    field_line("paid_on") or field_line("status"),
                    "paid job is missing paid_on date",
                )
            )

        # check
        check_val = data.get("check")
        if check_val is not None and not isinstance(check_val, list):
            problems.append((rel_path, field_line("check"), "check must be a list"))

        # notion
        notion_val = data.get("notion")
        if notion_val is not None:
            if not isinstance(notion_val, str) or not NOTION_RE.match(notion_val):
                problems.append((rel_path, field_line("notion"), f"invalid notion id: {notion_val!r}"))
            else:
                norm_id = notion_val.lower()
                if norm_id in seen_notion:
                    first_path, _ = seen_notion[norm_id]
                    problems.append(
                        (
                            rel_path,
                            field_line("notion"),
                            f"duplicate notion id {notion_val} (also in {first_path})",
                        )
                    )
                else:
                    seen_notion[norm_id] = (rel_path, field_line("notion"))

        # folder year and stem check
        if date_ok:
            rel_parts = path.relative_to(base_dir).parts
            expected_year = date_val[:4]
            if len(rel_parts) != 3 or rel_parts[0] != "jobs" or rel_parts[1] != expected_year:
                problems.append(
                    (
                        rel_path,
                        0,
                        f"expected path under jobs/{expected_year}/ (got {rel_path})",
                    )
                )
            site_for_stem = site_val if isinstance(site_val, str) else None
            client_for_stem = client_val if isinstance(client_val, str) else None
            base_stem = expected_stem_base(date_val, site_for_stem, client_for_stem)
            if not stem_matches(path.stem, base_stem):
                problems.append(
                    (
                        rel_path,
                        0,
                        f'file stem "{path.stem}" does not match expected "{base_stem}"',
                    )
                )

    for site_path in _iter_site_files(base_dir):
        rel_path = site_path.relative_to(base_dir).as_posix()
        try:
            raw_text = site_path.read_text(encoding="utf-8-sig")
        except (OSError, UnicodeDecodeError) as exc:
            problems.append((rel_path, 0, f"cannot read UTF-8: {exc}"))
            continue
        problems.extend(
            _scan_text_problems(raw_text, site_path, rel_path, base_dir, media_relpaths, media_basenames)
        )

    problems.sort(key=lambda item: (item[0], item[1], item[2]))
    for rel_path, lineno, message in problems:
        print(f"{rel_path}:{lineno}: {message}")

    job_count = len(job_files)
    prob_count = len(problems)
    job_word = "job" if job_count == 1 else "jobs"
    prob_word = "problem" if prob_count == 1 else "problems"
    print(f"{job_count} {job_word}, {prob_count} {prob_word}")
    return 1 if prob_count > 0 else 0


def _write_new_job_atomic(
    base_dir: Path,
    year: str,
    base_stem: str,
    content: str,
) -> Path:
    content_bytes = content.encode("utf-8")
    jobs_dir = base_dir / "jobs"
    year_dir = jobs_dir / year
    tmp_path: Path | None = None
    created_jobs_dir = False
    created_year_dir = False

    try:
        with tempfile.NamedTemporaryFile(
            mode="wb",
            prefix=".tmp-cctv-",
            dir=base_dir,
            delete=False,
        ) as fh:
            tmp_path = Path(fh.name)
            fh.write(content_bytes)
            fh.flush()
            os.fsync(fh.fileno())

        created_jobs_dir = not jobs_dir.exists()
        created_year_dir = not year_dir.exists()
        year_dir.mkdir(parents=True, exist_ok=True)

        suffix = 1
        use_fallback = False
        while True:
            stem = base_stem if suffix == 1 else f"{base_stem}-{suffix}"
            candidate = year_dir / f"{stem}.md"
            try:
                os.link(tmp_path, candidate)
                return candidate
            except FileExistsError:
                suffix += 1
            except OSError as exc:
                if exc.errno in _HARDLINK_UNSUPPORTED_ERRNOS:
                    use_fallback = True
                    break
                raise

        if use_fallback:
            while True:
                stem = base_stem if suffix == 1 else f"{base_stem}-{suffix}"
                candidate = year_dir / f"{stem}.md"
                try:
                    with candidate.open("xb") as fh:
                        fh.write(content_bytes)
                        fh.flush()
                        os.fsync(fh.fileno())
                    return candidate
                except FileExistsError:
                    suffix += 1
                except OSError:
                    try:
                        candidate.unlink(missing_ok=True)
                    except OSError:
                        pass
                    raise
        raise OSError("failed to place job note")
    except OSError:
        if created_year_dir:
            try:
                year_dir.rmdir()
            except OSError:
                pass
        if created_jobs_dir:
            try:
                jobs_dir.rmdir()
            except OSError:
                pass
        raise
    finally:
        if tmp_path is not None:
            try:
                tmp_path.unlink(missing_ok=True)
            except OSError:
                pass


def cmd_new(args: argparse.Namespace) -> int:
    base_dir = _check_base_dir(args.dir)
    if base_dir is None:
        return 2

    if not is_valid_date(args.date):
        print(f'error: invalid --date "{args.date}" (expected YYYY-MM-DD)', file=sys.stderr)
        return 2

    if args.end is not None:
        if not is_valid_date(args.end):
            print(f'error: invalid --end "{args.end}" (expected YYYY-MM-DD)', file=sys.stderr)
            return 2
        if args.end < args.date:
            print(f"error: --end {args.end} is before --date {args.date}", file=sys.stderr)
            return 2

    if args.time is not None and not is_valid_time(args.time):
        print(
            f'error: invalid --time "{args.time}" (expected HH:MM or HH:MM-HH:MM)',
            file=sys.stderr,
        )
        return 2

    if args.paid_on is not None and not is_valid_date(args.paid_on):
        print(f'error: invalid --paid-on "{args.paid_on}" (expected YYYY-MM-DD)', file=sys.stderr)
        return 2

    if args.status == "paid" and args.paid_on is None:
        print(
            "error: --status paid requires a payment date; add --paid-on YYYY-MM-DD",
            file=sys.stderr,
        )
        return 2

    amount_dec: Decimal | None = None
    if args.amount is not None:
        try:
            amount_dec = parse_amount(args.amount)
        except ValueError as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2

    canonical_site: str | None = None
    canonical_client: str | None = None
    registry: NameRegistry | None = None

    if args.site is not None or args.client is not None:
        registry = _load_registry_or_exit(base_dir)
    if args.site is not None and registry is not None:
        try:
            canonical_site = registry.resolve_site(args.site)
        except NameLookupError as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2
    if args.client is not None and registry is not None:
        try:
            canonical_client = registry.resolve_client(args.client)
        except NameLookupError as exc:
            print(f"error: {exc}", file=sys.stderr)
            return 2

    try:
        if hasattr(sys.stdin, "buffer"):
            body = sys.stdin.buffer.read().decode("utf-8-sig")
        else:
            body = sys.stdin.read()
    except (UnicodeDecodeError, OSError) as exc:
        print(f"error: stdin must be valid UTF-8: {exc}", file=sys.stderr)
        return 2

    password_lines = _find_password_lines(body)
    if password_lines:
        for lineno in password_lines:
            print(
                f'error: body line {lineno}: possible password or PIN (value hidden); '
                'put it in the password manager and write login: see "<entry name>" instead',
                file=sys.stderr,
            )
        return 2

    fields: dict[str, Any] = {
        "type": "cctv-job",
        "date": args.date,
        "end": args.end,
        "time": args.time,
        "site": canonical_site,
        "client": canonical_client,
        "kind": args.kind,
        "amount": amount_dec,
        "currency": "MOP",
        "status": args.status,
        "paid_on": args.paid_on,
        "check": [],
        "notion": None,
    }
    content = _render_job_markdown(fields, body)
    base_stem = expected_stem_base(args.date, canonical_site, canonical_client)

    try:
        target = _write_new_job_atomic(base_dir, args.date[:4], base_stem, content)
    except OSError as exc:
        print(f"error: cannot write job note: {exc}", file=sys.stderr)
        return 2

    print(target.relative_to(base_dir).as_posix())
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="jobs.py",
        description="Manage CCTV job log notes in an Obsidian / lw vault.",
    )
    sub = parser.add_subparsers(dest="command", required=True)

    p_list = sub.add_parser("list", help="List and filter CCTV jobs.")
    p_list.add_argument("--dir", required=True, help="Path to the cctv directory (notes/cctv).")
    p_list.add_argument("--site", help="Filter by site name or alias from names.json.")
    p_list.add_argument("--client", help="Filter by client name or alias from names.json.")
    p_list.add_argument("--status", help="Comma-separated statuses (pending,partial,paid,cancelled).")
    p_list.add_argument("--since", help="Only jobs on or after YYYY-MM-DD.")
    p_list.add_argument("--until", help="Only jobs on or before YYYY-MM-DD.")
    p_list.add_argument("--text", help="Case-insensitive text search across front matter and body.")
    p_list.add_argument("--json", action="store_true", help="Output a JSON list (no footer).")
    p_list.set_defaults(func=cmd_list)

    p_unpaid = sub.add_parser("unpaid", help="List pending and partial jobs grouped by site.")
    p_unpaid.add_argument("--dir", required=True, help="Path to the cctv directory (notes/cctv).")
    p_unpaid.add_argument("--json", action="store_true", help="Output a JSON list (no footer).")
    p_unpaid.set_defaults(func=cmd_unpaid)

    p_check = sub.add_parser("check", help="Validate jobs, media links, names, and password leaks.")
    p_check.add_argument("--dir", required=True, help="Path to the cctv directory (notes/cctv).")
    p_check.set_defaults(func=cmd_check)

    p_new = sub.add_parser("new", help="Create a new CCTV job note (body read from stdin).")
    p_new.add_argument("--dir", required=True, help="Path to the cctv directory (notes/cctv).")
    p_new.add_argument("--date", required=True, help="Job start date (YYYY-MM-DD).")
    p_new.add_argument("--end", help="Optional end date (YYYY-MM-DD).")
    p_new.add_argument("--time", help='Optional time ("HH:MM" or "HH:MM-HH:MM").')
    site_group = p_new.add_mutually_exclusive_group(required=True)
    site_group.add_argument("--site", help="Site name or alias from names.json.")
    site_group.add_argument("--no-site", action="store_true", help="Create a job without a site.")
    p_new.add_argument("--client", help="Optional client name or alias from names.json.")
    p_new.add_argument(
        "--kind",
        default="service-call",
        choices=("service-call", "project"),
        help="Job kind (default: service-call).",
    )
    p_new.add_argument("--amount", help="Optional amount in MOP (omit if unknown).")
    p_new.add_argument(
        "--status",
        default="pending",
        choices=("pending", "partial", "paid", "cancelled"),
        help="Payment status (default: pending).",
    )
    p_new.add_argument("--paid-on", help="Optional payment date (YYYY-MM-DD).")
    p_new.set_defaults(func=cmd_new)

    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    return int(args.func(args))


if __name__ == "__main__":
    raise SystemExit(main())
