#!/usr/bin/env python3
"""Shared helpers for real-pack Japanese desktop resource measurements."""

from __future__ import annotations

import json
import math
import os
import sys
import time
from pathlib import Path

QUERY_FILE = Path(__file__).with_name("ja-performance-queries.json")


def load_query_groups(path=QUERY_FILE):
    """Load and validate the shared query groups used by every benchmark."""
    data = json.loads(Path(path).read_text(encoding="utf-8"))
    if data.get("schema_version") != 1:
        raise ValueError("unsupported query schema")
    groups = []
    names = set()
    for item in data.get("groups", []):
        name = item["name"]
        if not name or name in names:
            raise ValueError(f"invalid or duplicate group name: {name!r}")
        names.add(name)
        min_kana = int(item["min_kana"])
        max_kana = int(item["max_kana"])
        queries = []
        for query in item["queries"]:
            raw = query["raw"]
            reading = query["reading"]
            if not raw or not reading:
                raise ValueError(f"{name}: empty raw input or reading")
            kana = len(reading)
            if not min_kana <= kana <= max_kana:
                raise ValueError(
                    f"{name}: {reading!r} has {kana} kana, expected {min_kana}..{max_kana}"
                )
            queries.append({"raw": raw, "reading": reading, "kana": kana})
        if not queries:
            raise ValueError(f"{name}: no queries")
        groups.append(
            {
                "name": name,
                "min_kana": min_kana,
                "max_kana": max_kana,
                "queries": queries,
            }
        )
    if not groups:
        raise ValueError("no query groups")
    return groups


def summarize_ms(values):
    """Return nearest-rank percentiles for a list of millisecond samples."""
    if not values:
        return None
    ordered = sorted(float(value) for value in values)

    def percentile(fraction):
        index = max(0, math.ceil(fraction * len(ordered)) - 1)
        return ordered[index]

    return {
        "count": len(ordered),
        "min_ms": ordered[0],
        "p50_ms": percentile(0.50),
        "p95_ms": percentile(0.95),
        "p99_ms": percentile(0.99),
        "max_ms": ordered[-1],
        "mean_ms": sum(ordered) / len(ordered),
        "total_ms": sum(ordered),
    }


def read_proc_memory(pid):
    """Read coarse process memory counters from Linux procfs, in KiB."""
    data = Path(f"/proc/{pid}/status").read_text(encoding="ascii", errors="replace")
    wanted = {
        "VmPeak": "vm_peak_kb",
        "VmHWM": "vm_hwm_kb",
        "VmRSS": "rss_kb",
        "RssAnon": "rss_anon_kb",
        "RssFile": "rss_file_kb",
    }
    out = {"pid": int(pid)}
    for line in data.splitlines():
        key, sep, value = line.partition(":")
        if not sep or key not in wanted:
            continue
        fields = value.split()
        if fields:
            out[wanted[key]] = int(fields[0])
    if "rss_kb" not in out:
        raise RuntimeError(f"/proc/{pid}/status has no VmRSS")
    return out


def find_process(basename):
    """Locate the single live process whose argv[0] basename matches."""
    matches = []
    proc = Path("/proc")
    for entry in proc.iterdir():
        if not entry.name.isdigit():
            continue
        try:
            argv0 = (entry / "cmdline").read_bytes().split(b"\0", 1)[0]
        except (FileNotFoundError, PermissionError, ProcessLookupError):
            continue
        if not argv0:
            continue
        if Path(os.fsdecode(argv0)).name == basename:
            matches.append(int(entry.name))
    if len(matches) != 1:
        raise RuntimeError(f"expected one {basename} process, found {matches}")
    return matches[0]


def drain_glib(seconds=0.0):
    """Drain pending default-context events, optionally for a short interval."""
    import gi

    gi.require_version("GLib", "2.0")
    from gi.repository import GLib

    ctx = GLib.MainContext.default()
    deadline = time.monotonic() + seconds
    while True:
        while ctx.pending():
            ctx.iteration(False)
        if time.monotonic() >= deadline:
            return
        time.sleep(0.0005)


def emit_json(payload):
    json.dump(payload, sys.stdout, ensure_ascii=False, sort_keys=True)
    sys.stdout.write("\n")
    sys.stdout.flush()
