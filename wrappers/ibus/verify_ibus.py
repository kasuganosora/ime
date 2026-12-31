#!/usr/bin/env python3
"""Drive the imecore IBus engine through a real IBus input context and panel service."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time

import gi

gi.require_version("IBus", "1.0")
from gi.repository import GLib, IBus


def wait_for_engine(bus, name, timeout=8.0):
    deadline = time.time() + timeout
    while time.time() < deadline:
        engines = bus.list_engines()
        for engine in engines:
            if engine.get_name() == name:
                return engine
        time.sleep(0.1)
    return None


def pump(seconds=0.2):
    deadline = time.time() + seconds
    while time.time() < deadline:
        while GLib.MainContext.default().pending():
            GLib.MainContext.default().iteration(False)
        time.sleep(0.01)


def wait_until(predicate, timeout=1.5):
    deadline = time.time() + timeout
    while time.time() < deadline:
        while GLib.MainContext.default().pending():
            GLib.MainContext.default().iteration(False)
        if predicate():
            return True
        time.sleep(0.01)
    return predicate()


def ibus_name_owner(bus, name):
    try:
        return bus.get_name_owner(name)
    except GLib.Error:
        return None


def press(ic, keyval, state=0):
    if not ic.process_key_event(keyval, 0, state):
        raise RuntimeError(f"engine did not handle key {keyval:#x} with modifiers {state:#x}")
    pump(0.08)


def type_keys(ic, keys):
    for ch in keys:
        press(ic, ord(ch))


def has_single_underline(ibus_text):
    attrs = ibus_text.get_attributes()
    if attrs is None:
        return False
    idx = 0
    while True:
        attr = attrs.get(idx)
        if attr is None:
            return False
        if (
            attr.get_attr_type() == int(IBus.AttrType.UNDERLINE)
            and attr.get_value() == int(IBus.AttrUnderline.SINGLE)
            and attr.get_end_index() > attr.get_start_index()
        ):
            return True
        idx += 1


def run_ja_missing(bus, ic, props, committed, preedit, lookup, aux):
    package_retry = "--ja-package-retry" in sys.argv
    fixture = Path(__file__).resolve().parents[2] / "capi" / "tests" / "fixtures" / "ja-synthetic"
    if package_retry:
        if os.environ.get("SORA_JA_DATA_DIR", ""):
            print("package retry mode requires SORA_JA_DATA_DIR to be unset", file=sys.stderr)
            return 1
        missing = Path("/usr/share/imecore/ja/current")
        if missing.exists() or Path("/usr/share/imecore/ja/manifest.json").exists():
            print("package retry mode requires the Japanese data package to be absent", file=sys.stderr)
            return 1
    else:
        missing = Path(os.environ.get("SORA_JA_DATA_DIR", ""))
        if not str(missing) or missing.exists():
            print(f"missing-data mode requires an absent SORA_JA_DATA_DIR, got {missing}", file=sys.stderr)
            return 1
        if not fixture.is_dir():
            print(f"Japanese fixture is missing at {fixture}", file=sys.stderr)
            return 1

    def clear_state():
        committed.clear()
        preedit.clear()
        lookup.clear()
        aux.clear()

    def switch_engine(name):
        props.clear()
        bus.set_global_engine(name)
        ic.set_engine(name)
        ic.focus_in()
        deadline = time.monotonic() + 8.0
        while time.monotonic() < deadline:
            pump(0.05)
            current = ic.get_engine()
            if current is not None and current.get_name() == name:
                return True
        return False

    def engine_props_ready(symbol, timeout):
        return wait_until(
            lambda: props.get("InputMode", {}).get("symbol") == symbol
            and props.get("InputMode", {}).get("sensitive") is True,
            timeout=timeout,
        )

    if not bus.set_global_engine("sora-ja"):
        print("failed to select sora-ja as the global engine", file=sys.stderr)
        return 1
    ic.focus_in()
    if not switch_engine("sora-ja"):
        print("sora-ja did not activate in missing-data mode", file=sys.stderr)
        return 1
    if not wait_until(
        lambda: "読込失敗" in props.get("InputMode", {}).get("label", ""), timeout=60.0
    ):
        print(f"missing Japanese data produced no failure status: props={props!r}", file=sys.stderr)
        return 1
    if "TradMode" in props:
        print(f"TradMode should be absent for sora-ja: {props!r}", file=sys.stderr)
        return 1
    if not wait_until(lambda: any("読み込めません" in item for item in aux), timeout=5.0):
        print(f"missing Japanese data produced no failure hint: aux={aux!r}", file=sys.stderr)
        return 1

    clear_state()
    for ch in "nihongo ":
        if ic.process_key_event(ord(ch), 0, 0):
            print(f"missing Japanese data consumed key {ch!r}", file=sys.stderr)
            return 1
    pump(0.1)
    if any(preedit) or any(lookup) or committed:
        print(
            f"missing Japanese data produced input: committed={committed!r} "
            f"preedit={preedit!r} lookup={lookup!r}",
            file=sys.stderr,
        )
        return 1

    # A failed Japanese pack must not block the Chinese engine.
    if not switch_engine("sora"):
        print("Chinese engine did not activate after Japanese load failure", file=sys.stderr)
        return 1
    if not engine_props_ready("中", timeout=90.0):
        print(f"Chinese engine did not become ready after Japanese failure: {props!r}", file=sys.stderr)
        return 1
    clear_state()
    type_keys(ic, "zhongguo ")
    if committed[-1:] != ["中国"]:
        print(f"Chinese input after Japanese load failure = {committed[-1:]!r}", file=sys.stderr)
        return 1

    # Make the pack available and reactivate Japanese. Activation retries a
    # failed load, and the same process must recover without a restart.
    if package_retry:
        install_command = os.environ.get("SORA_JA_RETRY_INSTALL_CMD", "")
        if not install_command:
            print("package retry mode requires SORA_JA_RETRY_INSTALL_CMD", file=sys.stderr)
            return 1
        engine_owner = ibus_name_owner(bus, "org.imecore.IBus")
        if not engine_owner:
            print("Japanese engine process has no bus owner before package install", file=sys.stderr)
            return 1
        subprocess.run(install_command, shell=True, check=True)
        if not (missing / "manifest.json").is_file():
            print(f"package install did not create {missing / 'manifest.json'}", file=sys.stderr)
            return 1
        if ibus_name_owner(bus, "org.imecore.IBus") != engine_owner:
            print("IBus engine process changed during Japanese data package install", file=sys.stderr)
            return 1
    else:
        shutil.copytree(fixture, missing)
    if not switch_engine("sora-ja"):
        print("sora-ja did not reactivate after the pack became available", file=sys.stderr)
        return 1
    if not engine_props_ready("日", timeout=90.0):
        print(f"sora-ja did not recover after retry: props={props!r}", file=sys.stderr)
        return 1
    clear_state()
    type_keys(ic, "hon ")
    if not wait_until(lambda: bool(lookup) and any("本" in item for item in lookup[-1]), 2.0):
        print(f"sora-ja retry produced no conversion candidates: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_Return)
    if not wait_until(lambda: committed[-1:] == ["本"], 2.0):
        print(f"sora-ja retry conversion commit = {committed[-1:]!r}, want ['本']", file=sys.stderr)
        return 1

    if package_retry:
        if ibus_name_owner(bus, "org.imecore.IBus") != engine_owner:
            print("IBus engine process changed while retrying Japanese input", file=sys.stderr)
            return 1
        print(
            f"ibus ja verify (installed package retry, engine owner {engine_owner}): "
            "failure hint, pass-through, Chinese isolation, package install and retry ok"
        )
    else:
        print("ibus ja verify (missing data): failure hint, pass-through, Chinese isolation and retry ok")
    return 0


def run_ja_session_upgrade(bus, ic, props, committed, preedit, lookup, aux):
    del aux
    if os.environ.get("SORA_JA_DATA_DIR", ""):
        print("session upgrade mode requires SORA_JA_DATA_DIR to be unset", file=sys.stderr)
        return 1
    data_root = Path("/usr/share/imecore/ja")
    current = data_root / "current"
    if not (current / "manifest.json").is_file():
        print(f"session upgrade mode requires an installed pack at {current}", file=sys.stderr)
        return 1
    upgrade_command = os.environ.get("SORA_JA_UPGRADE_CMD", "")
    if not upgrade_command:
        print("session upgrade mode requires SORA_JA_UPGRADE_CMD", file=sys.stderr)
        return 1
    old_data = current.resolve()

    def clear_state():
        committed.clear()
        preedit.clear()
        lookup.clear()

    def switch_engine(name):
        props.clear()
        bus.set_global_engine(name)
        ic.set_engine(name)
        ic.focus_in()
        deadline = time.monotonic() + 8.0
        while time.monotonic() < deadline:
            pump(0.05)
            current_engine = ic.get_engine()
            if current_engine is not None and current_engine.get_name() == name:
                return True
        return False

    if not bus.set_global_engine("sora-ja"):
        print("failed to select sora-ja for the session upgrade test", file=sys.stderr)
        return 1
    ic.focus_in()
    if not switch_engine("sora-ja"):
        print("sora-ja did not activate for the session upgrade test", file=sys.stderr)
        return 1
    if not wait_until(
        lambda: props.get("InputMode", {}).get("symbol") == "日"
        and props.get("InputMode", {}).get("sensitive") is True,
        timeout=90.0,
    ):
        print(f"sora-ja did not become ready for the session upgrade test: props={props!r}", file=sys.stderr)
        return 1

    engine_owner = ibus_name_owner(bus, "org.imecore.IBus")
    if not engine_owner:
        print("Japanese engine process has no bus owner before the package upgrade", file=sys.stderr)
        return 1

    clear_state()
    type_keys(ic, "hon ")
    if not wait_until(
        lambda: bool(lookup)
        and len(lookup[-1]) > 1
        and any("本" in item for item in lookup[-1]),
        2.0,
    ):
        print(f"session upgrade test produced no multi-candidate snapshot: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    candidates_before = list(lookup[-1])
    preedit_before = preedit[-1] if preedit else ""
    if not preedit_before:
        print("session upgrade test has no visible preedit before the package upgrade", file=sys.stderr)
        return 1

    subprocess.run(upgrade_command, shell=True, check=True)
    if not current.is_symlink():
        print(f"{current} is not a versioned package symlink after the upgrade", file=sys.stderr)
        return 1
    new_data = current.resolve()
    if new_data == old_data:
        print("Japanese data version did not change during the package upgrade", file=sys.stderr)
        return 1
    if old_data.exists():
        print(f"old Japanese data directory survived the upgrade: {old_data}", file=sys.stderr)
        return 1
    if ibus_name_owner(bus, "org.imecore.IBus") != engine_owner:
        print("IBus engine process changed during the Japanese package upgrade", file=sys.stderr)
        return 1

    pump(0.2)
    if not lookup or lookup[-1] != candidates_before:
        print(
            f"candidate snapshot changed across package upgrade: before={candidates_before!r} "
            f"after={lookup[-1:]!r}",
            file=sys.stderr,
        )
        return 1
    if not preedit or preedit[-1] != preedit_before:
        print(
            f"preedit changed across package upgrade: before={preedit_before!r} after={preedit[-1:]!r}",
            file=sys.stderr,
        )
        return 1

    press(ic, IBus.KEY_Return)
    if not wait_until(lambda: committed[-1:] == ["本"], 2.0):
        print(f"existing session commit after package upgrade = {committed[-1:]!r}, want ['本']", file=sys.stderr)
        return 1
    if ibus_name_owner(bus, "org.imecore.IBus") != engine_owner:
        print("IBus engine process changed while using the old snapshot", file=sys.stderr)
        return 1
    print(
        f"ibus ja verify (session upgrade, engine owner {engine_owner}): "
        "preedit, candidates and commit survived package upgrade with the old pack removed"
    )
    return 0


def main():
    IBus.init()
    bus = IBus.Bus()
    if not bus.is_connected():
        print("not connected to ibus", file=sys.stderr)
        return 1
    desc = wait_for_engine(bus, "sora")
    if desc is None:
        print("Sora engine is not registered", file=sys.stderr)
        return 1

    if desc.get_symbol() != "中" or desc.get_icon_prop_key() != "InputMode" or not desc.get_icon():
        print(
            f"unexpected engine metadata: symbol={desc.get_symbol()!r} "
            f"icon_prop_key={desc.get_icon_prop_key()!r} icon={desc.get_icon()!r}",
            file=sys.stderr,
        )
        return 1

    ja_desc = wait_for_engine(bus, "sora-ja")
    if ja_desc is None:
        print("Sora Japanese engine is not registered", file=sys.stderr)
        return 1
    if (
        ja_desc.get_language() != "ja"
        or ja_desc.get_symbol() != "日"
        or ja_desc.get_icon_prop_key() != "InputMode"
        or not ja_desc.get_icon()
    ):
        print(
            f"unexpected Japanese engine metadata: language={ja_desc.get_language()!r} "
            f"symbol={ja_desc.get_symbol()!r} "
            f"icon_prop_key={ja_desc.get_icon_prop_key()!r} icon={ja_desc.get_icon()!r}",
            file=sys.stderr,
        )
        return 1

    if "--wait-for-owner" in sys.argv:
        deadline = time.monotonic() + 120
        while not bus.name_has_owner("org.imecore.IBus"):
            if time.monotonic() >= deadline:
                print("Sora engine failed to register on the bus", file=sys.stderr)
                return 1
            time.sleep(0.25)

    props = {}

    def record_prop(prop):
        key = prop.get_key()
        label = prop.get_label().get_text() if prop.get_label() else ""
        symbol = prop.get_symbol().get_text() if prop.get_symbol() else ""
        props[key] = {
            "label": label,
            "symbol": symbol,
            "sensitive": bool(prop.get_sensitive()),
            "icon": prop.get_icon() or "",
        }

    def record_prop_list(prop_list):
        idx = 0
        while True:
            p = prop_list.get(idx)
            if p is None:
                break
            record_prop(p)
            idx += 1

    panel = IBus.PanelService.new(bus.get_connection())
    bus.request_name(
        "org.freedesktop.IBus.Panel",
        int(IBus.BusNameFlag.REPLACE_EXISTING) | int(IBus.BusNameFlag.ALLOW_REPLACEMENT),
    )
    panel.connect("register-properties", lambda _panel, pl: record_prop_list(pl))
    panel.connect("update-property", lambda _panel, p: record_prop(p))
    pump(0.1)

    committed = []
    preedit = []
    preedit_cursors = []
    preedit_underlined = []
    aux = []
    lookup = []
    highlighted_idx = []
    orientation = []
    surrounding = {"text": "", "cursor": None, "anchor": None}

    ic = bus.create_input_context("imecore-verify")
    # Real GTK/Qt clients do not set Capabilite.PROPERTY; keeping it unset routes
    # RegisterProperties and UpdateProperty to IBus.PanelService as on GNOME/KDE/GTK panels.
    ic.set_capabilities(
        int(IBus.Capabilite.PREEDIT_TEXT)
        | int(IBus.Capabilite.AUXILIARY_TEXT)
        | int(IBus.Capabilite.LOOKUP_TABLE)
        | int(IBus.Capabilite.FOCUS)
        | int(IBus.Capabilite.SURROUNDING_TEXT)
    )

    def push_surrounding():
        text = surrounding["text"]
        cur = len(text) if surrounding["cursor"] is None else surrounding["cursor"]
        anc = cur if surrounding["anchor"] is None else surrounding["anchor"]
        ic.set_surrounding_text(IBus.Text.new_from_string(text), cur, anc)

    def on_preedit(_ic, text, cursor, visible):
        preedit.append(text.get_text() if visible else "")
        if visible:
            preedit_cursors.append(int(cursor))
            preedit_underlined.append(has_single_underline(text))

    ic.connect("require-surrounding-text", lambda _ic: push_surrounding())
    ic.connect("commit-text", lambda _ic, text: committed.append(text.get_text()))
    ic.connect("update-preedit-text", on_preedit)
    ic.connect("hide-preedit-text", lambda _ic: preedit.append(""))
    ic.connect("update-auxiliary-text", lambda _ic, text, visible: aux.append(text.get_text() if visible else ""))
    ic.connect("hide-auxiliary-text", lambda _ic: aux.append(""))
    ic.connect(
        "update-lookup-table",
        lambda _ic, table, visible: (
            lookup.append(
                [table.get_candidate(i).get_text() for i in range(table.get_number_of_candidates())]
                if visible
                else []
            ),
            highlighted_idx.append(int(table.get_cursor_pos())) if visible else None,
            orientation.append(table.get_orientation()) if visible else None,
        ),
    )
    ic.connect("hide-lookup-table", lambda _ic: lookup.append([]))

    if "--ja-package-retry" in sys.argv or "--ja-missing" in sys.argv:
        return run_ja_missing(bus, ic, props, committed, preedit, lookup, aux)
    if "--ja-session-upgrade" in sys.argv:
        return run_ja_session_upgrade(bus, ic, props, committed, preedit, lookup, aux)

    # Cold-start activation: set_global_engine must succeed immediately without D-Bus timeout.
    t_activate = time.monotonic()
    if not bus.set_global_engine("sora"):
        print("failed to select Sora as the global engine (SetGlobalEngine timed out?)", file=sys.stderr)
        return 1
    activate_elapsed = time.monotonic() - t_activate
    if activate_elapsed >= 4.5:
        print(f"SetGlobalEngine('sora') took {activate_elapsed:.2f}s, risking ibus-daemon 5s timeout", file=sys.stderr)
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

    # Wait for background GThread dictionary loading to mark InputMode ready.
    if not wait_until(lambda: props.get("InputMode", {}).get("sensitive") is True, timeout=90.0):
        print(f"dictionary loader did not mark InputMode ready: {props!r}", file=sys.stderr)
        return 1

    for required_key, want_sym in [("InputMode", "中"), ("TradMode", "简"), ("PunctMode", "，。"), ("WidthMode", "半")]:
        if props.get(required_key, {}).get("symbol") != want_sym:
            print(f"property {required_key} = {props.get(required_key)!r}, want symbol {want_sym!r}", file=sys.stderr)
            return 1
    if "Setup" not in props:
        print(f"missing Setup property in {props!r}", file=sys.stderr)
        return 1

    # Drop any leftover composition from a previous input context.
    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    pump(0.1)
    committed.clear()
    preedit.clear()
    preedit_cursors.clear()
    preedit_underlined.clear()

    type_keys(ic, "nihao")
    if not any("ni" in item for item in preedit):
        print(f"missing pinyin preedit, got {preedit!r}", file=sys.stderr)
        return 1
    if not preedit_underlined or not all(preedit_underlined):
        print(f"preedit missing single-underline attribute: {preedit_underlined!r}", file=sys.stderr)
        return 1
    if preedit_cursors[-1:] != [len("ni'hao")]:
        print(f"unexpected preedit cursor {preedit_cursors[-1:]!r}, want {[len('ni\'hao')]}", file=sys.stderr)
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

    # Candidate table pagination, mouse wheel cursor_down/cursor_up, page_down/page_up, and candidate_clicked.
    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    type_keys(ic, "nihao")
    if not lookup or "你好" not in lookup[-1]:
        print(f"missing nihao candidates, got {lookup[-1:]!r}", file=sys.stderr)
        return 1
    page0 = list(lookup[-1])
    if len(page0) != 9:
        print(f"expected nine choices, got {page0!r}", file=sys.stderr)
        return 1
    panel.cursor_down()
    if not wait_until(lambda: highlighted_idx and highlighted_idx[-1] == 1):
        print(f"panel.cursor_down did not move highlight: {highlighted_idx[-3:]!r}", file=sys.stderr)
        return 1
    panel.cursor_up()
    if not wait_until(lambda: highlighted_idx and highlighted_idx[-1] == 0):
        print(f"panel.cursor_up did not restore highlight: {highlighted_idx[-3:]!r}", file=sys.stderr)
        return 1
    panel.page_down()
    if not wait_until(lambda: lookup and lookup[-1] != page0 and len(lookup[-1]) > 0):
        print(f"panel.page_down did not advance page: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    panel.page_up()
    if not wait_until(lambda: lookup and lookup[-1] == page0):
        print(f"panel.page_up did not return to page 0: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    committed.clear()
    panel.candidate_clicked(8, 1, 0)
    if not wait_until(lambda: committed == [page0[8]]):
        print(f"candidate_clicked(8) = {committed!r}, want {[page0[8]]}", file=sys.stderr)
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

    push_surrounding()
    pump(0.05)
    type_keys(ic, "nihao")
    for _ in range(3):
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

    # Typo hint in auxiliary_text when highlighting a corrected candidate (e.g. nihoa -> 你好).
    aux.clear()
    type_keys(ic, "nihoa")
    for _ in range(len(lookup[-1])):
        if any("纠错:" in item for item in aux[-2:]):
            break
        press(ic, IBus.KEY_Down)
    if not any("纠错:" in item for item in aux):
        print(f"missing typo correction hint in auxiliary text: aux={aux!r} cands={lookup[-1:]!r}", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_Escape)

    # Ctrl+Space & InputMode property synchronization.
    if not ic.process_key_event(IBus.KEY_space, 0, int(IBus.ModifierType.CONTROL_MASK)):
        print("engine did not handle Ctrl+Space", file=sys.stderr)
        return 1
    if not wait_until(lambda: props.get("InputMode", {}).get("symbol") == "英"):
        print(f"InputMode property did not switch to 英 after Ctrl+Space: {props.get('InputMode')!r}", file=sys.stderr)
        return 1
    committed.clear()
    preedit.clear()
    if ic.process_key_event(ord("n"), 0, 0):
        print("direct mode still handled pinyin keys", file=sys.stderr)
        return 1
    pump(0.05)
    if committed or (preedit and preedit[-1]):
        print(f"direct mode produced input {committed!r} {preedit[-1:]!r}", file=sys.stderr)
        return 1
    # Clicking InputMode in the IBus panel switches back to Chinese mode.
    panel.property_activate("InputMode", int(IBus.PropState.CHECKED))
    if not wait_until(lambda: props.get("InputMode", {}).get("symbol") == "中"):
        print(f"panel InputMode click did not restore 中: {props.get('InputMode')!r}", file=sys.stderr)
        return 1
    type_keys(ic, "nihao ")
    if committed[-1:] != ["你好"]:
        print(f"pinyin mode after panel InputMode click = {committed!r}, want 你好", file=sys.stderr)
        return 1

    # Panel property clicks for TradMode, PunctMode, WidthMode, and Setup.
    panel.property_activate("TradMode", int(IBus.PropState.CHECKED))
    if not wait_until(lambda: props.get("TradMode", {}).get("symbol") == "繁"):
        print(f"TradMode click failed: {props.get('TradMode')!r}", file=sys.stderr)
        return 1
    type_keys(ic, "zhongguo ")
    if committed[-1:] != ["中國"]:
        print(f"TradMode commit = {committed[-1:]!r}, want 中國", file=sys.stderr)
        return 1
    # Ctrl+Shift+F toggles Traditional back to Simplified and updates TradMode property.
    shift = int(IBus.ModifierType.SHIFT_MASK)
    ctrl = int(IBus.ModifierType.CONTROL_MASK)
    press(ic, IBus.KEY_F, shift | ctrl)
    if not wait_until(lambda: props.get("TradMode", {}).get("symbol") == "简"):
        print(f"Ctrl+Shift+F did not update TradMode to 简: {props.get('TradMode')!r}", file=sys.stderr)
        return 1

    panel.property_activate("PunctMode", int(IBus.PropState.CHECKED))
    if not wait_until(lambda: props.get("PunctMode", {}).get("symbol") == ",."):
        print(f"PunctMode click failed: {props.get('PunctMode')!r}", file=sys.stderr)
        return 1
    if ic.process_key_event(IBus.KEY_comma, 0, 0):
        print("ASCII punctuation via panel property was intercepted", file=sys.stderr)
        return 1
    panel.property_activate("PunctMode", int(IBus.PropState.CHECKED))
    wait_until(lambda: props.get("PunctMode", {}).get("symbol") == "，。")

    panel.property_activate("WidthMode", int(IBus.PropState.CHECKED))
    if not wait_until(lambda: props.get("WidthMode", {}).get("symbol") == "全"):
        print(f"WidthMode click failed: {props.get('WidthMode')!r}", file=sys.stderr)
        return 1
    press(ic, ord("7"))
    if committed[-1:] != ["７"]:
        print(f"full-width via panel property = {committed[-1:]!r}, want ７", file=sys.stderr)
        return 1
    panel.property_activate("WidthMode", int(IBus.PropState.CHECKED))
    wait_until(lambda: props.get("WidthMode", {}).get("symbol") == "半")

    if os.environ.get("SORA_PREFERENCES_EXEC"):
        marker = Path(os.environ["XDG_RUNTIME_DIR"]) / "preferences.launched"
        marker.unlink(missing_ok=True)
        panel.property_activate("Setup", int(IBus.PropState.CHECKED))
        if not wait_until(marker.exists, timeout=2.0):
            print("clicking Setup property did not launch SORA_PREFERENCES_EXEC", file=sys.stderr)
            return 1

    # Sensitive & numeric input purposes (PASSWORD, NUMBER) + IBUS_INPUT_HINT_PRIVATE incognito.
    for purpose in (int(IBus.InputPurpose.PASSWORD), int(IBus.InputPurpose.NUMBER)):
        ic.set_content_type(purpose, int(IBus.InputHints.NONE))
        pump(0.08)
        committed.clear()
        preedit.clear()
        if ic.process_key_event(ord("n"), 0, 0):
            print(f"purpose {purpose} still handled pinyin keys", file=sys.stderr)
            return 1
    ic.set_content_type(int(IBus.InputPurpose.FREE_FORM), int(IBus.InputHints.PRIVATE))
    pump(0.08)
    type_keys(ic, "nihao ")
    if committed[-1:] != ["你好"]:
        print(f"incognito commit = {committed[-1:]!r}, want 你好", file=sys.stderr)
        return 1
    ic.set_content_type(int(IBus.InputPurpose.FREE_FORM), int(IBus.InputHints.NONE))
    pump(0.08)

    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    # Correct the middle of the preedit, verify mid-string cursor before & after syllable split, and commit with punctuation.
    type_keys(ic, "niho")
    press(ic, IBus.KEY_Left)
    if preedit_cursors[-1:] != [len("nih")]:
        print(f"mid-edit preedit cursor = {preedit_cursors[-1:]!r}, want {[len('nih')]}", file=sys.stderr)
        return 1
    type_keys(ic, "a")
    if preedit_cursors[-1:] != [len("ni'ha")]:
        print(f"post-insert preedit cursor = {preedit_cursors[-1:]!r}, want {[len('ni\'ha')]}", file=sys.stderr)
        return 1
    type_keys(ic, ",")
    if committed[-1:] != ["你好，"]:
        print(f"edited punctuation commit = {committed!r}", file=sys.stderr)
        return 1

    type_keys(ic, "shijian")
    second = lookup[-1][1]
    press(ic, IBus.KEY_Down)
    press(ic, IBus.KEY_space)
    if committed[-1:] != [second]:
        print(f"highlighted commit = {committed!r}, want {second}", file=sys.stderr)
        return 1

    # Shift tap vs Shift+Click selection non-toggle.
    ic.process_key_event(IBus.KEY_Shift_L, 0, 0)
    ic.set_surrounding_text(IBus.Text.new_from_string("今天天气"), 4, 2)  # Shift+Click selection
    pump(0.05)
    if ic.process_key_event(IBus.KEY_Shift_L, 0, int(IBus.ModifierType.RELEASE_MASK)):
        print("Shift+Click mouse selection falsely triggered Shift language switch", file=sys.stderr)
        return 1
    ic.set_surrounding_text(IBus.Text.new_from_string(""), 0, 0)
    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    pump(0.05)

    ic.process_key_event(IBus.KEY_Shift_L, 0, 0)
    ic.process_key_event(IBus.KEY_Shift_L, 0, int(IBus.ModifierType.RELEASE_MASK))
    if ic.process_key_event(ord("a"), 0, 0):
        print("Shift tap did not switch to direct input", file=sys.stderr)
        return 1
    ic.process_key_event(IBus.KEY_Shift_L, 0, 0)
    ic.process_key_event(IBus.KEY_Shift_L, 0, int(IBus.ModifierType.RELEASE_MASK))
    type_keys(ic, "nihao ")
    if committed[-1:] != ["你好"]:
        print(f"Shift tap did not restore pinyin: {committed[-1:]!r}", file=sys.stderr)
        return 1

    # CapsLock (LOCK_MASK) passes uppercase text and ASCII punctuation through directly.
    lock = int(IBus.ModifierType.LOCK_MASK)
    for ch in "HELLO,":
        if ic.process_key_event(ord(ch), 0, lock):
            print(f"CapsLock key {ch!r} was intercepted", file=sys.stderr)
            return 1

    # Shift+Space width, Ctrl+. punctuation, smart time/number (12:30), keypad, and URL+Backspace.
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

    for ch in "12:30":
        if ic.process_key_event(ord(ch), 0, 0):
            print(f"smart time character {ch!r} in 12:30 was intercepted", file=sys.stderr)
            return 1
    if ic.process_key_event(IBus.KEY_KP_3, 0, 0) or ic.process_key_event(ord("."), 0, 0):
        print("keypad digit did not protect decimal point", file=sys.stderr)
        return 1

    for ch in "GitHub.com ":
        if ic.process_key_event(ord(ch), 0, 0):
            print(f"English domain character {ch!r} was intercepted", file=sys.stderr)
            return 1
    type_keys(ic, "https:")
    if committed[-1:] != ["https:"]:
        print(f"URL scheme commit = {committed[-1:]!r}", file=sys.stderr)
        return 1
    for ch in "//exampel":
        if ic.process_key_event(ord(ch), 0, 0):
            print(f"URL body {ch!r} intercepted", file=sys.stderr)
            return 1
    for _ in range(2):
        if ic.process_key_event(IBus.KEY_BackSpace, 0, 0):
            print("URL Backspace intercepted", file=sys.stderr)
            return 1
    for ch in "le.com ":
        if ic.process_key_event(ord(ch), 0, 0):
            print(f"URL suffix after Backspace {ch!r} intercepted into pinyin", file=sys.stderr)
            return 1
    type_keys(ic, "nihao ")
    if committed[-1:] != ["你好"]:
        print("pinyin did not resume after URL", file=sys.stderr)
        return 1

    # Pin, unpin, and forget user word.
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

    # Surrounding text: mid-string UTF-8 cursor slicing & selection anchor, plus no stale association on empty refocus.
    surrounding["text"] = "今天天气很好"
    surrounding["cursor"] = 2  # right after "今天"
    surrounding["anchor"] = 6  # selecting "天气很好" to replace it
    push_surrounding()
    ic.focus_out()
    lookup.clear()
    ic.focus_in()
    ic.set_engine("sora")
    push_surrounding()
    if not wait_until(lambda: bool(lookup and lookup[-1]), timeout=1.5):
        print("idle host context with UTF-8 selection did not show association candidates", file=sys.stderr)
        return 1
    if not any(w in lookup[-1] for w in ("上午", "下午", "晚上", "天气")):
        print(f"expected association after 今天 (cursor=2, anchor=6), got {lookup[-1]!r}", file=sys.stderr)
        return 1

    # Refocusing the same context path when surrounding text is now empty must NOT flash stale associations.
    ic.focus_out()
    pump(0.1)
    lookup.clear()
    surrounding["text"] = ""
    surrounding["cursor"] = 0
    surrounding["anchor"] = 0
    ic.focus_in()
    push_surrounding()
    pump(0.2)
    if any(lookup):
        print(f"empty field refocus showed stale association candidates: {lookup!r}", file=sys.stderr)
        return 1

    # Non-SURROUNDING_TEXT client (e.g. terminal / XIM): Session preserves its own cross-commit context.
    ic.focus_out()
    pump(0.1)
    term_committed = []
    ic_term = bus.create_input_context("imecore-terminal")
    ic_term.set_capabilities(
        int(IBus.Capabilite.PREEDIT_TEXT)
        | int(IBus.Capabilite.LOOKUP_TABLE)
        | int(IBus.Capabilite.FOCUS)
    )
    ic_term.connect("commit-text", lambda _ic, text: term_committed.append(text.get_text()))
    ic_term.focus_in()
    ic_term.set_engine("sora")
    pump(0.15)
    type_keys(ic_term, "shuju ")
    type_keys(ic_term, "huifu ")
    if term_committed != ["数据", "恢复"]:
        print(f"non-surrounding-text cross-commit context = {term_committed!r}, want ['数据', '恢复']", file=sys.stderr)
        return 1
    ic_term.focus_out()
    pump(0.1)
    ic.focus_in()
    pump(0.1)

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

    # Point caret (w=0, h=0, non-zero x/y) as reported by X11/XIM/terminals must recover from FOCUS_KEY_ONLY.
    ic.focus_in()
    ic.set_cursor_location(80, 32, 0, 0)
    pump(0.15)
    type_keys(ic, "zhongguo ")
    if committed != ["中国"]:
        print(f"failed to resume after point-caret refocus: {committed!r}", file=sys.stderr)
        return 1
    ic.focus_out()
    pump()
    ic.focus_in()
    pump()
    type_keys(ic, "zhongguo ")
    if committed != ["中国", "中国"]:
        print(f"ordinary refocus did not resume input: {committed!r}", file=sys.stderr)
        return 1

    # Orthographic umlaut (v/ü), lu/nu->lv/nv habit typing, single-syllable integrity, and Linux/IME supplement vocab.
    for keys, want in [
        ("xvexi ", "学习"),
        ("luse ", "绿色"),
        ("nuhai ", "女孩"),
        ("tian ", "天"),
        ("jianpin ", "简拼"),
        ("minglingxing ", "命令行"),
    ]:
        committed.clear()
        type_keys(ic, keys)
        if committed != [want]:
            print(f"input {keys!r} committed {committed!r}, want {[want]!r}", file=sys.stderr)
            return 1

    # Clean association on refocus after "你好" (must show suggestions and exclude offensive "恶心").
    ic.focus_out()
    pump(0.1)
    lookup.clear()
    surrounding["text"] = "你好"
    surrounding["cursor"] = 2
    surrounding["anchor"] = 2
    ic.focus_in()
    push_surrounding()
    if not wait_until(lambda: bool(lookup and lookup[-1]), timeout=1.5):
        print("refocus after 你好 did not show association candidates", file=sys.stderr)
        return 1
    if "恶心" in lookup[-1]:
        print(f"offensive association candidate appeared after 你好: {lookup[-1]!r}", file=sys.stderr)
        return 1
    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    surrounding["text"] = ""
    surrounding["cursor"] = 0
    surrounding["anchor"] = 0
    push_surrounding()
    pump(0.1)

    # v-mode component decomposition (vhuohuohuo -> 焱 (yàn)), stroke lookup (vszszh -> 凹 (āo)),
    # and single-stroke '?' wildcard (vs?szh) with pure-Hanzi commit.
    aux.clear()
    lookup.clear()
    committed.clear()
    type_keys(ic, "v")
    if not any("拆字" in item for item in aux):
        print(f"bare 'v' did not display v-mode guide in auxiliary text: aux={aux!r}", file=sys.stderr)
        return 1
    type_keys(ic, "huohuohuo")
    if not lookup or not lookup[-1] or lookup[-1][0] != "焱 (yàn)":
        print(f"vhuohuohuo lookup = {lookup[-1:]!r}, want first candidate '焱 (yàn)'", file=sys.stderr)
        return 1
    if not any("拆字" in item and "yàn" in item for item in aux[-2:]):
        print(f"vhuohuohuo missing '拆字' + 'yàn' auxiliary hint: aux={aux[-3:]!r}", file=sys.stderr)
        return 1
    type_keys(ic, " ")
    if committed != ["焱"]:
        print(f"vhuohuohuo commit = {committed!r}, want pure ['焱'] without annotation", file=sys.stderr)
        return 1

    aux.clear()
    lookup.clear()
    committed.clear()
    type_keys(ic, "vszszh")
    if not lookup or not lookup[-1] or lookup[-1][0] != "凹 (āo)":
        print(f"vszszh lookup = {lookup[-1:]!r}, want first candidate '凹 (āo)'", file=sys.stderr)
        return 1
    if not any("笔画" in item and "āo" in item for item in aux[-2:]):
        print(f"vszszh missing '笔画' + 'āo' auxiliary hint: aux={aux[-3:]!r}", file=sys.stderr)
        return 1
    type_keys(ic, " ")
    if committed != ["凹"]:
        print(f"vszszh commit = {committed!r}, want pure ['凹']", file=sys.stderr)
        return 1

    committed.clear()
    lookup.clear()
    type_keys(ic, "vs")
    press(ic, IBus.KEY_question, shift)
    type_keys(ic, "szh")
    if committed:
        print(f"'?' wildcard inside vs?szh prematurely committed {committed!r}", file=sys.stderr)
        return 1
    if not lookup or not lookup[-1] or not any(c.startswith("凸 (") for c in lookup[-1]) or not any(c.startswith("凹 (") for c in lookup[-1]):
        print(f"vs?szh wildcard lookup = {lookup[-1:]!r}, expected 凸 and 凹", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_Escape)

    if "--test-preferences" in sys.argv:
        if not engine.get_setup() or not os.access(engine.get_setup(), os.X_OK):
            print("missing IBus preferences command", file=sys.stderr)
            return 1
        config = Path(os.environ["XDG_CONFIG_HOME"]) / "imecore" / "preferences.json"
        config.parent.mkdir(parents=True, exist_ok=True)
        seq = 0

        def write_prefs(payload):
            nonlocal seq
            seq += 1
            tmp = config.parent / f".prefs-{seq}.tmp"
            with tmp.open("w", encoding="utf-8") as f:
                json.dump(payload, f)
            tmp.replace(config)

        # 1) Live-reload decoupled phonetic & 2-typo correction with Fuzzy & Personalize OFF (no refocus!).
        write_prefs(dict(fuzzy=False, typo_correction=True, prefer_correction=True, personalize=False))
        pump(0.15)
        committed.clear()
        type_keys(ic, "zhognguo ")
        if committed != ["中国"]:
            print(f"decoupled phonetic zhognguo (fuzzy=False) = {committed!r}, want ['中国']", file=sys.stderr)
            return 1

        aux.clear()
        committed.clear()
        type_keys(ic, "shenzhendhi")
        if not any("纠错:" in item for item in aux):
            print(f"shenzhendhi missing 纠错 auxiliary hint: aux={aux!r} lookup={lookup[-1:]!r}", file=sys.stderr)
            return 1
        type_keys(ic, " ")
        if committed != ["深圳市"]:
            print(f"shenzhendhi (fuzzy=False, prefer_correction=True) = {committed!r}, want ['深圳市']", file=sys.stderr)
            return 1

        committed.clear()
        type_keys(ic, "nihsoxiexiw ")
        if committed != ["你好谢谢"]:
            print(f"2-typo sentence nihsoxiexiw = {committed!r}, want ['你好谢谢']", file=sys.stderr)
            return 1

        # 2) Live-reload display, script, width, and shortcut preferences WITHOUT calling focus_out / focus_in!
        committed.clear()
        write_prefs(
            dict(
                page_size=4,
                vertical=True,
                traditional=True,
                full_width=True,
                show_pinyin=True,
                shift_switch=False,
            )
        )
        pump(0.15)
        ic.process_key_event(IBus.KEY_Shift_L, 0, 0)
        if ic.process_key_event(IBus.KEY_Shift_L, 0, IBus.ModifierType.RELEASE_MASK):
            print("disabled Shift shortcut switched language without refocus", file=sys.stderr)
            return 1
        type_keys(ic, "zhongguo")
        if (
            not lookup
            or len(lookup[-1]) != 4
            or lookup[-1][0] != "中國  zhong guo"
            or orientation[-1] != IBus.Orientation.VERTICAL
        ):
            print(f"unexpected live-reloaded candidates: {lookup[-1:]} {orientation[-1:]}", file=sys.stderr)
            return 1
        if props.get("TradMode", {}).get("symbol") != "繁" or props.get("WidthMode", {}).get("symbol") != "全":
            print(f"panel properties did not sync after live preference reload: {props!r}", file=sys.stderr)
            return 1
        type_keys(ic, " 7")
        if committed[-2:] != ["中國", "７"]:
            print(f"unexpected configured output: {committed[-2:]}", file=sys.stderr)
            return 1

        # 3) Live-reload v_mode=False disables v-mode without refocus; restoring {} re-enables it!
        write_prefs(dict(v_mode=False))
        pump(0.15)
        lookup.clear()
        type_keys(ic, "vhuohuohuo")
        if lookup and lookup[-1] and any("焱 (yàn)" in c for c in lookup[-1]):
            print(f"v_mode=False still returned v-mode candidate: {lookup[-1]!r}", file=sys.stderr)
            return 1
        press(ic, IBus.KEY_Escape)

        write_prefs({})
        pump(0.15)
        lookup.clear()
        type_keys(ic, "vhuohuohuo")
        if not lookup or not lookup[-1] or lookup[-1][0] != "焱 (yàn)":
            print(f"restoring default preferences did not re-enable v_mode: {lookup[-1:]!r}", file=sys.stderr)
            return 1
        press(ic, IBus.KEY_Escape)

        # 4) Live custom.dict.yaml hot-reload (add -> mid-composition update -> delete) without refocus!
        custom_dict = config.parent / "custom.dict.yaml"
        custom_seq = 0

        def write_custom_dict(body):
            nonlocal custom_seq
            custom_seq += 1
            tmp = config.parent / f".custom-{custom_seq}.tmp"
            tmp.write_text(body, encoding="utf-8")
            tmp.replace(custom_dict)

        write_custom_dict("穹妹热载验\tqiong mei re zai yan\t5000000\n")
        pump(0.15)
        committed.clear()
        type_keys(ic, "qiongmeirezaiyan ")
        if committed != ["穹妹热载验"]:
            print(f"live custom.dict.yaml hot-reload commit = {committed!r}, want ['穹妹热载验']", file=sys.stderr)
            return 1

        # Also verify live GFileMonitor refresh while actively mid-composition!
        lookup.clear()
        committed.clear()
        type_keys(ic, "suiyinrezai")
        write_custom_dict(
            "穗音热载\tsui yin re zai\t5000000\n"
            "浮云热载删\tfu yun re zai shan\t5000000\n"
        )
        if not wait_until(lambda: bool(lookup and lookup[-1] and lookup[-1][0] == "穗音热载"), timeout=2.0):
            print(f"mid-composition custom.dict.yaml hot-reload did not update lookup: {lookup[-1:]!r}", file=sys.stderr)
            return 1
        type_keys(ic, " ")
        if committed != ["穗音热载"]:
            print(f"mid-composition custom.dict.yaml commit = {committed!r}, want ['穗音热载']", file=sys.stderr)
            return 1

        # Confirm uncommitted custom word is present before unlinking custom.dict.yaml, then gone after unlink!
        lookup.clear()
        type_keys(ic, "fuyunrezaishan")
        if not lookup or not lookup[-1] or lookup[-1][0] != "浮云热载删":
            print(f"expected 浮云热载删 before unlink, got {lookup[-1:]!r}", file=sys.stderr)
            return 1
        press(ic, IBus.KEY_Escape)

        custom_dict.unlink()
        pump(0.15)
        lookup.clear()
        type_keys(ic, "fuyunrezaishan")
        if lookup and lookup[-1] and "浮云热载删" in lookup[-1]:
            print(f"deleted custom.dict.yaml word remained in lookup: {lookup[-1]!r}", file=sys.stderr)
            return 1
        press(ic, IBus.KEY_Escape)

    # --- Japanese engine (sora-ja) ---
    def switch_engine(name):
        props.clear()
        bus.set_global_engine(name)
        ic.set_engine(name)
        ic.focus_in()
        deadline = time.monotonic() + 8.0
        while time.monotonic() < deadline:
            pump(0.05)
            current = ic.get_engine()
            if current is not None and current.get_name() == name:
                return True
        return False

    def engine_props_ready(name):
        want = "日" if name == "sora-ja" else "中"
        return wait_until(
            lambda: props.get("InputMode", {}).get("sensitive") is True
            and props.get("InputMode", {}).get("symbol") == want,
            timeout=90.0,
        )

    def display_has(fragment):
        return bool(lookup) and any(fragment in item for item in lookup[-1])

    def clear_test_state():
        committed.clear()
        preedit.clear()
        preedit_cursors.clear()
        preedit_underlined.clear()
        lookup.clear()
        aux.clear()

    if not switch_engine("sora-ja") or not engine_props_ready("sora-ja"):
        print(f"sora-ja did not become ready: {props!r}", file=sys.stderr)
        return 1
    if props.get("PunctMode", {}).get("symbol") != "、。" or props.get("WidthMode", {}).get("symbol") != "半":
        print(f"unexpected Japanese status properties: {props!r}", file=sys.stderr)
        return 1
    if "TradMode" in props:
        print(f"TradMode should be absent for sora-ja: {props!r}", file=sys.stderr)
        return 1

    clear_test_state()
    type_keys(ic, "nihongo")
    if not wait_until(lambda: any("にほんご" in item for item in preedit), 2.0):
        print(f"missing Japanese preedit: {preedit!r}", file=sys.stderr)
        return 1
    if not preedit_underlined or not preedit_underlined[-1]:
        print(f"Japanese preedit missing underline: {preedit_underlined!r}", file=sys.stderr)
        return 1
    type_keys(ic, " ")
    if not wait_until(lambda: display_has("日本語"), 2.0):
        print(f"Japanese lookup missing 日本語: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    committed.clear()
    press(ic, IBus.KEY_Return)
    if not wait_until(lambda: committed[-1:] == ["日本語"], 2.0):
        print(f"Japanese nihongo commit = {committed[-1:]!r}", file=sys.stderr)
        return 1

    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    clear_test_state()
    type_keys(ic, "nihongo ")
    if not wait_until(lambda: display_has("日本語"), 2.0):
        print(f"Japanese conversion candidates missing: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    idx = next(i for i, item in enumerate(lookup[-1]) if "日本語" in item)
    panel.candidate_clicked(idx, 1, 0)
    if not wait_until(lambda: committed[-1:] == ["日本語"], 2.0):
        print(f"Japanese candidate_clicked = {committed[-1:]!r}", file=sys.stderr)
        return 1

    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    clear_test_state()
    type_keys(ic, "hon")
    press(ic, IBus.KEY_Return)
    if not wait_until(lambda: committed[-1:] == ["ほん"], 2.0):
        print(f"Japanese raw Enter = {committed[-1:]!r}", file=sys.stderr)
        return 1
    committed.clear()
    type_keys(ic, "hon")
    press(ic, IBus.KEY_Escape)
    if committed:
        print(f"Japanese Escape unexpectedly committed {committed!r}", file=sys.stderr)
        return 1
    committed.clear()
    type_keys(ic, "hon")
    press(ic, IBus.KEY_KP_Space)
    press(ic, IBus.KEY_KP_Enter)
    if not wait_until(lambda: committed[-1:] == ["本"], 2.0):
        print(f"Japanese keypad convert/commit = {committed[-1:]!r}", file=sys.stderr)
        return 1

    # Focus loss cancels; refocus can compose again.
    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    committed.clear()
    type_keys(ic, "nihongo ")
    if not wait_until(lambda: display_has("日本語"), 2.0):
        print(f"Japanese candidates missing before focus loss: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    committed.clear()
    ic.focus_out()
    pump(0.1)
    if committed:
        print(f"Japanese focus loss committed {committed!r}", file=sys.stderr)
        return 1
    if lookup and lookup[-1]:
        print(f"Japanese focus loss left a visible lookup table: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    if preedit and preedit[-1]:
        print(f"Japanese focus loss left preedit visible: {preedit[-1:]!r}", file=sys.stderr)
        return 1
    # Stale panel callbacks after FocusOut must not commit, reopen the table,
    # or mutate a session that is no longer focused.
    panel.page_down()
    panel.candidate_clicked(0, 1, 0)
    pump(0.1)
    if committed or (preedit and preedit[-1]) or (lookup and lookup[-1]):
        print(
            f"stale panel callbacks after focus loss produced input: committed={committed!r} "
            f"preedit={preedit[-1:]!r} lookup={lookup[-1:]!r}",
            file=sys.stderr,
        )
        return 1
    ic.focus_in()
    if not switch_engine("sora-ja") or not engine_props_ready("sora-ja"):
        print(f"Japanese engine did not resume after focus: {props!r}", file=sys.stderr)
        return 1
    committed.clear()
    type_keys(ic, "hon")
    press(ic, IBus.KEY_Return)
    if not wait_until(lambda: committed[-1:] == ["ほん"], 2.0):
        print(f"Japanese after refocus = {committed[-1:]!r}", file=sys.stderr)
        return 1

    # Chinese and Japanese engines on the same input context stay independent.
    if not switch_engine("sora") or not engine_props_ready("sora"):
        print(f"sora did not resume on the same context: {props!r}", file=sys.stderr)
        return 1
    # The shared user dictionary intentionally keeps earlier learned choices
    # (including a non-top "nihao" candidate), so use a word whose learned
    # reading and expected top candidate agree across the engine switch.
    committed.clear()
    type_keys(ic, "zhongguo ")
    if committed[-1:] != ["中国"]:
        print(f"Chinese after Japanese = {committed[-1:]!r}, want ['中国']", file=sys.stderr)
        return 1
    if not switch_engine("sora-ja") or not engine_props_ready("sora-ja"):
        print(f"sora-ja did not return on the same context: {props!r}", file=sys.stderr)
        return 1
    committed.clear()
    type_keys(ic, "hon")
    press(ic, IBus.KEY_Return)
    if not wait_until(lambda: committed[-1:] == ["ほん"], 2.0):
        print(f"Japanese after Chinese = {committed[-1:]!r}", file=sys.stderr)
        return 1

    # IBus has no explicit single-switch event here: SetEngine disables the old
    # engine and focuses the new one. That must cancel, not commit, and a stale
    # panel click must not leak into the replacement engine.
    clear_test_state()
    type_keys(ic, "nihongo ")
    if not wait_until(lambda: display_has("日本語"), 2.0):
        print(f"Japanese candidates missing before engine switch: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    committed.clear()
    if not switch_engine("sora") or not engine_props_ready("sora"):
        print(f"sora did not activate after live Japanese composition: {props!r}", file=sys.stderr)
        return 1
    pump(0.1)
    if committed:
        print(f"IBus engine switch committed Japanese text: {committed!r}", file=sys.stderr)
        return 1
    if preedit and preedit[-1]:
        print(f"IBus engine switch left preedit visible: {preedit[-1:]!r}", file=sys.stderr)
        return 1
    if lookup and lookup[-1]:
        print(f"IBus engine switch left lookup visible: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    panel.candidate_clicked(0, 1, 0)
    pump(0.1)
    if committed:
        print(f"stale panel click after engine switch committed {committed!r}", file=sys.stderr)
        return 1
    if not switch_engine("sora-ja") or not engine_props_ready("sora-ja"):
        print(f"sora-ja did not reactivate after engine switch test: {props!r}", file=sys.stderr)
        return 1

    ja_config = Path(os.environ["XDG_CONFIG_HOME"]) / "imecore" / "preferences.json"
    ja_config.parent.mkdir(parents=True, exist_ok=True)
    ja_seq = 0

    def write_ja_prefs(payload):
        nonlocal ja_seq
        ja_seq += 1
        tmp = ja_config.parent / f".ja-prefs-{ja_seq}.tmp"
        tmp.write_text(json.dumps(payload), encoding="utf-8")
        tmp.replace(ja_config)
        pump(0.15)

    ic.process_key_event(IBus.KEY_Escape, 0, 0)
    write_ja_prefs({"ja_english": True})
    if not wait_until(lambda: props.get("InputMode", {}).get("symbol") == "英", 2.0):
        print(f"ja_english hot reload failed: {props!r}", file=sys.stderr)
        return 1
    write_ja_prefs({})
    if not wait_until(lambda: props.get("InputMode", {}).get("symbol") == "日", 2.0):
        print(f"ja_english restore failed: {props!r}", file=sys.stderr)
        return 1
    write_ja_prefs({"ja_ascii_punctuation": True})
    if not wait_until(lambda: props.get("PunctMode", {}).get("symbol") == ",.", 2.0):
        print(f"ja_ascii_punctuation hot reload failed: {props!r}", file=sys.stderr)
        return 1
    write_ja_prefs({"ja_full_width": True})
    if not wait_until(lambda: props.get("WidthMode", {}).get("symbol") == "全", 2.0):
        print(f"ja_full_width hot reload failed: {props!r}", file=sys.stderr)
        return 1
    write_ja_prefs({})
    if not wait_until(
        lambda: props.get("PunctMode", {}).get("symbol") == "、。"
        and props.get("WidthMode", {}).get("symbol") == "半",
        2.0,
    ):
        print(f"Japanese mode preference restore failed: {props!r}", file=sys.stderr)
        return 1

    write_ja_prefs({"ja_page_size": 2})
    lookup.clear()
    committed.clear()
    type_keys(ic, "nihongo ")
    if not wait_until(lambda: bool(lookup) and len(lookup[-1]) == 2, 2.0):
        print(f"ja_page_size=2 was not applied: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    # Escape in the converted state reverts to the kana composition; a second
    # Escape clears that composition before the next probe.
    press(ic, IBus.KEY_Escape)
    press(ic, IBus.KEY_Escape)
    write_ja_prefs({})
    lookup.clear()
    type_keys(ic, "nihongo ")
    if not wait_until(lambda: bool(lookup) and len(lookup[-1]) > 2, 2.0):
        print(f"ja_page_size reset failed: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_Escape)
    press(ic, IBus.KEY_Escape)

    write_ja_prefs({"ja_show_reading": True})
    lookup.clear()
    type_keys(ic, "nihongo ")
    if not wait_until(lambda: display_has("日本語 (にほんご)"), 2.0):
        print(f"ja_show_reading details missing: {lookup[-1:]!r}", file=sys.stderr)
        return 1
    press(ic, IBus.KEY_Escape)
    press(ic, IBus.KEY_Escape)
    write_ja_prefs({})
    pump(0.1)

    # Password fields bypass Japanese input.
    ic.set_content_type(int(IBus.InputPurpose.PASSWORD), int(IBus.InputHints.NONE))
    pump(0.08)
    committed.clear()
    preedit.clear()
    if ic.process_key_event(ord("n"), 0, 0):
        print("Japanese PASSWORD purpose still handled keys", file=sys.stderr)
        return 1
    if any(preedit):
        print(f"Japanese PASSWORD purpose showed preedit: {preedit!r}", file=sys.stderr)
        return 1
    ic.set_content_type(int(IBus.InputPurpose.FREE_FORM), int(IBus.InputHints.NONE))
    pump(0.08)

    write_ja_prefs({})
    switch_engine("sora")
    pump(0.1)

    ic.focus_out()
    pump()

    user_dict_env = os.environ.get("IMECORE_USER_DICT")
    if user_dict_env:
        ud_path = Path(user_dict_env)
        bus.exit(False)
        deadline = time.monotonic() + 3.0
        while time.monotonic() < deadline and not ud_path.exists():
            time.sleep(0.02)
        if not ud_path.exists():
            print(f"expected user.dict flushed on exit at {ud_path}", file=sys.stderr)
            return 1
        ud_text = ud_path.read_text(encoding="utf-8")
        if "焱\tyan\t" not in ud_text:
            print(f"user.dict did not record 焱 under true syllable 'yan':\n{ud_text}", file=sys.stderr)
            return 1
        for raw_line in ud_text.splitlines():
            if not raw_line or raw_line.startswith("#"):
                continue
            cols = raw_line.split("\t")
            if len(cols) >= 2 and cols[1].startswith("v"):
                print(f"user.dict erroneously recorded v-mode raw key as pinyin: {raw_line!r}", file=sys.stderr)
                return 1

    print(f"ibus verify ({activate_elapsed * 1000:.0f}ms cold activate): committed", " / ".join(committed) if committed else "ok")
    return 0


if __name__ == "__main__":
    sys.exit(main())
