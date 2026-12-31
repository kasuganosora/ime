#!/usr/bin/env python3
"""Measure the installed Fcitx5 Japanese entry with the real public pack."""

from __future__ import annotations

import argparse
import time

import gi

gi.require_version("Gio", "2.0")
from gi.repository import Gio, GLib

from ja_perf_common import (
    QUERY_FILE,
    drain_glib,
    emit_json,
    find_process,
    load_query_groups,
    read_proc_memory,
    summarize_ms,
)

CAP_PREEDIT = 1 << 1
CAP_FORMATTED_PREEDIT = 1 << 4
CAP_SURROUNDING_TEXT = 1 << 6

KEY_Return = 0xFF0D
KEY_Escape = 0xFF1B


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

    bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
    deadline = time.monotonic() + 10.0
    while time.monotonic() < deadline:
        try:
            bus.call_sync(
                "org.freedesktop.DBus",
                "/org/freedesktop/DBus",
                "org.freedesktop.DBus",
                "GetNameOwner",
                GLib.Variant("(s)", ("org.fcitx.Fcitx5",)),
                GLib.VariantType("(s)"),
                Gio.DBusCallFlags.NONE,
                2000,
                None,
            )
            break
        except GLib.Error:
            time.sleep(0.01)
    else:
        raise SystemExit("fcitx5 did not register on the session bus")

    available = bus.call_sync(
        "org.fcitx.Fcitx5",
        "/controller",
        "org.fcitx.Fcitx.Controller1",
        "AvailableInputMethods",
        None,
        GLib.VariantType("(a(ssssssb))"),
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    ).unpack()[0]
    names = {entry[0] for entry in available}
    if not {"sora", "sora-ja"}.issubset(names):
        raise SystemExit(f"missing Sora input methods: {sorted(names)!r}")

    ic_path, _ = bus.call_sync(
        "org.fcitx.Fcitx5",
        "/org/freedesktop/portal/inputmethod",
        "org.fcitx.Fcitx.InputMethod1",
        "CreateInputContext",
        GLib.Variant("(a(ss))", ([("program", "sora-ja-performance")],)),
        GLib.VariantType("(oay)"),
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    ).unpack()

    committed = []

    def on_ic_signal(_conn, _sender, _path, _iface, signal, params):
        if signal == "CommitString":
            committed.append(params.unpack()[0])

    bus.signal_subscribe(
        "org.fcitx.Fcitx5",
        "org.fcitx.Fcitx.InputContext1",
        "CommitString",
        ic_path,
        None,
        Gio.DBusSignalFlags.NONE,
        on_ic_signal,
    )

    def ic_call(method, params=None, reply_type=None):
        return bus.call_sync(
            "org.fcitx.Fcitx5",
            ic_path,
            "org.fcitx.Fcitx.InputContext1",
            method,
            params,
            reply_type,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def current_im():
        return bus.call_sync(
            "org.fcitx.Fcitx5",
            "/controller",
            "org.fcitx.Fcitx.Controller1",
            "CurrentInputMethod",
            None,
            GLib.VariantType("(s)"),
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        ).unpack()[0]

    def set_current_im(name):
        bus.call_sync(
            "org.fcitx.Fcitx5",
            "/controller",
            "org.fcitx.Fcitx.Controller1",
            "SetCurrentIM",
            GLib.Variant("(s)", (name,)),
            None,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def wait_current_im(name, timeout=10.0):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if current_im() == name:
                return True
            time.sleep(0.0005)
        return current_im() == name

    def send_key(sym, state=0):
        return bus.call_sync(
            "org.fcitx.Fcitx5",
            ic_path,
            "org.fcitx.Fcitx.InputContext1",
            "ProcessKeyEvent",
            GLib.Variant("(uuubu)", (sym, 0, state, False, 0)),
            GLib.VariantType("(b)"),
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        ).unpack()[0]

    def press_key(sym, state=0):
        if not send_key(sym, state):
            raise RuntimeError(f"Fcitx5 engine did not handle key {sym:#x}")
        # Drain queued client-side D-Bus signals between keys. In particular,
        # ProcessKeyEvent returns while preedit/lookup/commit updates are still
        # queued; flooding calls without dispatching them can back up the bus.
        drain_glib(0.0)

    def replay_query(raw):
        for ch in raw:
            press_key(ord(ch))
        press_key(ord(" "))
        press_key(KEY_Return)

    ic_call(
        "SetCapability",
        GLib.Variant(
            "(t)",
            (CAP_PREEDIT | CAP_FORMATTED_PREEDIT | CAP_SURROUNDING_TEXT,),
        ),
    )
    ic_call("FocusIn")

    # Load Chinese first and keep the Japanese runtime unloaded for the
    # baseline measurement.
    set_current_im("sora")
    if not wait_current_im("sora"):
        raise SystemExit("Chinese input method did not activate")
    end = time.monotonic() + 90.0
    while time.monotonic() < end:
        if send_key(ord("a")):
            break
        time.sleep(0.0005)
    else:
        raise SystemExit("Chinese input method did not accept a probe key")
    send_key(KEY_Escape)
    drain_glib(0.05)
    committed.clear()

    pid = find_process("fcitx5")
    baseline_memory = read_proc_memory(pid)

    # Time activation to the first key accepted by the Japanese engine. Escape
    # clears the loading passthrough latch before each probe letter.
    started = time.perf_counter()
    set_current_im("sora-ja")
    if not wait_current_im("sora-ja"):
        raise SystemExit("Japanese input method did not activate")
    ready_ms = None
    deadline = time.monotonic() + 120.0
    while time.monotonic() < deadline:
        send_key(KEY_Escape)
        if send_key(ord("h")):
            ready_ms = (time.perf_counter() - started) * 1000.0
            break
        time.sleep(0.0005)
    if ready_ms is None:
        raise SystemExit("Japanese engine did not accept a key within 120s")

    for ch in "on":
        press_key(ord(ch))
    press_key(ord(" "))
    press_key(KEY_Return)
    first_conversion_ms = (time.perf_counter() - started) * 1000.0
    drain_glib(0.1)
    end = time.monotonic() + 2.0
    while not committed and time.monotonic() < end:
        drain_glib(0.01)
    first_commit = committed[-1] if committed else None
    if first_commit != "本":
        raise RuntimeError(f"first Japanese conversion committed {first_commit!r}, want '本'")
    drain_glib(0.1)
    ready_memory = read_proc_memory(pid)
    result = {
        "schema_version": 1,
        "engine": "fcitx5",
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
            replay_query(queries[i % len(queries)]["raw"])
        drain_glib(0.1)
        committed.clear()
        samples = []
        for i in range(args.samples):
            raw = queries[i % len(queries)]["raw"]
            sample_started = time.perf_counter()
            try:
                replay_query(raw)
            except Exception as exc:
                raise RuntimeError(
                    f"{group['name']} sample {i} raw={raw!r}: {exc}"
                ) from exc
            samples.append((time.perf_counter() - sample_started) * 1000.0)
            drain_glib(0.0)
        drain_glib(0.2)
        end = time.monotonic() + 2.0
        while len(committed) < args.samples and time.monotonic() < end:
            drain_glib(0.01)
        if len(committed) < args.samples:
            raise RuntimeError(
                f"{group['name']}: observed {len(committed)} commits for {args.samples} samples"
            )
        drain_glib(0.05)
        group_results[group["name"]] = {
            "kana_range": [group["min_kana"], group["max_kana"]],
            "queries": len(queries),
            "warmup": args.warmup,
            "latency": summarize_ms(samples),
            "memory": read_proc_memory(pid),
        }

    soak = None
    if args.soak_samples:
        mixed = [query for group in groups for query in group["queries"]]
        drain_glib(0.05)
        committed.clear()
        memory_samples = []
        started_soak = time.perf_counter()
        interval = max(1, args.soak_samples // 10)
        for i in range(args.soak_samples):
            replay_query(mixed[i % len(mixed)]["raw"])
            if (i + 1) % 64 == 0:
                drain_glib(0.0)
            if (i + 1) % interval == 0:
                memory_samples.append(
                    {"conversions": i + 1, "memory": read_proc_memory(pid)}
                )
        soak_ms = (time.perf_counter() - started_soak) * 1000.0
        drain_glib(0.2)
        end = time.monotonic() + 2.0
        while len(committed) < args.soak_samples and time.monotonic() < end:
            drain_glib(0.01)
        if len(committed) < args.soak_samples:
            raise RuntimeError(
                f"soak: observed {len(committed)} commits for {args.soak_samples} conversions"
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
