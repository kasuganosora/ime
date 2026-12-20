#!/usr/bin/env python3
"""Drive the imecore IBus engine through a real IBus input context."""

import json
import os
from pathlib import Path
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


def pump(seconds=0.2):
    deadline = time.time() + seconds
    while time.time() < deadline:
        while GLib.MainContext.default().pending():
            GLib.MainContext.default().iteration(False)
        time.sleep(0.01)


def press(ic, keyval, state=0):
    if not ic.process_key_event(keyval, 0, state):
        raise RuntimeError(f"engine did not handle key {keyval:#x} with modifiers {state:#x}")
    pump()


def type_keys(ic, keys):
    for ch in keys:
        press(ic, ord(ch))


def main():
    IBus.init()
    bus = IBus.Bus()
    if not bus.is_connected():
        print("not connected to ibus", file=sys.stderr)
        return 1
    if not wait_for_engine(bus, "sora"):
        print("Sora engine is not registered", file=sys.stderr)
        return 1

    if "--wait-for-owner" in sys.argv:
        deadline = time.monotonic() + 120
        while not bus.name_has_owner("org.imecore.IBus"):
            if time.monotonic() >= deadline:
                print("Sora engine failed to register on the bus", file=sys.stderr)
                return 1
            time.sleep(0.25)

    committed = []
    preedit = []
    lookup = []
    orientation = []
    surrounding = {"text": ""}

    ic = bus.create_input_context("imecore-verify")
    ic.set_capabilities(
        int(IBus.Capabilite.PREEDIT_TEXT)
        | int(IBus.Capabilite.LOOKUP_TABLE)
        | int(IBus.Capabilite.FOCUS)
        | int(IBus.Capabilite.SURROUNDING_TEXT)
    )

    def push_surrounding():
        text = surrounding["text"]
        ic.set_surrounding_text(IBus.Text.new_from_string(text), len(text), len(text))

    ic.connect("require-surrounding-text", lambda _ic: push_surrounding())
    ic.connect("commit-text", lambda _ic, text: committed.append(text.get_text()))
    ic.connect(
        "update-preedit-text",
        lambda _ic, text, _cursor, visible: preedit.append(text.get_text() if visible else ""),
    )
    ic.connect("hide-preedit-text", lambda _ic: preedit.append(""))
    ic.connect(
        "update-lookup-table",
        lambda _ic, table, visible: lookup.append(
            [table.get_candidate(i).get_text() for i in range(table.get_number_of_candidates())]
            if visible
            else []
        ),
    )
    ic.connect(
        "update-lookup-table",
        lambda _ic, table, visible: orientation.append(table.get_orientation()) if visible else None,
    )
    ic.connect("hide-lookup-table", lambda _ic: lookup.append([]))
    if not bus.set_global_engine("sora"):
        print("failed to select Sora as the global engine", file=sys.stderr)
        return 1
    ic.focus_in()
    ic.set_engine("sora")

    deadline = time.time() + 5.0
    engine = None
    while time.time() < deadline:
        engine = ic.get_engine()
        if engine is not None and engine.get_name() == "sora":
            break
        while GLib.MainContext.default().pending():
            GLib.MainContext.default().iteration(False)
        time.sleep(0.05)
    else:
        print("failed to activate Sora", file=sys.stderr)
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

    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    type_keys(ic, "nihao")
    if not lookup or "你好" not in lookup[-1]:
        print(f"missing nihao candidates, got {lookup[-1:]!r}", file=sys.stderr)
        return 1
    page0 = list(lookup[-1])
    if len(page0) != 9:
        print(f"expected nine choices, got {page0!r}", file=sys.stderr)
        return 1
    committed.clear()
    press(ic, ord("9"))
    if committed != [page0[8]]:
        print(f"ninth choice = {committed!r}, want {page0[8]}", file=sys.stderr)
        return 1

    type_keys(ic, "nihao")
    press(ic, IBus.KEY_equal)
    page1 = list(lookup[-1])
    if len(page1) != 9 or page1 == page0:
        print(f"unexpected second page: {page1!r}", file=sys.stderr)
        return 1
    committed.clear()
    press(ic, ord("1"))
    if committed != [page1[0]]:
        print(f"later-page select = {committed!r}, want {page1[0]}", file=sys.stderr)
        return 1

    type_keys(ic, "nihao")
    for _ in range(2):
        if "你" in lookup[-1]:
            break
        press(ic, IBus.KEY_equal)
    if not lookup or "你" not in lookup[-1]:
        print(f"partial candidate 你 missing, got {lookup[-1:]!r}", file=sys.stderr)
        return 1
    partial_index = lookup[-1].index("你") + 1
    committed.clear()
    type_keys(ic, str(partial_index))
    if committed:
        print(f"partial select committed {committed!r}, want remaining composition", file=sys.stderr)
        return 1
    if not preedit or "你" not in preedit[-1] or "hao" not in preedit[-1]:
        print(f"partial preedit = {preedit[-1:]!r}, want 你 and remaining hao", file=sys.stderr)
        return 1
    type_keys(ic, " ")
    if committed[-1:] != ["你好"]:
        print(f"partial completion = {committed!r}, want 你好", file=sys.stderr)
        return 1
    if lookup and lookup[-1]:
        print(f"association remained after commit, got {lookup[-1]!r}", file=sys.stderr)
        return 1

    if not ic.process_key_event(IBus.KEY_space, 0, int(IBus.ModifierType.CONTROL_MASK)):
        print("engine did not handle Ctrl+Space", file=sys.stderr)
        return 1
    pump()
    committed.clear()
    preedit.clear()
    if ic.process_key_event(ord("n"), 0, 0):
        print("direct mode still handled pinyin keys", file=sys.stderr)
        return 1
    pump()
    if committed or (preedit and preedit[-1]):
        print(f"direct mode produced input {committed!r} {preedit[-1:]!r}", file=sys.stderr)
        return 1
    if not ic.process_key_event(IBus.KEY_space, 0, int(IBus.ModifierType.CONTROL_MASK)):
        print("engine did not handle the second Ctrl+Space", file=sys.stderr)
        return 1
    pump()
    type_keys(ic, "nihao")
    type_keys(ic, " ")
    if committed[-1:] != ["你好"]:
        print(f"pinyin mode after Ctrl+Space = {committed!r}, want 你好", file=sys.stderr)
        return 1

    ic.set_content_type(int(IBus.InputPurpose.PASSWORD), int(IBus.InputHints.NONE))
    pump()
    committed.clear()
    preedit.clear()
    if ic.process_key_event(ord("n"), 0, 0):
        print("password field still handled pinyin keys", file=sys.stderr)
        return 1
    pump()
    if committed or (preedit and preedit[-1]):
        print(f"password field produced input {committed!r} {preedit[-1:]!r}", file=sys.stderr)
        return 1
    ic.set_content_type(int(IBus.InputPurpose.FREE_FORM), int(IBus.InputHints.NONE))
    pump()
    type_keys(ic, "nihao")
    type_keys(ic, " ")
    if committed[-1:] != ["你好"]:
        print(f"pinyin mode after password field = {committed!r}, want 你好", file=sys.stderr)
        return 1

    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    # Correct the middle of the preedit and commit it with punctuation.
    type_keys(ic, "niho")
    press(ic, IBus.KEY_Left)
    type_keys(ic, "a,")
    if committed[-1:] != ["你好，"]:
        print(f"edited punctuation commit = {committed!r}", file=sys.stderr)
        return 1

    type_keys(ic, "nihao")
    second = lookup[-1][1]
    press(ic, IBus.KEY_Down)
    press(ic, IBus.KEY_space)
    if committed[-1:] != [second]:
        print(f"highlighted commit = {committed!r}, want {second}", file=sys.stderr)
        return 1

    ic.process_key_event(IBus.KEY_Shift_L, 0, 0)
    ic.process_key_event(IBus.KEY_Shift_L, 0, int(IBus.ModifierType.RELEASE_MASK))
    if ic.process_key_event(ord("a"), 0, 0):
        print("Shift tap did not switch to direct input", file=sys.stderr)
        return 1
    ic.process_key_event(IBus.KEY_Shift_L, 0, 0)
    ic.process_key_event(IBus.KEY_Shift_L, 0, int(IBus.ModifierType.RELEASE_MASK))
    type_keys(ic, "nihao ")
    if committed[-1:] != ["你好"]:
        print("Shift tap did not restore pinyin", file=sys.stderr)
        return 1

    shift = int(IBus.ModifierType.SHIFT_MASK)
    ctrl = int(IBus.ModifierType.CONTROL_MASK)
    ic.process_key_event(IBus.KEY_Shift_L, 0, 0)
    press(ic, IBus.KEY_space, shift)
    ic.process_key_event(IBus.KEY_Shift_L, 0, shift | int(IBus.ModifierType.RELEASE_MASK))
    press(ic, ord("7"))
    if committed[-1:] != ["７"]:
        print("Shift+Space switched language or failed to set width", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_space, shift)
    press(ic, IBus.KEY_period, ctrl)
    if ic.process_key_event(IBus.KEY_comma, 0, 0):
        print("ASCII punctuation was intercepted", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_period, ctrl)
    for ch in "OpenAI ":
        if ic.process_key_event(ord(ch), 0, 0):
            print("English token was intercepted", file=sys.stderr)
            return 1
    type_keys(ic, "nihao ")
    if committed[-1:] != ["你好"]:
        print("pinyin did not resume after English", file=sys.stderr)
        return 1

    type_keys(ic, "nihao")
    original = lookup[-1][0]
    press(ic, IBus.KEY_Up, ctrl)
    if lookup[-1][0] != original + " ★":
        print(f"missing pin indicator: {lookup[-1]!r}", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_Down, ctrl)
    if lookup[-1][0] != original:
        print(f"unpin lost learned word: {lookup[-1]!r}", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_Up, ctrl)
    press(ic, IBus.KEY_Delete, ctrl)
    if any("★" in word for word in lookup[-1]):
        print("forgotten candidate is still pinned", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_Escape)

    surrounding["text"] = "今天天气很好"
    push_surrounding()
    ic.focus_out()
    lookup.clear()
    ic.focus_in()
    ic.set_engine("sora")
    push_surrounding()
    deadline = time.time() + 1.0
    while time.time() < deadline:
        while GLib.MainContext.default().pending():
            GLib.MainContext.default().iteration(False)
        if lookup and lookup[-1]:
            break
        time.sleep(0.01)
    if not lookup or not lookup[-1]:
        print("idle host context did not show association candidates", file=sys.stderr)
        return 1

    # Exercise a live preedit. The daemon automatically calls FocusInId
    # when it forwards a key to the old context, even after explicit FocusOut.
    type_keys(ic, "ni")
    ic.focus_out()
    pump()
    if (preedit and preedit[-1]) or (lookup and lookup[-1]):
        print("preedit or candidates remained after blur", file=sys.stderr)
        return 1
    committed.clear()
    preedit.clear()
    lookup.clear()
    for ch in "wasd":
        if ic.process_key_event(ord(ch), 0, 0):
            print(f"unfocused context intercepted {ch}", file=sys.stderr)
            return 1
        pump(0.08)
    if committed or any(preedit) or any(lookup):
        print("unfocused input reopened preedit or candidates", file=sys.stderr)
        return 1

    # The daemon can suppress a duplicate FocusIn on the same path.
    ic.focus_in()
    ic.set_cursor_location(80, 32, 1, 18)
    surrounding["text"] = ""
    push_surrounding()
    pump()
    type_keys(ic, "zhongguo ")
    if committed != ["中国"]:
        print(f"failed to resume after refocus: {committed!r}", file=sys.stderr)
        return 1
    ic.focus_out()
    pump()
    ic.focus_in()
    pump()
    type_keys(ic, "zhongguo ")
    if committed != ["中国", "中国"]:
        print(f"ordinary refocus did not resume input: {committed!r}", file=sys.stderr)
        return 1
    ic.focus_out()
    pump()
    if "--test-preferences" in sys.argv:
        if not engine.get_setup() or not os.access(engine.get_setup(), os.X_OK):
            print("missing IBus preferences command", file=sys.stderr)
            return 1
        # verify_ibus.sh supplies a private config directory. Never overwrite
        # an existing preferences file if invoked by hand.
        config = Path(os.environ["XDG_CONFIG_HOME"]) / "imecore" / "preferences.json"
        config.parent.mkdir(parents=True, exist_ok=True)
        with config.open("x") as f:
            json.dump(dict(page_size=4, vertical=True, traditional=True, full_width=True,
                           show_pinyin=True, shift_switch=False), f)
        ic.focus_in()
        pump()
        ic.process_key_event(IBus.KEY_Shift_L, 0, 0)
        if ic.process_key_event(IBus.KEY_Shift_L, 0, IBus.ModifierType.RELEASE_MASK):
            print("disabled Shift shortcut switched language", file=sys.stderr)
            return 1
        type_keys(ic, "zhongguo")
        if (not lookup or len(lookup[-1]) != 4 or lookup[-1][0] != "中國  zhong guo"
                or orientation[-1] != IBus.Orientation.VERTICAL):
            print(f"unexpected configured candidates: {lookup[-1:]} {orientation[-1:]}", file=sys.stderr)
            return 1
        type_keys(ic, " 7")
        if committed[-2:] != ["中國", "７"]:
            print(f"unexpected configured output: {committed[-2:]}", file=sys.stderr)
            return 1
        ic.focus_out()
        pump()
    print("ibus verify: committed", " / ".join(committed) if committed else "ok")
    return 0


if __name__ == "__main__":
    sys.exit(main())
