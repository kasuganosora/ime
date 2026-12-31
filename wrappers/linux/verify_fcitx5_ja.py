#!/usr/bin/env python3
"""Drive the Sora Japanese Fcitx5 source through a real Fcitx5 D-Bus input context and Kimpanel UI service."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time

import gi

gi.require_version("Gio", "2.0")
from gi.repository import Gio, GLib

CAP_PASSWORD = 1 << 3
CAP_PREEDIT = 1 << 1
CAP_FORMATTED_PREEDIT = 1 << 4
CAP_SURROUNDING_TEXT = 1 << 6

KEY_Return = 0xFF0D
KEY_Escape = 0xFF1B
KEY_KP_Space = 0xFF80
KEY_KP_Enter = 0xFF8D
KEY_KP_7 = 0xFFB7

IMPANEL2_XML = """
<node>
  <interface name="org.kde.impanel2">
    <method name="SetSpotRect">
      <arg type="i" name="x" direction="in"/>
      <arg type="i" name="y" direction="in"/>
      <arg type="i" name="w" direction="in"/>
      <arg type="i" name="h" direction="in"/>
    </method>
    <method name="SetRelativeSpotRect">
      <arg type="i" name="x" direction="in"/>
      <arg type="i" name="y" direction="in"/>
      <arg type="i" name="w" direction="in"/>
      <arg type="i" name="h" direction="in"/>
    </method>
    <method name="SetRelativeSpotRectV2">
      <arg type="i" name="x" direction="in"/>
      <arg type="i" name="y" direction="in"/>
      <arg type="i" name="w" direction="in"/>
      <arg type="i" name="h" direction="in"/>
      <arg type="d" name="scale" direction="in"/>
    </method>
    <method name="SetLookupTable">
      <arg type="as" name="label" direction="in"/>
      <arg type="as" name="text" direction="in"/>
      <arg type="as" name="attr" direction="in"/>
      <arg type="b" name="hasPrev" direction="in"/>
      <arg type="b" name="hasNext" direction="in"/>
      <arg type="i" name="cursor" direction="in"/>
      <arg type="i" name="layout" direction="in"/>
    </method>
  </interface>
</node>
"""


def pump(seconds=0.04):
    deadline = time.monotonic() + seconds
    ctx = GLib.MainContext.default()
    while time.monotonic() < deadline:
        while ctx.pending():
            ctx.iteration(False)
        time.sleep(0.005)


def wait_until(predicate, timeout=2.0):
    deadline = time.monotonic() + timeout
    ctx = GLib.MainContext.default()
    while time.monotonic() < deadline:
        while ctx.pending():
            ctx.iteration(False)
        if predicate():
            return True
        time.sleep(0.01)
    return predicate()


def fail(msg):
    print(msg, file=sys.stderr)
    return 1


def session_name_owner(bus, name):
    try:
        return bus.call_sync(
            "org.freedesktop.DBus",
            "/org/freedesktop/DBus",
            "org.freedesktop.DBus",
            "GetNameOwner",
            GLib.Variant("(s)", (name,)),
            GLib.VariantType("(s)"),
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        ).unpack()[0]
    except GLib.Error:
        return None


def main():
    bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
    package_retry = "--ja-package-retry" in sys.argv
    session_upgrade = "--ja-session-upgrade" in sys.argv

    kim_props = {}
    kim_tables = []
    kim_aux = []

    def parse_prop(prop_str):
        parts = prop_str.split(":", 4)
        while len(parts) < 5:
            parts.append("")
        kim_props[parts[0]] = {
            "raw": prop_str,
            "label": parts[1],
            "icon": parts[2],
            "tip": parts[3],
            "hint": parts[4],
        }

    def on_impanel_call(_conn, _sender, _path, _iface, method, params, invocation):
        if method == "SetLookupTable":
            labels, texts, _attrs, has_prev, has_next, cursor, layout = params.unpack()
            kim_tables.append({
                "labels": list(labels),
                "texts": list(texts),
                "has_prev": bool(has_prev),
                "has_next": bool(has_next),
                "cursor": int(cursor),
                "layout": int(layout),
            })
        invocation.return_value(None)

    node_info = Gio.DBusNodeInfo.new_for_xml(IMPANEL2_XML)
    bus.register_object("/org/kde/impanel", node_info.interfaces[0], on_impanel_call, None, None)

    def on_kimpanel_sig(_conn, _sender, _path, _iface, sig, params):
        args = params.unpack()
        if sig == "RegisterProperties":
            for p in args[0]:
                parse_prop(p)
        elif sig == "UpdateProperty":
            parse_prop(args[0])
        elif sig == "RemoveProperty":
            kim_props.pop(args[0], None)
        elif sig == "ShowAux":
            if not args[0]:
                kim_aux.append("")
        elif sig == "UpdateAux":
            kim_aux.append(args[0])
        elif sig == "ShowLookupTable":
            if not args[0]:
                kim_tables.append({
                    "labels": [],
                    "texts": [],
                    "has_prev": False,
                    "has_next": False,
                    "cursor": -1,
                    "layout": 0,
                })

    bus.signal_subscribe(
        None,
        "org.kde.kimpanel.inputmethod",
        None,
        "/kimpanel",
        None,
        Gio.DBusSignalFlags.NONE,
        on_kimpanel_sig,
    )

    bus.call_sync(
        "org.freedesktop.DBus",
        "/org/freedesktop/DBus",
        "org.freedesktop.DBus",
        "RequestName",
        GLib.Variant("(su)", ("org.kde.impanel", 0x4)),
        GLib.VariantType("(u)"),
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    )

    if not wait_until(
        lambda: bus.call_sync(
            "org.freedesktop.DBus",
            "/org/freedesktop/DBus",
            "org.freedesktop.DBus",
            "NameHasOwner",
            GLib.Variant("(s)", ("org.fcitx.Fcitx5",)),
            GLib.VariantType("(b)"),
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        ).unpack()[0],
        timeout=8.0,
    ):
        return fail("org.fcitx.Fcitx5 did not register on the isolated session bus")

    bus.emit_signal(None, "/org/kde/impanel", "org.kde.kimpanel", "PanelCreated", None)
    bus.emit_signal(None, "/org/kde/impanel", "org.kde.kimpanel", "PanelCreated2", None)
    pump(0.08)

    ims = bus.call_sync(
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
    entries = {im[0]: im for im in ims}
    if "sora" not in entries:
        return fail(f"Chinese Sora entry missing: {ims!r}")
    ja_im = entries.get("sora-ja")
    if ja_im is None:
        return fail(f"sora-ja input method is not registered: {ims!r}")
    if (
        ja_im[1] != "Sora 日本語"
        or ja_im[3] != "fcitx-sora"
        or ja_im[4] != "日"
        or ja_im[5] != "ja"
        or ja_im[6] is not True
    ):
        return fail(f"unexpected sora-ja IM metadata: {ja_im!r}")

    ic_path, _ = bus.call_sync(
        "org.fcitx.Fcitx5",
        "/org/freedesktop/portal/inputmethod",
        "org.fcitx.Fcitx.InputMethod1",
        "CreateInputContext",
        GLib.Variant("(a(ss))", ([("program", "imecore-ja-verify")],)),
        GLib.VariantType("(oay)"),
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    ).unpack()

    committed = []
    preedit = []

    def on_ic_sig(_conn, _sender, _path, _iface, sig, params):
        args = params.unpack()
        if sig == "CommitString":
            committed.append(args[0])
        elif sig == "UpdateFormattedPreedit":
            chunks, _cursor = args
            preedit.append("".join(s for s, _fmt in chunks))

    bus.signal_subscribe(
        "org.fcitx.Fcitx5",
        "org.fcitx.Fcitx.InputContext1",
        None,
        ic_path,
        None,
        Gio.DBusSignalFlags.NONE,
        on_ic_sig,
    )

    def set_caps(caps):
        bus.call_sync(
            "org.fcitx.Fcitx5",
            ic_path,
            "org.fcitx.Fcitx.InputContext1",
            "SetCapability",
            GLib.Variant("(t)", (caps,)),
            None,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def focus_in():
        bus.call_sync(
            "org.fcitx.Fcitx5",
            ic_path,
            "org.fcitx.Fcitx.InputContext1",
            "FocusIn",
            None,
            None,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def focus_out():
        bus.call_sync(
            "org.fcitx.Fcitx5",
            ic_path,
            "org.fcitx.Fcitx.InputContext1",
            "FocusOut",
            None,
            None,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def raw_key(sym, state=0, release=False):
        handled = bus.call_sync(
            "org.fcitx.Fcitx5",
            ic_path,
            "org.fcitx.Fcitx.InputContext1",
            "ProcessKeyEvent",
            GLib.Variant("(uuubu)", (sym, 0, state, release, 0)),
            GLib.VariantType("(b)"),
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        ).unpack()[0]
        pump(0.025)
        return handled

    def press(sym, state=0):
        if not raw_key(sym, state, False):
            raise RuntimeError(f"engine did not handle key {sym:#x} with modifiers {state:#x}")

    def type_keys(keys):
        for ch in keys:
            press(ord(ch), 0)

    def type_keys_when_ready(keys, timeout=90.0):
        if not keys:
            return True
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            # A letter sent while the Japanese pack is still loading enters
            # passthrough mode. Send a non-word key first so the probe cannot
            # keep that state active after an asynchronous load completes.
            raw_key(KEY_Escape)
            if raw_key(ord(keys[0])):
                type_keys(keys[1:])
                return True
            pump(0.1)
        return False

    def kim_select(idx):
        bus.emit_signal(None, "/org/kde/impanel", "org.kde.impanel", "SelectCandidate", GLib.Variant("(i)", (idx,)))
        pump(0.05)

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

    base_caps = CAP_PREEDIT | CAP_FORMATTED_PREEDIT | CAP_SURROUNDING_TEXT
    set_caps(base_caps)
    focus_in()
    set_current_im("sora-ja")

    if not wait_until(lambda: current_im() == "sora-ja", 1.5):
        return fail(f"default Japanese input source is {current_im()!r}")
    if not wait_until(
        lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "日",
        timeout=2.0,
    ):
        return fail(f"sora-ja status missing 日: {kim_props!r}")
    pump(0.3)
    if "--missing" in sys.argv or package_retry:
        if package_retry and os.environ.get("SORA_JA_DATA_DIR", ""):
            return fail("package retry mode requires SORA_JA_DATA_DIR to be unset")
        if package_retry and (
            Path("/usr/share/imecore/ja/current").exists()
            or Path("/usr/share/imecore/ja/manifest.json").exists()
        ):
            return fail("package retry mode requires the Japanese data package to be absent")
        if not wait_until(
            lambda: any("読み込めません" in item for item in kim_aux), 3.0
        ):
            return fail(f"missing Japanese data produced no failure hint: aux={kim_aux!r}")
        if raw_key(ord("n")):
            return fail("missing Japanese data still consumed a letter key")
        if any(preedit):
            return fail(f"missing Japanese data unexpectedly produced preedit: {preedit!r}")
        if not package_retry:
            override = os.environ.get("SORA_JA_DATA_DIR", "")
            if not override:
                return fail("fixture retry mode requires SORA_JA_DATA_DIR to point at the missing directory")
            missing_dir = Path(override)
            if missing_dir.exists():
                return fail(f"fixture retry mode requires an absent data directory, got {missing_dir}")
            fixture = (
                Path(__file__).resolve().parents[2]
                / "capi"
                / "tests"
                / "fixtures"
                / "ja-synthetic"
            )
            if not fixture.is_dir():
                return fail(f"Japanese fixture is missing at {fixture}")

            set_current_im("sora")
            if not wait_until(lambda: current_im() == "sora", 1.5):
                return fail(f"Chinese source did not activate while Japanese data was missing: {current_im()!r}")
            if not wait_until(
                lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "中",
                1.5,
            ):
                return fail(f"Chinese status missing while Japanese data was absent: {kim_props!r}")
            committed.clear()
            if not type_keys_when_ready("nihao "):
                return fail("Chinese engine did not accept keys while Japanese data was missing")
            if committed[-1:] != ["你好"]:
                return fail(f"Chinese input while Japanese data was missing = {committed[-1:]!r}")

            shutil.copytree(fixture, missing_dir)
            set_current_im("sora-ja")
            if not wait_until(lambda: current_im() == "sora-ja", 1.5):
                return fail("sora-ja did not reactivate after the fixture became available")
            committed.clear()
            if not type_keys_when_ready("hon"):
                return fail("sora-ja did not accept keys after the fixture retry")
            press(KEY_KP_Space)
            press(KEY_KP_Enter)
            if committed != ["本"]:
                return fail(f"sora-ja retry conversion = {committed!r}, want ['本']")
            print(
                "fcitx5 ja verify (missing data): failure hint, pass-through, "
                "Chinese isolation and same-process retry ok"
            )
            return 0

        install_command = os.environ.get("SORA_JA_RETRY_INSTALL_CMD", "")
        if not install_command:
            return fail("package retry mode requires SORA_JA_RETRY_INSTALL_CMD")
        engine_owner = session_name_owner(bus, "org.fcitx.Fcitx5")
        if not engine_owner:
            return fail("Fcitx5 process has no bus owner before package install")

        # The Chinese entry must remain usable while the Japanese pack is missing.
        set_current_im("sora")
        if not wait_until(lambda: current_im() == "sora", 1.5):
            return fail(f"Chinese source did not activate: {current_im()!r}")
        if not wait_until(
            lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "中",
            1.5,
        ):
            return fail(f"Chinese status missing after Japanese failure: {kim_props!r}")
        committed.clear()
        if not type_keys_when_ready("nihao "):
            return fail("Chinese engine did not accept keys before the Japanese package install")
        if committed[-1:] != ["你好"]:
            return fail(f"Chinese input after Japanese failure = {committed[-1:]!r}")

        subprocess.run(install_command, shell=True, check=True)
        missing_manifest = Path("/usr/share/imecore/ja/current/manifest.json")
        if not missing_manifest.is_file():
            return fail(f"package install did not create {missing_manifest}")
        if session_name_owner(bus, "org.fcitx.Fcitx5") != engine_owner:
            return fail("Fcitx5 process changed during Japanese data package install")

        # Reactivation retries the failed load in the existing daemon process.
        set_current_im("sora-ja")
        if not wait_until(lambda: current_im() == "sora-ja", 1.5):
            return fail("sora-ja did not reactivate after the Japanese pack was installed")
        if not wait_until(
            lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "日",
            3.0,
        ):
            return fail(f"sora-ja did not recover after package install: {kim_props!r}")
        committed.clear()
        if not type_keys_when_ready("hon"):
            return fail(
                "sora-ja did not accept keys after the Japanese package install: "
                f"current_im={current_im()!r} props={kim_props!r} aux={kim_aux[-3:]!r}"
            )
        press(KEY_KP_Space)
        press(KEY_KP_Enter)
        if committed != ["本"]:
            return fail(f"sora-ja retry conversion = {committed!r}, want ['本']")
        if session_name_owner(bus, "org.fcitx.Fcitx5") != engine_owner:
            return fail("Fcitx5 process changed while retrying Japanese input")
        print(
            f"fcitx5 ja verify (installed package retry, process owner {engine_owner}): "
            "failure hint, pass-through, Chinese isolation, package install and retry ok"
        )
        return 0

    if session_upgrade:
        if os.environ.get("SORA_JA_DATA_DIR", ""):
            return fail("session upgrade mode requires SORA_JA_DATA_DIR to be unset")
        current = Path("/usr/share/imecore/ja/current")
        if not (current / "manifest.json").is_file():
            return fail(f"session upgrade mode requires an installed pack at {current}")
        upgrade_command = os.environ.get("SORA_JA_UPGRADE_CMD", "")
        if not upgrade_command:
            return fail("session upgrade mode requires SORA_JA_UPGRADE_CMD")
        old_data = current.resolve()
        engine_owner = session_name_owner(bus, "org.fcitx.Fcitx5")
        if not engine_owner:
            return fail("Fcitx5 process has no bus owner before the package upgrade")

        raw_key(KEY_Escape)
        committed.clear()
        preedit.clear()
        kim_tables.clear()
        if not type_keys_when_ready("hon "):
            return fail("sora-ja did not accept keys before the package upgrade")
        if not wait_until(
            lambda: bool(kim_tables)
            and len(kim_tables[-1]["texts"]) > 1
            and any("本" in text for text in kim_tables[-1]["texts"]),
            1.5,
        ):
            return fail(
                f"session upgrade test produced no multi-candidate snapshot: {kim_tables[-1:]!r}"
            )
        candidates_before = list(kim_tables[-1]["texts"])
        preedit_before = preedit[-1] if preedit else ""
        if not preedit_before:
            return fail("session upgrade test has no visible preedit before the package upgrade")

        subprocess.run(upgrade_command, shell=True, check=True)
        if not current.is_symlink():
            return fail(f"{current} is not a versioned package symlink after the upgrade")
        new_data = current.resolve()
        if new_data == old_data:
            return fail("Japanese data version did not change during the package upgrade")
        if old_data.exists():
            return fail(f"old Japanese data directory survived the upgrade: {old_data}")
        if session_name_owner(bus, "org.fcitx.Fcitx5") != engine_owner:
            return fail("Fcitx5 process changed during the Japanese package upgrade")

        pump(0.2)
        if not kim_tables or kim_tables[-1]["texts"] != candidates_before:
            return fail(
                f"candidate snapshot changed across package upgrade: before={candidates_before!r} "
                f"after={kim_tables[-1:]!r}"
            )
        if not preedit or preedit[-1] != preedit_before:
            return fail(
                f"preedit changed across package upgrade: before={preedit_before!r} "
                f"after={preedit[-1:]!r}"
            )

        committed.clear()
        press(KEY_Return)
        if not wait_until(lambda: committed == ["本"], 1.5):
            return fail(f"existing session commit after package upgrade = {committed!r}, want ['本']")
        if session_name_owner(bus, "org.fcitx.Fcitx5") != engine_owner:
            return fail("Fcitx5 process changed while using the old snapshot")
        print(
            f"fcitx5 ja verify (session upgrade, process owner {engine_owner}): "
            "preedit, candidates and commit survived package upgrade with the old pack removed"
        )
        return 0

    def ja_load_settled():
        if any("読み込めません" in item for item in kim_aux):
            return True
        return not kim_aux or kim_aux[-1] == ""

    if not wait_until(ja_load_settled, 60.0):
        return fail(f"sora-ja pack did not finish loading within 60s: aux={kim_aux!r}")
    if any("読み込めません" in item for item in kim_aux):
        return fail(f"sora-ja failed to load Japanese pack: aux={kim_aux!r}")

    if kim_props.get("/Fcitx/sora-punct", {}).get("label") != "、。":
        return fail(f"unexpected Japanese punctuation status: {kim_props.get('/Fcitx/sora-punct')!r}")
    if kim_props.get("/Fcitx/sora-width", {}).get("label") != "半":
        return fail(f"unexpected Japanese width status: {kim_props.get('/Fcitx/sora-width')!r}")
    if "/Fcitx/sora-trad" in kim_props:
        return fail("TradMode remained visible for sora-ja")

    config = Path(os.environ["XDG_CONFIG_HOME"]) / "imecore" / "preferences.json"
    config.parent.mkdir(parents=True, exist_ok=True)

    def write_prefs(payload):
        tmp = config.with_name(".prefs-ja.tmp")
        tmp.write_text(json.dumps(payload), encoding="utf-8")
        tmp.replace(config)
        pump(0.1)

    # Live Japanese preferences apply without a refocus and leave other fields at defaults.
    write_prefs({"ja_english": True})
    if not wait_until(
        lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "英",
        1.5,
    ):
        return fail(f"ja_english hot reload did not sync status: {kim_props!r}")
    write_prefs({})
    if not wait_until(
        lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "日",
        1.5,
    ):
        return fail(f"clearing ja_english did not restore 日: {kim_props!r}")

    write_prefs({"ja_ascii_punctuation": True})
    if not wait_until(
        lambda: kim_props.get("/Fcitx/sora-punct", {}).get("label") == ",.",
        1.5,
    ):
        return fail(f"ja_ascii_punctuation hot reload failed: {kim_props!r}")
    write_prefs({"ja_full_width": True})
    if not wait_until(
        lambda: kim_props.get("/Fcitx/sora-width", {}).get("label") == "全",
        1.5,
    ):
        return fail(f"ja_full_width hot reload failed: {kim_props!r}")
    write_prefs({})
    if not wait_until(
        lambda: kim_props.get("/Fcitx/sora-punct", {}).get("label") == "、。"
        and kim_props.get("/Fcitx/sora-width", {}).get("label") == "半",
        1.5,
    ):
        return fail(f"clearing Japanese mode preferences failed: {kim_props!r}")

    write_prefs({"ja_page_size": 2})
    raw_key(KEY_Escape)
    kim_tables.clear()
    type_keys("nihongo ")
    if not wait_until(
        lambda: bool(kim_tables) and len(kim_tables[-1]["texts"]) == 2, 1.5
    ):
        return fail(f"ja_page_size=2 was not applied: {kim_tables[-1:]!r}")
    press(KEY_Escape)
    write_prefs({})
    pump(0.1)
    kim_tables.clear()
    type_keys("nihongo ")
    if not wait_until(
        lambda: bool(kim_tables) and len(kim_tables[-1]["texts"]) > 2, 1.5
    ):
        return fail(f"ja_page_size reset did not restore the default page: {kim_tables[-1:]!r}")
    press(KEY_Escape)

    write_prefs({"ja_show_reading": True})
    raw_key(KEY_Escape)
    kim_tables.clear()
    type_keys("nihongo ")
    if not wait_until(
        lambda: bool(kim_tables)
        and "日本語 (にほんご)" in kim_tables[-1]["texts"],
        1.5,
    ):
        return fail(f"ja_show_reading details missing: {kim_tables[-1:]!r}")
    press(KEY_Escape)
    write_prefs({})
    pump(0.1)

    # Preedit, conversion, and direct commit.
    raw_key(KEY_Escape)
    committed.clear()
    preedit.clear()
    kim_tables.clear()
    type_keys("nihongo")
    if not any("にほんご" in item for item in preedit):
        return fail(f"missing Japanese preedit: {preedit!r}")
    type_keys(" ")
    if not wait_until(
        lambda: bool(kim_tables and "日本語" in kim_tables[-1]["texts"]), 1.5
    ):
        return fail(f"Japanese candidates missing 日本語: {kim_tables[-1:]!r}")
    committed.clear()
    press(KEY_Return)
    if committed != ["日本語"]:
        return fail(f"Japanese nihongo commit = {committed!r}, want 日本語")

    # Kimpanel candidate click.
    raw_key(KEY_Escape)
    committed.clear()
    kim_tables.clear()
    type_keys("nihongo ")
    if not wait_until(
        lambda: bool(kim_tables and "日本語" in kim_tables[-1]["texts"]), 1.5
    ):
        return fail(f"Japanese conversion candidates missing: {kim_tables[-1:]!r}")
    kim_select(kim_tables[-1]["texts"].index("日本語"))
    if not wait_until(lambda: committed == ["日本語"], 1.5):
        return fail(f"Japanese Kimpanel select = {committed!r}, want 日本語")

    # Raw Enter, Escape, and keypad normalization.
    committed.clear()
    type_keys("hon")
    press(KEY_Return)
    if committed != ["ほん"]:
        return fail(f"Japanese raw Enter = {committed!r}, want ほん")
    committed.clear()
    type_keys("hon")
    raw_key(KEY_Escape)
    pump(0.05)
    if committed:
        return fail(f"Japanese Escape unexpectedly committed {committed!r}")

    committed.clear()
    type_keys("hon")
    press(KEY_KP_Space)
    press(KEY_KP_Enter)
    if committed != ["本"]:
        return fail(f"Japanese keypad convert/commit = {committed!r}, want 本")

    # Chinese and Japanese sessions in one context are independent.
    raw_key(KEY_Escape)
    set_current_im("sora")
    if not wait_until(lambda: current_im() == "sora", 1.5):
        return fail(f"switching to sora failed: {current_im()!r}")
    if not wait_until(
        lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "中",
        1.5,
    ):
        return fail(f"Chinese status not restored: {kim_props.get('/Fcitx/sora-input-mode')!r}")
    committed.clear()
    type_keys("nihao ")
    if committed[-1:] != ["你好"]:
        return fail(f"Chinese after Japanese = {committed[-1:]!r}, want 你好")

    set_current_im("sora-ja")
    if not wait_until(lambda: current_im() == "sora-ja", 1.5):
        return fail(f"switching back to sora-ja failed: {current_im()!r}")
    pump(0.15)
    committed.clear()
    type_keys("hon")
    press(KEY_Return)
    if committed != ["ほん"]:
        return fail(f"Japanese after Chinese = {committed!r}, want ほん")

    # Explicit source switch commits the selected Japanese candidate once.
    raw_key(KEY_Escape)
    committed.clear()
    type_keys("nihongo ")
    pump(0.05)
    set_current_im("sora")
    if not wait_until(lambda: current_im() == "sora", 1.5):
        return fail(f"switch-commit to sora failed: {current_im()!r}")
    pump(0.2)
    if committed != ["日本語"]:
        return fail(f"source switch while composing = {committed!r}, want 日本語 once")

    # Focus loss cancels; refocus can compose again.
    set_current_im("sora-ja")
    if not wait_until(lambda: current_im() == "sora-ja", 1.5):
        return fail(f"switch for focus test failed: {current_im()!r}")
    pump(0.1)
    committed.clear()
    type_keys("nihongo")
    focus_out()
    pump(0.1)
    if committed:
        return fail(f"focus loss committed Japanese text {committed!r}")
    focus_in()
    pump(0.1)
    committed.clear()
    type_keys("hon")
    press(KEY_Return)
    if committed != ["ほん"]:
        return fail(f"Japanese after refocus = {committed!r}, want ほん")

    # A password field bypasses Japanese input without a hint-taking session.
    set_caps(base_caps | CAP_PASSWORD)
    pump(0.05)
    if raw_key(ord("n")):
        return fail("CAP_PASSWORD still handled Japanese keys")
    set_caps(base_caps)
    pump(0.05)

    print("fcitx5 ja verify: japanese session, candidates, switching, focus and bypass ok")
    return 0


if __name__ == "__main__":
    sys.exit(main())
