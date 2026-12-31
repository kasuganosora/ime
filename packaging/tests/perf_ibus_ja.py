#!/usr/bin/env python3
"""Measure the installed IBus Japanese entry with the real public pack."""

from __future__ import annotations

import argparse
import time

import gi

gi.require_version("IBus", "1.0")
from gi.repository import GLib, IBus

from ja_perf_common import (
    QUERY_FILE,
    drain_glib,
    emit_json,
    find_process,
    load_query_groups,
    read_proc_memory,
    summarize_ms,
)


def wait_for_engine(bus, name, timeout=10.0):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        for engine in bus.list_engines():
            if engine.get_name() == name:
                return engine
        time.sleep(0.01)
    return None


def wait_for_context_engine(ic, name, timeout=10.0):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        engine = ic.get_engine()
        if engine is not None and engine.get_name() == name:
            return True
        drain_glib(0.0)
        time.sleep(0.0005)
    return False


def wait_for_expected_predicate(predicate, timeout):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return True
        drain_glib(0.001)
    return predicate()


def press_key(ic, key):
    if not ic.process_key_event(key, 0, 0):
        raise RuntimeError(f"IBus engine did not handle key {key:#x}")


def replay_query(ic, raw):
    for ch in raw:
        press_key(ic, ord(ch))
    press_key(ic, ord(" "))
    press_key(ic, IBus.KEY_Return)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--mode", choices=("ready", "full"), default="full")
    parser.add_argument("--queries", default=str(QUERY_FILE))
    parser.add_argument("--samples", type=int, default=1000)
    parser.add_argument("--soak-samples", type=int, default=3000)
    parser.add_argument("--warmup", type=int, default=20)
    args = parser.parse_args()
    if args.samples <= 0 or args.soak_samples < 0 or args.warmup < 0:
        raise SystemExit("samples must be positive; soak/warmup must be non-negative")
    groups = load_query_groups(args.queries)

    IBus.init()
    bus = IBus.Bus()
    if not bus.is_connected():
        raise SystemExit("not connected to the test IBus bus")
    for name in ("sora", "sora-ja"):
        if wait_for_engine(bus, name) is None:
            raise SystemExit(f"{name} engine is not registered")

    commits = []
    ic = bus.create_input_context("sora-ja-performance")
    ic.set_capabilities(
        int(IBus.Capabilite.PREEDIT_TEXT)
        | int(IBus.Capabilite.AUXILIARY_TEXT)
        | int(IBus.Capabilite.LOOKUP_TABLE)
        | int(IBus.Capabilite.FOCUS)
        | int(IBus.Capabilite.SURROUNDING_TEXT)
    )
    ic.connect("commit-text", lambda _ic, text: commits.append(text.get_text()))
    ic.focus_in()

    # Load the Chinese engine first. This gives a same-process baseline and
    # guarantees that the Japanese runtime was not loaded before measurement.
    if not bus.set_global_engine("sora"):
        raise SystemExit("failed to select the Chinese engine")
    ic.set_engine("sora")
    if not wait_for_context_engine(ic, "sora"):
        raise SystemExit("Chinese engine did not activate")
    if not wait_for_expected_predicate(
        lambda: ic.process_key_event(ord("a"), 0, 0), 90.0
    ):
        raise SystemExit("Chinese engine did not accept a probe key")
    press_key(ic, IBus.KEY_Escape)
    drain_glib(0.05)
    commits.clear()

    pid = find_process("ibus-engine-imecore")
    baseline_memory = read_proc_memory(pid)

    # Time activation to the first key accepted by the Japanese engine. The
    # escape key clears the missing/loading passthrough latch when the runtime
    # becomes ready, so probing cannot keep that latch permanently set.
    started = time.perf_counter()
    if not bus.set_global_engine("sora-ja"):
        raise SystemExit("failed to select the Japanese engine")
    ic.set_engine("sora-ja")
    if not wait_for_context_engine(ic, "sora-ja"):
        raise SystemExit("Japanese engine did not activate")
    ready_ms = None
    deadline = time.monotonic() + 120.0
    while time.monotonic() < deadline:
        ic.process_key_event(IBus.KEY_Escape, 0, 0)
        if ic.process_key_event(ord("h"), 0, 0):
            ready_ms = (time.perf_counter() - started) * 1000.0
            break
        drain_glib(0.0)
        time.sleep(0.0005)
    if ready_ms is None:
        raise SystemExit("Japanese engine did not accept a key within 120s")

    # Complete the first conversion and verify that the real pack is active.
    for ch in "on":
        press_key(ic, ord(ch))
    press_key(ic, ord(" "))
    press_key(ic, IBus.KEY_Return)
    first_conversion_ms = (time.perf_counter() - started) * 1000.0
    drain_glib(0.1)
    wait_for_expected_predicate(lambda: bool(commits), 2.0)
    first_commit = commits[-1] if commits else None
    if first_commit != "本":
        raise RuntimeError(f"first Japanese conversion committed {first_commit!r}, want '本'")

    drain_glib(0.1)
    ready_memory = read_proc_memory(pid)
    result = {
        "schema_version": 1,
        "engine": "ibus",
        "mode": args.mode,
        "pid": pid,
        "queries": str(args.queries),
        "ready_ms": ready_ms,
        "first_conversion_ms": first_conversion_ms,
        "first_commit": first_commit,
        "baseline_memory": baseline_memory,
        "ready_memory": ready_memory,
        "ready_delta": {
            "rss_kb": ready_memory["rss_kb"] - baseline_memory["rss_kb"],
            "rss_anon_kb": ready_memory.get("rss_anon_kb", 0)
            - baseline_memory.get("rss_anon_kb", 0),
        },
    }
    if args.mode == "ready":
        emit_json(result)
        return 0

    group_results = {}
    for group in groups:
        queries = group["queries"]
        for i in range(args.warmup):
            replay_query(ic, queries[i % len(queries)]["raw"])
        drain_glib(0.1)
        commits.clear()
        samples = []
        for i in range(args.samples):
            query = queries[i % len(queries)]["raw"]
            started_sample = time.perf_counter()
            replay_query(ic, query)
            samples.append((time.perf_counter() - started_sample) * 1000.0)
            drain_glib(0.0)
        drain_glib(0.2)
        wait_for_expected_predicate(lambda: len(commits) >= args.samples, 2.0)
        if len(commits) < args.samples:
            raise RuntimeError(
                f"{group['name']}: observed {len(commits)} commits for {args.samples} samples"
            )
        drain_glib(0.05)
        memory = read_proc_memory(pid)
        group_results[group["name"]] = {
            "kana_range": [group["min_kana"], group["max_kana"]],
            "queries": len(queries),
            "warmup": args.warmup,
            "latency": summarize_ms(samples),
            "memory": memory,
        }

    soak = None
    if args.soak_samples:
        mixed = [query for group in groups for query in group["queries"]]
        drain_glib(0.05)
        commits.clear()
        memory_samples = []
        started_soak = time.perf_counter()
        interval = max(1, args.soak_samples // 10)
        for i in range(args.soak_samples):
            replay_query(ic, mixed[i % len(mixed)]["raw"])
            if (i + 1) % 64 == 0:
                drain_glib(0.0)
            if (i + 1) % interval == 0:
                memory_samples.append(
                    {"conversions": i + 1, "memory": read_proc_memory(pid)}
                )
        soak_ms = (time.perf_counter() - started_soak) * 1000.0
        drain_glib(0.2)
        wait_for_expected_predicate(
            lambda: len(commits) >= args.soak_samples, 2.0
        )
        if len(commits) < args.soak_samples:
            raise RuntimeError(
                f"soak: observed {len(commits)} commits for {args.soak_samples} conversions"
            )
        soak = {
            "conversions": args.soak_samples,
            "total_ms": soak_ms,
            "mean_ms": soak_ms / args.soak_samples,
            "memory_samples": memory_samples,
        }

    result["groups"] = group_results
    result["soak"] = soak
    emit_json(result)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
