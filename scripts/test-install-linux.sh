#!/usr/bin/env bash
# Exercise install-linux.sh desktop registration without touching the host
# desktop configuration. Fcitx5 and gsettings are replaced with test fakes.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT

mkdir -p "$tmp/bin" "$tmp/home" "$tmp/config" "$tmp/state"
export HOME="$tmp/home"
export XDG_CONFIG_HOME="$tmp/config"
export GSETTINGS_FAKE_DIR="$tmp/state"
export PATH="$tmp/bin:$PATH"

printf '#!/bin/sh\nexit 0\n' > "$tmp/bin/fcitx5"
chmod +x "$tmp/bin/fcitx5"
cat > "$tmp/bin/gsettings" <<'PY'
#!/usr/bin/env python3
import os
import sys

args = sys.argv[1:]
names = {
    ("org.freedesktop.ibus.general", "preload-engines"): "preload",
    ("org.gnome.desktop.input-sources", "sources"): "sources",
}
key = names[(args[1], args[2])]
path = os.path.join(os.environ["GSETTINGS_FAKE_DIR"], key)
if args[0] == "get":
    if os.path.exists(path):
        print(open(path, encoding="utf-8").read().strip())
    elif key == "preload":
        print("@as []")
    else:
        print("@a(ss) []")
elif args[0] == "set":
    with open(path, "w", encoding="utf-8") as f:
        f.write(args[3])
else:
    sys.exit(2)
PY
chmod +x "$tmp/bin/gsettings"

# Load only the function definitions; the install flow itself is not executed.
set --
# shellcheck disable=SC1091
source <(sed '/^cd "\$ROOT"$/,$d' "$ROOT/scripts/install-linux.sh")

profile="$XDG_CONFIG_HOME/fcitx5/profile"
preload="$GSETTINGS_FAKE_DIR/preload"
sources="$GSETTINGS_FAKE_DIR/sources"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

count_name() {
  grep -c "^Name=$1$" "$profile" || true
}

# 1) Fresh installation registers both entries exactly once.
printf '@as []' > "$preload"
printf '@a(ss) []' > "$sources"
enable_imes
[[ "$(count_name sora)" == 1 ]] || fail "fresh install sora count"
[[ "$(count_name sora-ja)" == 1 ]] || fail "fresh install sora-ja count"
grep -q '^DefaultIM=sora$' "$profile" || fail "fresh install default IM"
[[ "$(cat "$preload")" == "['sora', 'sora-ja']" ]] || fail "fresh install preload: $(cat "$preload")"
[[ "$(cat "$sources")" == "[('xkb', 'us'), ('ibus', 'sora'), ('ibus', 'sora-ja')]" ]] \
  || fail "fresh install sources: $(cat "$sources")"

# Re-running is idempotent.
enable_imes
[[ "$(count_name sora)" == 1 ]] || fail "idempotent sora count"
[[ "$(count_name sora-ja)" == 1 ]] || fail "idempotent sora-ja count"
[[ "$(cat "$preload")" == "['sora', 'sora-ja']" ]] || fail "idempotent preload"
[[ "$(cat "$sources")" == "[('xkb', 'us'), ('ibus', 'sora'), ('ibus', 'sora-ja')]" ]] \
  || fail "idempotent sources"

# Uninstall removes both entries and both preload/source registrations.
disable_imes
[[ "$(count_name sora)" == 0 ]] || fail "uninstall left sora"
[[ "$(count_name sora-ja)" == 0 ]] || fail "uninstall left sora-ja"
grep -q '^DefaultIM=$' "$profile" || fail "uninstall corrupted or left DefaultIM"
grep -q '^\[Groups/0/Items/0\]$' "$profile" || fail "uninstall corrupted [Groups/0/Items/0] header"
[[ "$(cat "$preload")" == "@as []" ]] || fail "uninstall preload: $(cat "$preload")"
[[ "$(cat "$sources")" == "[('xkb', 'us')]" ]] || fail "uninstall sources: $(cat "$sources")"

# 2) Existing profile with legacy imecore names and an existing sora-ja entry
#    keeps other engines while adding only what is missing.
cat > "$profile" <<'EOF'
[Groups/0]
Name=Default
Default Layout=us
DefaultIM=imecore

[Groups/0/Items/0]
Name=keyboard-us
Layout=

[Groups/0/Items/1]
Name=imecore
Layout=

[Groups/0/Items/2]
Name=other
Layout=
EOF
printf "['sora-ja', 'other']" > "$preload"
printf "[('xkb', 'us'), ('ibus', 'sora-ja'), ('ibus', 'other')]" > "$sources"
enable_imes
[[ "$(count_name sora)" == 1 ]] || fail "legacy sora count"
[[ "$(count_name sora-ja)" == 1 ]] || fail "legacy sora-ja count"
[[ "$(count_name imecore)" == 0 ]] || fail "legacy imecore remained"
grep -q '^DefaultIM=sora$' "$profile" || fail "legacy default IM"
[[ "$(cat "$preload")" == "['sora-ja', 'other', 'sora']" ]] || fail "legacy preload: $(cat "$preload")"
[[ "$(cat "$sources")" == "[('xkb', 'us'), ('ibus', 'sora-ja'), ('ibus', 'other'), ('ibus', 'sora')]" ]] \
  || fail "legacy sources: $(cat "$sources")"

enable_imes
[[ "$(count_name sora)" == 1 ]] || fail "legacy idempotent sora count"
[[ "$(count_name sora-ja)" == 1 ]] || fail "legacy idempotent sora-ja count"

disable_imes
[[ "$(count_name sora)" == 0 ]] || fail "legacy uninstall left sora"
[[ "$(count_name sora-ja)" == 0 ]] || fail "legacy uninstall left sora-ja"
[[ "$(count_name other)" == 1 ]] || fail "legacy uninstall removed other"
grep -q '^DefaultIM=$' "$profile" || fail "legacy uninstall corrupted or left DefaultIM"
grep -q '^\[Groups/0/Items/0\]$' "$profile" || fail "legacy uninstall corrupted [Groups/0/Items/0] header"
grep -q '^\[Groups/0/Items/1\]$' "$profile" || fail "legacy uninstall corrupted [Groups/0/Items/1] header"
[[ "$(cat "$preload")" == "['other']" ]] || fail "legacy uninstall preload: $(cat "$preload")"
[[ "$(cat "$sources")" == "[('xkb', 'us'), ('ibus', 'other')]" ]] || fail "legacy uninstall sources: $(cat "$sources")"

# 3) sora-ja-only state is detected and fully removed, including DefaultIM.
cat > "$profile" <<'EOF'
[Groups/0]
Name=Default
Default Layout=us
DefaultIM=sora-ja

[Groups/0/Items/0]
Name=sora-ja
Layout=
EOF
printf "['sora-ja']" > "$preload"
printf "[('ibus', 'sora-ja')]" > "$sources"
disable_imes
[[ "$(count_name sora-ja)" == 0 ]] || fail "ja-only uninstall left sora-ja"
grep -q '^DefaultIM=$' "$profile" || fail "ja-only uninstall left DefaultIM"
[[ "$(cat "$preload")" == "@as []" ]] || fail "ja-only uninstall preload: $(cat "$preload")"
[[ "$(cat "$sources")" == "@a(ss) []" ]] || fail "ja-only uninstall sources: $(cat "$sources")"

echo "install-linux registration test: PASS"
