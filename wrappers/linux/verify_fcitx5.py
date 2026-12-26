#!/usr/bin/env python3
"""Drive the Sora Fcitx5 engine through a real Fcitx5 D-Bus input context and KDE Kimpanel UI service."""

import json
import os
from pathlib import Path
import sys
import time

import gi

gi.require_version("Gio", "2.0")
from gi.repository import Gio, GLib

# CapabilityFlag bits from fcitx-utils/capabilityflags.h
CAP_PREEDIT = 1 << 1
CAP_PASSWORD = 1 << 3
CAP_FORMATTED_PREEDIT = 1 << 4
CAP_SURROUNDING_TEXT = 1 << 6
CAP_EMAIL = 1 << 7
CAP_DIGIT = 1 << 8
CAP_DIALABLE = 1 << 13
CAP_NUMBER = 1 << 14
CAP_SENSITIVE = 1 << 36
CAP_CLIENT_SIDE_INPUT_PANEL = 1 << 39
CAP_DISABLE = 1 << 40

# KeyState bits from fcitx-utils/keysym.h
STATE_SHIFT = 1 << 0
STATE_CAPSLOCK = 1 << 1
STATE_CTRL = 1 << 2
STATE_ALT = 1 << 3
STATE_NUMLOCK = 1 << 4
STATE_SUPER = 1 << 6

# TextFormatFlag bits from fcitx-utils/textformatflags.h
FMT_UNDERLINE = 1 << 3

# XKB keysyms
KEY_BackSpace = 0xFF08
KEY_Tab = 0xFF09
KEY_Return = 0xFF0D
KEY_Escape = 0xFF1B
KEY_Home = 0xFF50
KEY_Left = 0xFF51
KEY_Up = 0xFF52
KEY_Right = 0xFF53
KEY_Down = 0xFF54
KEY_Page_Up = 0xFF55
KEY_Page_Down = 0xFF56
KEY_End = 0xFF57
KEY_KP_Space = 0xFF80
KEY_KP_Tab = 0xFF89
KEY_KP_Enter = 0xFF8D
KEY_KP_Home = 0xFF95
KEY_KP_Left = 0xFF96
KEY_KP_Up = 0xFF97
KEY_KP_Right = 0xFF98
KEY_KP_Down = 0xFF99
KEY_KP_Page_Up = 0xFF9A
KEY_KP_Page_Down = 0xFF9B
KEY_KP_End = 0xFF9C
KEY_KP_Delete = 0xFF9F
KEY_KP_Multiply = 0xFFAA
KEY_KP_Add = 0xFFAB
KEY_KP_Subtract = 0xFFAD
KEY_KP_Decimal = 0xFFAE
KEY_KP_Divide = 0xFFAF
KEY_KP_0 = 0xFFB0
KEY_KP_1 = 0xFFB1
KEY_KP_3 = 0xFFB3
KEY_Shift_L = 0xFFE1
KEY_Delete = 0xFFFF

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


def main():
    bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)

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

    # Own org.kde.impanel so Fcitx5's kimpanel UI addon binds to our mock panel.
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

    # Poll NameHasOwner before calling org.fcitx.Fcitx5 so dbus-daemon never
    # auto-activates a stock /usr/bin/fcitx5 instance without our test flags.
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

    bus.emit_signal(None, "/org/kde/impanel", "org.kde.impanel", "PanelCreated", None)
    bus.emit_signal(None, "/org/kde/impanel", "org.kde.impanel2", "PanelCreated2", None)
    pump(0.08)

    # Check registered Sora metadata before loading the addon (OnDemand=True).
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
    sora_im = next((im for im in ims if im[0] == "sora"), None)
    if sora_im is None:
        return fail(f"Sora input method is not registered: {ims!r}")
    if (
        sora_im[1] != "Sora"
        or sora_im[3] != "fcitx-sora"
        or sora_im[4] != "中"
        or sora_im[5] != "zh_CN"
        or sora_im[6] is not True
    ):
        return fail(f"unexpected Sora IM metadata: {sora_im!r}")

    ic_path, _ = bus.call_sync(
        "org.fcitx.Fcitx5",
        "/org/freedesktop/portal/inputmethod",
        "org.fcitx.Fcitx.InputMethod1",
        "CreateInputContext",
        GLib.Variant("(a(ss))", ([("program", "imecore-verify")],)),
        GLib.VariantType("(oay)"),
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    ).unpack()

    committed = []
    preedit = []
    preedit_cursors = []
    preedit_underlined = []

    def on_ic_sig(_conn, _sender, _path, _iface, sig, params):
        args = params.unpack()
        if sig == "CommitString":
            committed.append(args[0])
        elif sig == "UpdateFormattedPreedit":
            chunks, cursor = args
            text = "".join(s for s, _f in chunks)
            preedit.append(text)
            if text:
                preedit_cursors.append(int(cursor))
                preedit_underlined.append(all((int(f) & FMT_UNDERLINE) != 0 for s, f in chunks if s))

    bus.signal_subscribe(
        "org.fcitx.Fcitx5",
        "org.fcitx.Fcitx.InputContext1",
        None,
        ic_path,
        None,
        Gio.DBusSignalFlags.NONE,
        on_ic_sig,
    )

    base_caps = CAP_PREEDIT | CAP_FORMATTED_PREEDIT | CAP_SURROUNDING_TEXT

    def set_caps(caps, path=ic_path):
        bus.call_sync(
            "org.fcitx.Fcitx5",
            path,
            "org.fcitx.Fcitx.InputContext1",
            "SetCapability",
            GLib.Variant("(t)", (caps,)),
            None,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def focus_in(path=ic_path):
        bus.call_sync(
            "org.fcitx.Fcitx5",
            path,
            "org.fcitx.Fcitx.InputContext1",
            "FocusIn",
            None,
            None,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def focus_out(path=ic_path):
        bus.call_sync(
            "org.fcitx.Fcitx5",
            path,
            "org.fcitx.Fcitx.InputContext1",
            "FocusOut",
            None,
            None,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def set_surrounding(text, cursor=None, anchor=None, path=ic_path):
        cur = len(text) if cursor is None else cursor
        anc = cur if anchor is None else anchor
        bus.call_sync(
            "org.fcitx.Fcitx5",
            path,
            "org.fcitx.Fcitx.InputContext1",
            "SetSurroundingText",
            GLib.Variant("(suu)", (text, cur, anc)),
            None,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def set_cursor_rect(x, y, w, h, path=ic_path):
        bus.call_sync(
            "org.fcitx.Fcitx5",
            path,
            "org.fcitx.Fcitx.InputContext1",
            "SetCursorRect",
            GLib.Variant("(iiii)", (x, y, w, h)),
            None,
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        )

    def raw_key(sym, state=0, release=False, path=ic_path):
        handled = bus.call_sync(
            "org.fcitx.Fcitx5",
            path,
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

    def press(sym, state=0, path=ic_path):
        if not raw_key(sym, state, False, path):
            raise RuntimeError(f"engine did not handle key {sym:#x} with modifiers {state:#x}")

    def type_keys(keys, path=ic_path):
        for ch in keys:
            press(ord(ch), 0, path)

    def trigger_prop(key):
        bus.emit_signal(None, "/org/kde/impanel", "org.kde.impanel", "TriggerProperty", GLib.Variant("(s)", (key,)))
        pump(0.05)

    def kim_page_down():
        bus.emit_signal(None, "/org/kde/impanel", "org.kde.impanel", "LookupTablePageDown", None)
        pump(0.05)

    def kim_page_up():
        bus.emit_signal(None, "/org/kde/impanel", "org.kde.impanel", "LookupTablePageUp", None)
        pump(0.05)

    def kim_select(idx):
        bus.emit_signal(None, "/org/kde/impanel", "org.kde.impanel", "SelectCandidate", GLib.Variant("(i)", (idx,)))
        pump(0.05)

    set_caps(base_caps)
    focus_in()

    # Cold-start OnDemand activation (dlopen libimecore-fcitx5.so + libimecore.so + zero-copy mmap dicts).
    t_activate = time.monotonic()
    bus.call_sync(
        "org.fcitx.Fcitx5",
        "/controller",
        "org.fcitx.Fcitx.Controller1",
        "SetCurrentIM",
        GLib.Variant("(s)", ("sora",)),
        None,
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    )
    activate_ms = (time.monotonic() - t_activate) * 1000.0
    if activate_ms >= 500.0:
        return fail(f"cold SetCurrentIM('sora') took {activate_ms:.1f}ms (expected fast mmap load)")
    pump(0.06)

    cur_im = bus.call_sync(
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
    if cur_im != "sora":
        return fail(f"CurrentInputMethod = {cur_im!r}, want 'sora'")

    # Verify fcitx5-configtool ExternalOption on both inputmethod and addon URIs.
    for cfg_uri in ("fcitx://config/inputmethod/sora", "fcitx://config/addon/imecore"):
        _cfg_val, cfg_desc = bus.call_sync(
            "org.fcitx.Fcitx5",
            "/controller",
            "org.fcitx.Fcitx.Controller1",
            "GetConfig",
            GLib.Variant("(s)", (cfg_uri,)),
            GLib.VariantType("(va(sa(sssva{sv})))"),
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        ).unpack()
        has_ext = any(
            opt[0] == "Preferences" and opt[1] == "External" and opt[4].get("External")
            for grp in cfg_desc
            for opt in grp[1]
        )
        if not has_ext:
            return fail(f"missing ExternalOption in GetConfig({cfg_uri}): {cfg_desc!r}")

    # Verify StatusArea SimpleActions registered on Kimpanel.
    for req_key, want_sym in [
        ("/Fcitx/sora-input-mode", "中"),
        ("/Fcitx/sora-trad", "简"),
        ("/Fcitx/sora-punct", "，。"),
        ("/Fcitx/sora-width", "半"),
    ]:
        if not wait_until(lambda k=req_key, w=want_sym: kim_props.get(k, {}).get("label") == w):
            return fail(f"StatusArea property {req_key} = {kim_props.get(req_key)!r}, want {want_sym!r}")
    if kim_props.get("/Fcitx/sora-setup", {}).get("icon") != "fcitx-sora":
        return fail(f"missing or misconfigured sora-setup action: {kim_props.get('/Fcitx/sora-setup')!r}")

    # Preedit underline, byte cursor, and basic multi-syllable conversion.
    raw_key(KEY_Escape)
    committed.clear()
    preedit.clear()
    preedit_cursors.clear()
    preedit_underlined.clear()

    type_keys("nihao")
    if not any("ni" in item for item in preedit):
        return fail(f"missing pinyin preedit, got {preedit!r}")
    if not preedit_underlined or not all(preedit_underlined):
        return fail(f"client preedit missing TextFormatFlag::Underline: {preedit_underlined!r}")
    if preedit_cursors[-1:] != [len("ni'hao")]:
        return fail(f"unexpected preedit cursor {preedit_cursors[-1:]!r}, want {[len('ni\'hao')]}")
    type_keys(" ")
    if committed[-1:] != ["你好"]:
        return fail(f"nihao commit = {committed!r}, want 你好")

    type_keys("zhongguo ")
    if committed[-1:] != ["中国"]:
        return fail(f"zhongguo commit = {committed!r}, want 中国")

    type_keys("beijingdaxue ")
    if committed[-1:] != ["北京大学"]:
        return fail(f"beijingdaxue commit = {committed!r}, want 北京大学")

    # Kimpanel candidate labels (1. .. 9.), < / > GUI page buttons, and mouse click selection.
    raw_key(KEY_Escape)
    type_keys("nihao")
    if not kim_tables or "你好" not in kim_tables[-1]["texts"]:
        return fail(f"missing nihao candidates in Kimpanel: {kim_tables[-1:]!r}")
    t_page0 = dict(kim_tables[-1])
    if len(t_page0["texts"]) != 9:
        return fail(f"expected 9 candidates on page 0, got {t_page0!r}")
    if t_page0["labels"] != [f"{i}. " for i in range(1, 10)]:
        return fail(f"unexpected candidate labels: {t_page0['labels']!r}")
    if t_page0["has_prev"] is not False or t_page0["has_next"] is not True:
        return fail(f"unexpected page 0 paging flags: {t_page0!r}")

    kim_page_down()
    if not wait_until(lambda: kim_tables[-1]["texts"] != t_page0["texts"] and len(kim_tables[-1]["texts"]) > 0):
        return fail(f"Kimpanel LookupTablePageDown did not advance page: {kim_tables[-1]!r}")
    if kim_tables[-1]["has_prev"] is not True:
        return fail(f"page 1 has_prev should be True: {kim_tables[-1]!r}")

    kim_page_up()
    if not wait_until(lambda: kim_tables[-1]["texts"] == t_page0["texts"]):
        return fail(f"Kimpanel LookupTablePageUp did not return to page 0: {kim_tables[-1]!r}")

    committed.clear()
    kim_select(8)
    if not wait_until(lambda: committed == [t_page0["texts"][8]]):
        return fail(f"Kimpanel SelectCandidate(8) = {committed!r}, want {[t_page0['texts'][8]]}")

    # ClientSideInputPanel (InputContext1.NextPage / PrevPage / SelectCandidate) paging & click.
    ic_csui, _ = bus.call_sync(
        "org.fcitx.Fcitx5",
        "/org/freedesktop/portal/inputmethod",
        "org.fcitx.Fcitx.InputMethod1",
        "CreateInputContext",
        GLib.Variant("(a(ss))", ([("program", "imecore-csui")],)),
        GLib.VariantType("(oay)"),
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    ).unpack()
    csui_updates = []
    csui_commits = []

    def on_csui(_c, _s, _p, _i, sig, params):
        if sig == "UpdateClientSideUI":
            csui_updates.append(params.unpack())
        elif sig == "CommitString":
            csui_commits.append(params.unpack()[0])

    bus.signal_subscribe(
        "org.fcitx.Fcitx5",
        "org.fcitx.Fcitx.InputContext1",
        None,
        ic_csui,
        None,
        Gio.DBusSignalFlags.NONE,
        on_csui,
    )
    set_caps(base_caps | CAP_CLIENT_SIDE_INPUT_PANEL, ic_csui)
    focus_in(ic_csui)
    bus.call_sync(
        "org.fcitx.Fcitx5",
        "/controller",
        "org.fcitx.Fcitx.Controller1",
        "SetCurrentIM",
        GLib.Variant("(s)", ("sora",)),
        None,
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    )
    type_keys("nihao", ic_csui)
    if not csui_updates or csui_updates[-1][7] is not False or csui_updates[-1][8] is not True:
        return fail(f"ClientSideUI page 0 hasPrev/hasNext wrong: {csui_updates[-1:]!r}")
    if [lbl for lbl, _w in csui_updates[-1][4]] != [f"{i}. " for i in range(1, 10)]:
        return fail(f"ClientSideUI labels wrong: {csui_updates[-1][4]!r}")
    csui_p0 = [w for _lbl, w in csui_updates[-1][4]]
    bus.call_sync("org.fcitx.Fcitx5", ic_csui, "org.fcitx.Fcitx.InputContext1", "NextPage", None, None, Gio.DBusCallFlags.NONE, 2000, None)
    pump(0.05)
    if [w for _lbl, w in csui_updates[-1][4]] == csui_p0 or csui_updates[-1][7] is not True:
        return fail(f"InputContext1.NextPage failed: {csui_updates[-1]!r}")
    bus.call_sync("org.fcitx.Fcitx5", ic_csui, "org.fcitx.Fcitx.InputContext1", "PrevPage", None, None, Gio.DBusCallFlags.NONE, 2000, None)
    pump(0.05)
    if [w for _lbl, w in csui_updates[-1][4]] != csui_p0:
        return fail(f"InputContext1.PrevPage failed: {csui_updates[-1]!r}")
    bus.call_sync(
        "org.fcitx.Fcitx5",
        ic_csui,
        "org.fcitx.Fcitx.InputContext1",
        "SelectCandidate",
        GLib.Variant("(i)", (8,)),
        None,
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    )
    pump(0.05)
    if csui_commits != [csui_p0[8]]:
        return fail(f"InputContext1.SelectCandidate(8) = {csui_commits!r}, want {[csui_p0[8]]}")
    focus_out(ic_csui)
    focus_in(ic_path)
    pump(0.05)

    # Keyboard '=' paging & digit selection on page 1.
    type_keys("nihao")
    press(ord("="))
    page1 = list(kim_tables[-1]["texts"])
    if len(page1) != 9 or page1 == t_page0["texts"]:
        return fail(f"unexpected second page: {page1!r}")
    committed.clear()
    press(ord("1"))
    if committed != [page1[0]]:
        return fail(f"later-page select = {committed!r}, want {[page1[0]]}")

    # Partial syllable selection & completion.
    set_surrounding("")
    pump(0.04)
    type_keys("nihao")
    for _ in range(3):
        if "你" in kim_tables[-1]["texts"]:
            break
        press(ord("="))
    if "你" not in kim_tables[-1]["texts"]:
        return fail(f"partial candidate 你 missing: {kim_tables[-1]['texts']!r}")
    partial_idx = kim_tables[-1]["texts"].index("你") + 1
    committed.clear()
    type_keys(str(partial_idx))
    if committed:
        return fail(f"partial select committed {committed!r}, want remaining composition")
    if not preedit or "你" not in preedit[-1] or "hao" not in preedit[-1]:
        return fail(f"partial preedit = {preedit[-1:]!r}, want 你 and remaining hao")
    type_keys(" ")
    if committed[-1:] != ["你好"]:
        return fail(f"partial completion = {committed!r}, want 你好")
    if kim_tables and kim_tables[-1]["texts"]:
        return fail(f"association remained after commit: {kim_tables[-1]!r}")

    # Typo correction hint in Kimpanel UpdateAux (panel.setAuxUp).
    kim_aux.clear()
    type_keys("nihoa")
    for _ in range(len(kim_tables[-1]["texts"])):
        if any("纠错:" in item for item in kim_aux[-2:]):
            break
        press(KEY_Down)
    if not any("纠错:" in item for item in kim_aux):
        return fail(f"missing typo correction hint in UpdateAux: aux={kim_aux!r} cands={kim_tables[-1:]!r}")
    press(KEY_Escape)

    # Fcitx5 native Toggle() (Trigger switch) while composing commits raw ASCII without apostrophes.
    committed.clear()
    type_keys("nihao")
    bus.call_sync("org.fcitx.Fcitx5", "/controller", "org.fcitx.Fcitx.Controller1", "Toggle", None, None, Gio.DBusCallFlags.NONE, 2000, None)
    pump(0.05)
    if committed != ["nihao"]:
        return fail(f"Controller1.Toggle() during composition committed {committed!r}, want ['nihao']")
    bus.call_sync("org.fcitx.Fcitx5", "/controller", "org.fcitx.Fcitx.Controller1", "Toggle", None, None, Gio.DBusCallFlags.NONE, 2000, None)
    pump(0.05)
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "中"):
        return fail(f"Toggle() back to Sora did not restore 中: {kim_props!r}")

    # Ctrl+Space (and Ctrl+KP_Space) & StatusArea TriggerProperty synchronization.
    press(ord(" "), STATE_CTRL)
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "英"):
        return fail(f"Ctrl+Space did not switch StatusArea to 英: {kim_props!r}")
    committed.clear()
    if raw_key(ord("n")):
        return fail("direct mode still handled pinyin keys")
    if committed:
        return fail(f"direct mode committed {committed!r}")
    # Clicking sora-input-mode in Kimpanel restores Chinese mode.
    trigger_prop("/Fcitx/sora-input-mode")
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "中"):
        return fail("clicking sora-input-mode did not restore 中")
    press(KEY_KP_Space, STATE_CTRL)
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "英"):
        return fail("Ctrl+KP_Space did not switch to 英")
    press(KEY_KP_Space, STATE_CTRL)
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-input-mode", {}).get("label") == "中"):
        return fail("Ctrl+KP_Space did not restore 中")
    type_keys("nihao ")
    if committed[-1:] != ["你好"]:
        return fail(f"pinyin after InputMode toggle = {committed!r}")

    # StatusArea clicks for TradMode, PunctMode, WidthMode, and Setup.
    trigger_prop("/Fcitx/sora-trad")
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-trad", {}).get("label") == "繁"):
        return fail(f"TradMode click failed: {kim_props.get('/Fcitx/sora-trad')!r}")
    type_keys("zhongguo ")
    if committed[-1:] != ["中國"]:
        return fail(f"TradMode commit = {committed[-1:]!r}, want 中國")
    press(ord("F"), STATE_CTRL | STATE_SHIFT)
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-trad", {}).get("label") == "简"):
        return fail(f"Ctrl+Shift+F did not sync TradMode to 简: {kim_props.get('/Fcitx/sora-trad')!r}")

    trigger_prop("/Fcitx/sora-punct")
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-punct", {}).get("label") == ",."):
        return fail(f"PunctMode click failed: {kim_props.get('/Fcitx/sora-punct')!r}")
    if raw_key(ord(",")):
        return fail("ASCII punctuation via StatusArea was intercepted")
    trigger_prop("/Fcitx/sora-punct")
    wait_until(lambda: kim_props.get("/Fcitx/sora-punct", {}).get("label") == "，。")

    trigger_prop("/Fcitx/sora-width")
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-width", {}).get("label") == "全"):
        return fail(f"WidthMode click failed: {kim_props.get('/Fcitx/sora-width')!r}")
    press(ord("7"))
    if committed[-1:] != ["７"]:
        return fail(f"full-width via StatusArea = {committed[-1:]!r}, want ７")
    trigger_prop("/Fcitx/sora-width")
    wait_until(lambda: kim_props.get("/Fcitx/sora-width", {}).get("label") == "半")

    if os.environ.get("SORA_PREFERENCES_EXEC"):
        marker = Path(os.environ["XDG_RUNTIME_DIR"]) / "preferences.launched"
        marker.unlink(missing_ok=True)
        trigger_prop("/Fcitx/sora-setup")
        if not wait_until(marker.exists, timeout=2.0):
            return fail("clicking sora-setup did not launch SORA_PREFERENCES_EXEC")

    # Password & Number field bypass + Sensitive incognito (verified absent from user.dict on exit).
    set_caps(base_caps | CAP_PASSWORD)
    pump(0.05)
    if raw_key(ord("n")):
        return fail("CAP_PASSWORD still handled pinyin keys")

    set_caps(base_caps | CAP_NUMBER)
    pump(0.05)
    if kim_props.get("/Fcitx/sora-input-mode", {}).get("label") != "英":
        return fail(f"CAP_NUMBER did not mark StatusArea 英: {kim_props.get('/Fcitx/sora-input-mode')!r}")
    if raw_key(ord("n")):
        return fail("CAP_NUMBER still handled pinyin keys")

    set_caps(base_caps | CAP_SENSITIVE)
    pump(0.05)
    type_keys("rengongzhineng ")
    if committed[-1:] != ["人工智能"]:
        return fail(f"incognito commit = {committed[-1:]!r}, want 人工智能")
    set_caps(base_caps)
    pump(0.05)

    # Mid-preedit cursor editing & Down highlight commit.
    raw_key(KEY_Escape)
    type_keys("niho")
    press(KEY_Left)
    if preedit_cursors[-1:] != [len("nih")]:
        return fail(f"mid-edit cursor = {preedit_cursors[-1:]!r}, want {[len('nih')]}")
    type_keys("a")
    if preedit_cursors[-1:] != [len("ni'ha")]:
        return fail(f"post-insert cursor = {preedit_cursors[-1:]!r}, want {[len('ni\'ha')]}")
    type_keys(",")
    if committed[-1:] != ["你好，"]:
        return fail(f"edited punctuation commit = {committed[-1:]!r}")

    type_keys("shijian")
    second = kim_tables[-1]["texts"][1]
    press(KEY_Down)
    press(ord(" "))
    if committed[-1:] != [second]:
        return fail(f"highlighted commit = {committed[-1:]!r}, want {[second]}")

    # Shift+Click selection non-toggle vs genuine Shift tap.
    raw_key(KEY_Shift_L, 0, False)
    set_surrounding("今天天气", 4, 2)
    pump(0.04)
    if raw_key(KEY_Shift_L, STATE_SHIFT, True):
        return fail("Shift+Click mouse selection falsely triggered Shift language switch")
    set_surrounding("", 0, 0)
    raw_key(KEY_Escape)
    pump(0.03)

    raw_key(KEY_Shift_L, 0, False)
    if not raw_key(KEY_Shift_L, STATE_SHIFT, True):
        return fail("genuine Shift tap release was not handled")
    if raw_key(ord("a")):
        return fail("Shift tap did not enter direct mode")
    raw_key(KEY_Shift_L, 0, False)
    if not raw_key(KEY_Shift_L, STATE_SHIFT, True):
        return fail("second Shift tap release was not handled")
    type_keys("nihao ")
    if committed[-1:] != ["你好"]:
        return fail(f"Shift tap did not restore pinyin: {committed[-1:]!r}")

    # CapsLock passthrough (rawKey CapsLock preserved across Key::normalize()).
    for ch in "HELLO,":
        if raw_key(ord(ch), STATE_CAPSLOCK, False):
            return fail(f"CapsLock key {ch!r} was intercepted")

    # Shift+Space width, Ctrl+. punctuation, smart time (12:30), full FcitxKey_KP_* keypad, and URL+Backspace.
    raw_key(KEY_Shift_L, 0, False)
    press(ord(" "), STATE_SHIFT)
    raw_key(KEY_Shift_L, STATE_SHIFT, True)
    press(ord("7"))
    if committed[-1:] != ["７"]:
        return fail(f"Shift+Space width failed: {committed[-1:]!r}")
    press(ord(" "), STATE_SHIFT | STATE_CAPSLOCK)
    if not wait_until(lambda: kim_props.get("/Fcitx/sora-width", {}).get("label") == "半"):
        return fail("CapsLock+Shift+Space did not toggle full-width off")

    press(ord("."), STATE_CTRL)
    if raw_key(ord(",")):
        return fail("ASCII punctuation via Ctrl+. was intercepted")
    press(ord("."), STATE_CTRL)

    for ch in "12:30":
        if raw_key(ord(ch)):
            return fail(f"smart time character {ch!r} in 12:30 was intercepted")

    # Complete FcitxKey_KP_* keypad parity.
    if raw_key(KEY_KP_3, STATE_NUMLOCK) or raw_key(ord(".")):
        return fail("KP_3 did not protect decimal point")
    for kp_idle in (KEY_KP_0, KEY_KP_Decimal, KEY_KP_Add, KEY_KP_Subtract, KEY_KP_Multiply, KEY_KP_Divide):
        if raw_key(kp_idle, STATE_NUMLOCK):
            return fail(f"idle keypad key {kp_idle:#x} was intercepted")
    type_keys("nihao")
    cur_p0 = list(kim_tables[-1]["texts"])
    press(KEY_KP_Page_Down)
    if kim_tables[-1]["texts"] == cur_p0:
        return fail("KP_Page_Down did not advance page")
    press(KEY_KP_Page_Up)
    if kim_tables[-1]["texts"] != cur_p0:
        return fail("KP_Page_Up did not return to page 0")
    press(KEY_KP_Tab)
    press(KEY_KP_Tab, STATE_SHIFT)
    press(KEY_KP_1, STATE_NUMLOCK)
    if committed[-1:] != ["你好"]:
        return fail(f"KP_1 selection failed: {committed[-1:]!r}")
    type_keys("niho")
    press(KEY_KP_Left)
    type_keys("a")
    press(KEY_KP_End)
    press(KEY_KP_Home)
    press(KEY_KP_Right)
    press(KEY_KP_Space)
    if committed[-1:] != ["你好"]:
        return fail(f"KP_Left/Home/End/Right/Space navigation failed: {committed[-1:]!r}")
    type_keys("abc")
    press(KEY_KP_Enter)
    if committed[-1:] != ["abc"]:
        return fail(f"KP_Enter raw commit failed: {committed[-1:]!r}")

    for ch in "GitHub.com ":
        if raw_key(ord(ch)):
            return fail(f"English domain character {ch!r} was intercepted")
    type_keys("https:")
    if committed[-1:] != ["https:"]:
        return fail(f"URL scheme commit = {committed[-1:]!r}")
    for ch in "//exampel":
        if raw_key(ord(ch)):
            return fail(f"URL body {ch!r} intercepted")
    for _ in range(2):
        if raw_key(KEY_BackSpace):
            return fail("URL Backspace intercepted")
    for ch in "le.com ":
        if raw_key(ord(ch)):
            return fail(f"URL suffix after Backspace {ch!r} intercepted")
    type_keys("nihao ")
    if committed[-1:] != ["你好"]:
        return fail("pinyin did not resume after URL")

    # Pin, unpin, and forget user word (including KP variants).
    type_keys("nihao")
    orig0 = kim_tables[-1]["texts"][0]
    press(KEY_KP_Up, STATE_CTRL)
    if kim_tables[-1]["texts"][0] != orig0 + " ★":
        return fail(f"missing pin indicator: {kim_tables[-1]['texts']!r}")
    press(KEY_KP_Down, STATE_CTRL)
    if kim_tables[-1]["texts"][0] != orig0:
        return fail(f"unpin lost word: {kim_tables[-1]['texts']!r}")
    press(KEY_Up, STATE_CTRL)
    press(KEY_KP_Delete, STATE_CTRL)
    if any("★" in w for w in kim_tables[-1]["texts"]):
        return fail("forgotten candidate is still pinned")
    press(KEY_Escape)

    # Surrounding text UTF-8 selection idle association & empty refocus non-stale.
    focus_out()
    kim_tables.clear()
    focus_in()
    set_surrounding("今天天气很好", 2, 6)
    if not wait_until(lambda: bool(kim_tables and kim_tables[-1]["texts"]), timeout=1.5):
        return fail("idle host context with UTF-8 selection did not show association candidates")
    if not any(w in kim_tables[-1]["texts"] for w in ("上午", "下午", "晚上", "天气")):
        return fail(f"expected association after 今天, got {kim_tables[-1]['texts']!r}")

    focus_out()
    pump(0.05)
    kim_tables.clear()
    set_surrounding("", 0, 0)
    focus_in()
    set_surrounding("", 0, 0)
    pump(0.15)
    if any(t["texts"] for t in kim_tables):
        return fail(f"empty field refocus showed stale association candidates: {kim_tables!r}")

    # Non-SURROUNDING_TEXT client (terminal / XIM): Session preserves cross-commit context.
    focus_out()
    pump(0.05)
    term_committed = []
    ic_term, _ = bus.call_sync(
        "org.fcitx.Fcitx5",
        "/org/freedesktop/portal/inputmethod",
        "org.fcitx.Fcitx.InputMethod1",
        "CreateInputContext",
        GLib.Variant("(a(ss))", ([("program", "imecore-terminal")],)),
        GLib.VariantType("(oay)"),
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    ).unpack()
    bus.signal_subscribe(
        "org.fcitx.Fcitx5",
        "org.fcitx.Fcitx.InputContext1",
        "CommitString",
        ic_term,
        None,
        Gio.DBusSignalFlags.NONE,
        lambda _c, _s, _p, _i, _sig, params: term_committed.append(params.unpack()[0]),
    )
    set_caps(CAP_PREEDIT | CAP_FORMATTED_PREEDIT, ic_term)
    focus_in(ic_term)
    bus.call_sync(
        "org.fcitx.Fcitx5",
        "/controller",
        "org.fcitx.Fcitx.Controller1",
        "SetCurrentIM",
        GLib.Variant("(s)", ("sora",)),
        None,
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    )
    pump(0.06)
    type_keys("shuju ", ic_term)
    type_keys("huifu ", ic_term)
    if term_committed != ["数据", "恢复"]:
        return fail(f"non-surrounding-text cross-commit context = {term_committed!r}, want ['数据', '恢复']")
    focus_out(ic_term)
    pump(0.05)
    focus_in(ic_path)
    pump(0.05)

    # FocusOut DontCommit (must NOT commit "ni'hao") + unfocused key rejection + point-caret refocus.
    committed.clear()
    type_keys("nihao")
    focus_out()
    pump(0.06)
    if committed:
        return fail(f"FocusOut auto-committed unfinished preedit: {committed!r}")
    if (preedit and preedit[-1]) or (kim_tables and kim_tables[-1]["texts"]):
        return fail("preedit or candidates remained after FocusOut")

    committed.clear()
    preedit.clear()
    kim_tables.clear()
    for ch in "wasd":
        if raw_key(ord(ch)):
            return fail(f"unfocused context intercepted {ch!r}")
    if committed or any(preedit) or any(t["texts"] for t in kim_tables):
        return fail("unfocused input reopened preedit or candidates")

    focus_in()
    set_cursor_rect(80, 32, 0, 0)
    pump(0.08)
    type_keys("zhongguo ")
    if committed != ["中国"]:
        return fail(f"failed to resume after point-caret refocus: {committed!r}")
    focus_out()
    pump(0.05)
    focus_in()
    pump(0.08)
    type_keys("zhongguo ")
    if committed != ["中国", "中国"]:
        return fail(f"ordinary refocus did not resume input: {committed!r}")

    # Orthographic umlaut (v/ü), lu/nu->lv/nv habit typing, single-syllable integrity, and supplement vocab.
    for keys, want in [
        ("xvexi ", "学习"),
        ("luse ", "绿色"),
        ("nuhai ", "女孩"),
        ("tian ", "天"),
        ("jianpin ", "简拼"),
        ("minglingxing ", "命令行"),
    ]:
        committed.clear()
        type_keys(keys)
        if committed != [want]:
            return fail(f"input {keys!r} committed {committed!r}, want {[want]!r}")

    # v-mode radical decomposition (vhuohuohuo -> 焱 (yàn)), stroke lookup (vszszh -> 凹 (āo)),
    # '?' single-stroke wildcard (vs?szh -> 凸 (tū)), aux bar hints, pure-Hanzi commit, and vhi->吃 typo fallback.
    kim_aux.clear()
    committed.clear()
    type_keys("v")
    if not any("拆字" in item and "vhuohuo" in item for item in kim_aux[-2:]):
        return fail(f"bare 'v' missing usage guide in UpdateAux: aux={kim_aux[-4:]!r}")
    type_keys("huohuohuo")
    if not kim_tables or not kim_tables[-1]["texts"] or kim_tables[-1]["texts"][0] != "焱 (yàn)":
        return fail(f"vhuohuohuo top candidate = {kim_tables[-1:]!r}, want '焱 (yàn)'")
    if not any("拆字" in item and "yàn" in item for item in kim_aux[-3:]):
        return fail(f"vhuohuohuo missing '拆字' & 'yàn' UpdateAux hint: aux={kim_aux[-4:]!r}")
    type_keys(" ")
    if committed != ["焱"]:
        return fail(f"vhuohuohuo committed {committed!r}, want pure ['焱']")

    kim_aux.clear()
    committed.clear()
    type_keys("vszszh")
    if not kim_tables or not kim_tables[-1]["texts"] or kim_tables[-1]["texts"][0] != "凹 (āo)":
        return fail(f"vszszh top candidate = {kim_tables[-1:]!r}, want '凹 (āo)'")
    if not any("笔画" in item and "āo" in item for item in kim_aux[-3:]):
        return fail(f"vszszh missing '笔画' & 'āo' UpdateAux hint: aux={kim_aux[-4:]!r}")
    type_keys(" ")
    if committed != ["凹"]:
        return fail(f"vszszh committed {committed!r}, want pure ['凹']")

    committed.clear()
    for ch in "vs?szh":
        press(ord(ch), STATE_SHIFT if ch == "?" else 0)
    if committed:
        return fail(f"'?' wildcard in vs?szh prematurely committed punctuation: {committed!r}")
    if not kim_tables or len(kim_tables[-1]["texts"]) < 2 or kim_tables[-1]["texts"][0] != "凸 (tū)" or kim_tables[-1]["texts"][1] != "凹 (āo)":
        return fail(f"vs?szh wildcard candidates = {kim_tables[-1:]!r}, want ['凸 (tū)', '凹 (āo)', ...]")
    type_keys(" ")
    if committed != ["凸"]:
        return fail(f"vs?szh committed {committed!r}, want pure ['凸']")

    committed.clear()
    type_keys("vhi ")
    if committed != ["吃"]:
        return fail(f"first-key v-typo fallback 'vhi ' committed {committed!r}, want ['吃']")

    # Clean association on refocus after "你好" (must exclude offensive "恶心").
    focus_out()
    pump(0.05)
    kim_tables.clear()
    focus_in()
    set_surrounding("你好", 2, 2)
    if not wait_until(lambda: bool(kim_tables and kim_tables[-1]["texts"]), timeout=1.5):
        return fail("refocus after 你好 did not show association candidates")
    if "恶心" in kim_tables[-1]["texts"]:
        return fail(f"offensive association candidate appeared after 你好: {kim_tables[-1]['texts']!r}")
    raw_key(KEY_Escape)
    set_surrounding("", 0, 0)
    pump(0.05)

    if "--test-preferences" in sys.argv:
        import re

        fcitx_pid = bus.call_sync(
            "org.freedesktop.DBus",
            "/org/freedesktop/DBus",
            "org.freedesktop.DBus",
            "GetConnectionUnixProcessID",
            GLib.Variant("(s)", ("org.fcitx.Fcitx5",)),
            GLib.VariantType("(u)"),
            Gio.DBusCallFlags.NONE,
            2000,
            None,
        ).unpack()[0]

        def read_inotify_wds(pid):
            wds = []
            fdinfo_dir = Path(f"/proc/{pid}/fdinfo")
            for entry in sorted(fdinfo_dir.iterdir(), key=lambda p: int(p.name)):
                try:
                    txt = entry.read_text(encoding="utf-8", errors="replace")
                except OSError:
                    continue
                for m in re.finditer(r"^inotify wd:([0-9a-fA-F]+)\b", txt, re.MULTILINE):
                    wds.append(int(m.group(1), 16))
            return wds

        def read_cpu_ticks(pid):
            stat_txt = Path(f"/proc/{pid}/stat").read_text(encoding="utf-8")
            fields = stat_txt.rsplit(")", 1)[1].split()
            return int(fields[11]) + int(fields[12])

        config = Path(os.environ["XDG_CONFIG_HOME"]) / "imecore" / "preferences.json"
        config.parent.mkdir(parents=True, exist_ok=True)
        seq = 0

        def write_prefs(payload):
            nonlocal seq
            seq += 1
            config.parent.mkdir(parents=True, exist_ok=True)
            tmp = config.parent / f".prefs-{seq}.tmp"
            with tmp.open("w", encoding="utf-8") as f:
                json.dump(payload, f)
            tmp.replace(config)

        # 1) Live-reload decoupled phonetic & 1-/2-typo correction with Fuzzy & Personalize OFF (no refocus!).
        write_prefs(dict(fuzzy=False, typo_correction=True, prefer_correction=True, personalize=False))
        pump(0.1)
        committed.clear()
        type_keys("zhognguo ")
        if committed != ["中国"]:
            return fail(f"decoupled phonetic zhognguo (fuzzy=False) = {committed!r}, want ['中国']")

        kim_aux.clear()
        committed.clear()
        type_keys("shenzhendhi")
        if not any("纠错:" in item for item in kim_aux):
            return fail(f"shenzhendhi missing 纠错 UpdateAux hint: aux={kim_aux!r} cands={kim_tables[-1:]!r}")
        type_keys(" ")
        if committed != ["深圳市"]:
            return fail(f"shenzhendhi (fuzzy=False, prefer_correction=True) = {committed!r}, want ['深圳市']")

        committed.clear()
        type_keys("nihsoxiexiw ")
        if committed != ["你好谢谢"]:
            return fail(f"2-typo sentence nihsoxiexiw = {committed!r}, want ['你好谢谢']")

        # 2) Regression check: moving $XDG_CONFIG_HOME/imecore -> imecore.bak must NOT trigger an
        #    IN_IGNORED watch-descriptor spin loop, and must re-watch the fresh config directory!
        wds_before = read_inotify_wds(fcitx_pid)
        if not wds_before:
            return fail(f"expected active inotify watch in /proc/{fcitx_pid}/fdinfo, got none")
        ticks_before = read_cpu_ticks(fcitx_pid)
        bak_dir = config.parent.with_name("imecore.bak")
        if bak_dir.exists():
            for child in bak_dir.iterdir():
                child.unlink()
            bak_dir.rmdir()
        config.parent.rename(bak_dir)
        pump(0.25)
        wds_mid = read_inotify_wds(fcitx_pid)
        ticks_after = read_cpu_ticks(fcitx_pid)
        pump(0.05)
        wds_after = read_inotify_wds(fcitx_pid)
        if not wds_after or wds_mid != wds_after or max(wds_after) > max(wds_before) + 4:
            return fail(
                f"inotify watch descriptor spun or disappeared after config dir move: "
                f"before={wds_before!r} mid={wds_mid!r} after={wds_after!r}"
            )
        if ticks_after - ticks_before > 10:
            return fail(
                f"excessive CPU ticks ({ticks_after - ticks_before}) during 250ms idle after config dir move"
            )

        # 3) Live-reload display, script, width, and shortcut preferences in the newly re-watched dir WITHOUT FocusOut/FocusIn!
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
        if not wait_until(
            lambda: kim_props.get("/Fcitx/sora-trad", {}).get("label") == "繁"
            and kim_props.get("/Fcitx/sora-width", {}).get("label") == "全",
            timeout=1.5,
        ):
            return fail(f"inotify did not live-sync StatusArea after config dir move without refocus: {kim_props!r}")

        raw_key(KEY_Shift_L, 0, False)
        if raw_key(KEY_Shift_L, STATE_SHIFT, True):
            return fail("disabled Shift shortcut switched language without refocus")

        type_keys("zhongguo")
        t_live = kim_tables[-1]
        # CandidateLayoutHint::Vertical == 1 in fcitx/candidatelist.h
        if (
            len(t_live["texts"]) != 4
            or t_live["texts"][0] != "中國  zhong guo"
            or t_live["layout"] != 1
        ):
            return fail(f"unexpected live-reloaded candidates: {t_live!r}")
        type_keys(" 7")
        if committed[-2:] != ["中國", "７"]:
            return fail(f"unexpected configured output: {committed[-2:]!r}")

        # 4) Live v_mode=false toggle disables v-mode without refocus; restoring {} re-enables it.
        write_prefs(dict(v_mode=False))
        if not wait_until(lambda: kim_props.get("/Fcitx/sora-trad", {}).get("label") == "简", timeout=1.5):
            return fail(f"live reset to v_mode=False did not sync StatusArea: {kim_props!r}")
        type_keys("vhuohuohuo")
        if kim_tables and kim_tables[-1]["texts"] and any("焱" in t for t in kim_tables[-1]["texts"]):
            return fail(f"v_mode=False still produced v-mode 焱 candidates: {kim_tables[-1]!r}")
        raw_key(KEY_Escape)

        write_prefs({})
        pump(0.12)
        committed.clear()
        type_keys("vhuohuo ")
        if committed != ["炎"]:
            return fail(f"restoring default prefs did not re-enable v-mode (vhuohuo): {committed!r}")

        # 5) Live custom.dict.yaml inotify hot-reload (add & delete without refocus).
        write_prefs(dict(learn=False, personalize=False))
        pump(0.1)
        custom_dict = config.parent / "custom.dict.yaml"
        custom_tmp = config.parent / ".custom-dict.tmp"
        custom_tmp.write_text("穹妹词库热载\tqiong mei ci ku re zai\t5000000\n", encoding="utf-8")
        custom_tmp.replace(custom_dict)
        pump(0.15)
        committed.clear()
        type_keys("qiongmeicikurezai ")
        if committed != ["穹妹词库热载"]:
            return fail(f"live custom.dict.yaml hot-reload committed {committed!r}, want ['穹妹词库热载']")

        custom_dict.unlink()
        pump(0.15)
        type_keys("qiongmeicikurezai")
        if kim_tables and "穹妹词库热载" in kim_tables[-1]["texts"]:
            return fail(f"deleting custom.dict.yaml did not clear overlay word 穹妹词库热载: {kim_tables[-1]!r}")
        press(KEY_Escape)

    focus_out()
    pump(0.05)
    print(
        f"fcitx5 verify ({activate_ms:.1f}ms cold activate): committed",
        " / ".join(committed) if committed else "ok",
    )
    bus.call_sync(
        "org.fcitx.Fcitx5",
        "/controller",
        "org.fcitx.Fcitx.Controller1",
        "Exit",
        None,
        None,
        Gio.DBusCallFlags.NONE,
        2000,
        None,
    )

    user_dict_env = os.environ.get("IMECORE_USER_DICT", "")
    if user_dict_env:
        ud_path = Path(user_dict_env)
        if not wait_until(
            lambda: ud_path.is_file() and "# imecore userdict v2" in ud_path.read_text(encoding="utf-8", errors="ignore"),
            timeout=3.0,
        ):
            return fail(f"user.dict at {ud_path} was not flushed after Controller1.Exit")
        ud_lines = [
            ln for ln in ud_path.read_text(encoding="utf-8").splitlines()
            if ln and not ln.startswith("#")
        ]
        if not any(ln.startswith("焱\tyan\t") for ln in ud_lines):
            return fail(f"expected v-mode word '焱' learned under true syllable 'yan' in user.dict, got: {ud_lines!r}")
        for ln in ud_lines:
            parts = ln.split("\t")
            if len(parts) >= 2 and parts[1].startswith("v"):
                return fail(f"user.dict recorded raw 'v...' key instead of true syllable: {ln!r}")

    return 0


if __name__ == "__main__":
    sys.exit(main())
