#!/usr/bin/env python3
"""Drive the imecore IBus engine through a real IBus input context."""

import sys
import time

import gi

gi.require_version("IBus", "1.0")
from gi.repository import GLib, IBus


def wait_for_engine(bus, name, timeout=8.0):
    deadline = time.time() + timeout
    while time.time() < deadline:
        engines = bus.list_engines()
        if any(engine.get_name() == name for engine in engines):
            return True
        time.sleep(0.1)
    return False


def type_keys(ic, keys):
    for ch in keys:
        keyval = ord(ch)
        if not ic.process_key_event(keyval, 0, 0):
            raise RuntimeError(f"engine did not handle key {ch!r}")
        deadline = time.time() + 0.2
        while time.time() < deadline:
            while GLib.MainContext.default().pending():
                GLib.MainContext.default().iteration(False)
            time.sleep(0.01)


def main():
    IBus.init()
    bus = IBus.Bus()
    if not bus.is_connected():
        print("not connected to ibus", file=sys.stderr)
        return 1
    if not wait_for_engine(bus, "imecore"):
        print("imecore engine is not registered", file=sys.stderr)
        return 1

    committed = []
    preedit = []

    ic = bus.create_input_context("imecore-verify")
    ic.set_capabilities(
        int(IBus.Capabilite.PREEDIT_TEXT)
        | int(IBus.Capabilite.LOOKUP_TABLE)
        | int(IBus.Capabilite.FOCUS)
        | int(IBus.Capabilite.SURROUNDING_TEXT)
    )
    ic.connect("commit-text", lambda _ic, text: committed.append(text.get_text()))
    ic.connect(
        "update-preedit-text",
        lambda _ic, text, _cursor, visible: preedit.append(text.get_text() if visible else ""),
    )
    if not bus.set_global_engine("imecore"):
        print("failed to select imecore as the global engine", file=sys.stderr)
        return 1
    ic.focus_in()
    ic.set_engine("imecore")

    deadline = time.time() + 5.0
    engine = None
    while time.time() < deadline:
        engine = ic.get_engine()
        if engine is not None and engine.get_name() == "imecore":
            break
        while GLib.MainContext.default().pending():
            GLib.MainContext.default().iteration(False)
        time.sleep(0.05)
    else:
        print("failed to activate imecore", file=sys.stderr)
        return 1

    # Drop any leftover composition from a previous input context.
    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    deadline = time.time() + 0.2
    while time.time() < deadline:
        while GLib.MainContext.default().pending():
            GLib.MainContext.default().iteration(False)
        time.sleep(0.01)
    committed.clear()
    preedit.clear()

    type_keys(ic, "nihao")
    if not any("ni" in item for item in preedit):
        print(f"missing pinyin preedit, got {preedit!r}", file=sys.stderr)
        return 1
    type_keys(ic, " ")
    if committed[-1:] != ["你好"]:
        print(f"nihao commit = {committed!r}, want 你好", file=sys.stderr)
        return 1

    type_keys(ic, "zhongguo")
    type_keys(ic, " ")
    if committed[-1:] != ["中国"]:
        print(f"zhongguo commit = {committed!r}, want 中国", file=sys.stderr)
        return 1

    type_keys(ic, "beijingdaxue")
    type_keys(ic, " ")
    if committed[-1:] != ["北京大学"]:
        print(f"beijingdaxue commit = {committed!r}, want 北京大学", file=sys.stderr)
        return 1

    print("ibus verify: committed", " / ".join(committed))
    ic.focus_out()
    return 0


if __name__ == "__main__":
    sys.exit(main())
