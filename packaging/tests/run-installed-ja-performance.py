#!/usr/bin/env python3
"""Run real-pack Japanese resource measurements in an installed Ubuntu system.

This is a container-side measurement orchestrator. Each readiness trial uses a
fresh D-Bus session, daemon and engine process, so process startup and pack
loading are included. Full trials keep one process alive for hot-path and soak
measurements. Page cache is not dropped; fresh-process results are therefore
reported without claiming a controlled cold-cache state.
"""

from __future__ import annotations

import argparse
import datetime
import hashlib
import json
import os
import platform
import shutil
import statistics
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from ja_perf_common import QUERY_FILE, load_query_groups, summarize_ms

TEST_DIR = Path(__file__).resolve().parent
REPO_ROOT = TEST_DIR.parents[1]
DRIVERS = {
    "fcitx5": TEST_DIR / "perf_fcitx5_ja.py",
    "ibus": TEST_DIR / "perf_ibus_ja.py",
}


def command_text(argv):
    try:
        result = subprocess.run(
            argv,
            check=False,
            capture_output=True,
            text=True,
            timeout=10,
        )
    except (OSError, subprocess.TimeoutExpired):
        return None
    output = (result.stdout or result.stderr or "").strip()
    return output.splitlines()[0] if output else None


def file_sha256(path):
    digest = hashlib.sha256()
    with Path(path).open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def collect_environment(queries_path):
    env = {
        "generated_utc": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "kernel": platform.release(),
        "machine": platform.machine(),
        "python": platform.python_version(),
        "cpu_count": os.cpu_count(),
        "fcitx5": command_text(["fcitx5", "--version"]),
        "ibus": command_text(["ibus", "version"]),
    }
    os_release = {}
    try:
        for line in Path("/etc/os-release").read_text(encoding="utf-8").splitlines():
            if "=" in line:
                key, value = line.split("=", 1)
                os_release[key] = value.strip().strip('"')
        env["os_release"] = os_release.get("PRETTY_NAME")
    except OSError:
        env["os_release"] = None
    try:
        for line in Path("/proc/cpuinfo").read_text(encoding="utf-8").splitlines():
            if line.lower().startswith("model name"):
                env["cpu_model"] = line.split(":", 1)[1].strip()
                break
        for line in Path("/proc/meminfo").read_text(encoding="utf-8").splitlines():
            if line.startswith("MemTotal:"):
                env["memory_total_kb"] = int(line.split()[1])
                break
    except OSError:
        pass

    packages = {}
    try:
        result = subprocess.run(
            ["dpkg-query", "-W", "-f=${Package}=${Version}\n", "sora-ime", "sora-ime-ja"],
            check=False,
            capture_output=True,
            text=True,
            timeout=10,
        )
        for line in result.stdout.splitlines():
            if "=" in line:
                package, version = line.split("=", 1)
                packages[package] = version
    except (OSError, subprocess.TimeoutExpired):
        pass
    env["packages"] = packages

    current = Path("/usr/share/imecore/ja/current")
    pack = {}
    try:
        if current.is_symlink():
            pack["current_target"] = os.readlink(current)
        if (current / "manifest.json").is_file():
            manifest = json.loads((current / "manifest.json").read_text(encoding="utf-8"))
            pack["pack_id"] = manifest.get("pack_id")
            pack["variant"] = manifest.get("variant")
            pack["manifest_sha256"] = file_sha256(current / "manifest.json")
            pack["system_jadict_sha256"] = file_sha256(current / "system.jadict")
            pack["conn_bin_sha256"] = file_sha256(current / "conn.bin")
            pack["manifest_decoder"] = manifest.get("decoder")
            pack["sources"] = manifest.get("sources")
    except (OSError, ValueError):
        pass
    env["japanese_pack"] = pack

    queries = Path(queries_path)
    env["queries"] = {
        "path": str(queries),
        "sha256": file_sha256(queries),
    }
    return env


def memory_summary(values):
    ordered = [float(value) for value in values]
    return {
        "median": statistics.median(ordered),
        "min": min(ordered),
        "max": max(ordered),
    }


def summarize_readiness(trials):
    ready = [trial["ready_ms"] for trial in trials]
    first_conversion = [trial["first_conversion_ms"] for trial in trials]
    return {
        "trials": len(trials),
        "ready_ms": summarize_ms(ready),
        "first_conversion_ms": summarize_ms(first_conversion),
        "baseline_rss_kb": memory_summary(
            [trial["baseline_memory"]["rss_kb"] for trial in trials]
        ),
        "ready_rss_kb": memory_summary(
            [trial["ready_memory"]["rss_kb"] for trial in trials]
        ),
        "ready_delta_rss_kb": memory_summary(
            [trial["ready_delta"]["rss_kb"] for trial in trials]
        ),
        "ready_delta_rss_anon_kb": memory_summary(
            [trial["ready_delta"]["rss_anon_kb"] for trial in trials]
        ),
        "first_commit_values": sorted({trial["first_commit"] for trial in trials}),
    }


def find_fcitx_addon_dir():
    roots = [Path("/usr/lib"), Path("/usr/lib64"), Path("/usr/local/lib")]
    for root in roots:
        if not root.is_dir():
            continue
        for path in root.glob("**/fcitx5/libimecore-fcitx5.so"):
            return str(path.parent)
    return None


def write_fcitx5_configs(base):
    config = base / "config" / "fcitx5"
    config.mkdir(parents=True, exist_ok=True)
    (config / "profile").write_text(
        "[Groups/0]\n"
        "Name=Default\n"
        "Default Layout=us\n"
        "DefaultIM=keyboard-us\n"
        "\n"
        "[Groups/0/Items/0]\n"
        "Name=keyboard-us\n"
        "Layout=\n"
        "\n"
        "[Groups/0/Items/1]\n"
        "Name=sora\n"
        "Layout=\n"
        "\n"
        "[Groups/0/Items/2]\n"
        "Name=sora-ja\n"
        "Layout=\n"
        "\n"
        "[GroupOrder]\n"
        "0=Default\n",
        encoding="utf-8",
    )
    (config / "config").write_text(
        "[Hotkey]\nTriggerKeys=\nAltTriggerKeys=\n",
        encoding="utf-8",
    )


def run_driver(engine, mode, args, queries, timeout):
    runtime = Path(tempfile.mkdtemp(prefix=f"sora-ja-perf-{engine}-"))
    try:
        (runtime / "run").mkdir(mode=0o700)
        (runtime / "config").mkdir()
        (runtime / "data").mkdir()
        (runtime / "cache").mkdir()
        (runtime / "home").mkdir()
        if engine == "fcitx5":
            write_fcitx5_configs(runtime)

        env = os.environ.copy()
        for name in (
            "DISPLAY",
            "WAYLAND_DISPLAY",
            "IMECORE_DATA_DIR",
            "SORA_JA_DATA_DIR",
            "IBUS_COMPONENT_PATH",
        ):
            env.pop(name, None)
        env.update(
            {
                "HOME": str(runtime / "home"),
                "XDG_RUNTIME_DIR": str(runtime / "run"),
                "XDG_CONFIG_HOME": str(runtime / "config"),
                "XDG_DATA_HOME": str(runtime / "data"),
                "XDG_CACHE_HOME": str(runtime / "cache"),
                "GSETTINGS_BACKEND": "memory",
                "IMECORE_USER_DICT": str(runtime / "user.dict"),
                "SORA_JA_PERF_RUNTIME": str(runtime),
            }
        )
        if engine == "ibus":
            env["IBUS_ADDRESS"] = f"unix:path={runtime / 'ibus-bus'}"
        else:
            addon_dir = find_fcitx_addon_dir()
            if addon_dir:
                env["FCITX_ADDON_DIRS"] = addon_dir

        driver_args = [
            str(DRIVERS[engine]),
            "--mode",
            mode,
            "--queries",
            str(queries),
        ]
        if mode == "full":
            driver_args += [
                "--samples",
                str(args.samples),
                "--soak-samples",
                str(args.soak_samples),
                "--warmup",
                str(args.warmup),
            ]
        if engine == "fcitx5":
            daemon_line = (
                "fcitx5 --disable all --enable keyboard,dbus,dbusfrontend,imecore "
                "-D --keep >\"$SORA_JA_PERF_RUNTIME/fcitx5.log\" 2>&1 &"
            )
            daemon_log = runtime / "fcitx5.log"
        else:
            daemon_line = (
                "ibus-daemon --single --emoji-extension=disable --cache=none "
                "--address=\"$IBUS_ADDRESS\" >\"$SORA_JA_PERF_RUNTIME/ibus.log\" 2>&1 &"
            )
            daemon_log = runtime / "ibus.log"

        script = (
            "set -eu\n"
            f"{daemon_line}\n"
            "daemon=$!\n"
            "cleanup() {\n"
            "  if kill -0 \"$daemon\" 2>/dev/null; then\n"
            "    kill \"$daemon\" 2>/dev/null || true\n"
            "    wait \"$daemon\" 2>/dev/null || true\n"
            "  fi\n"
            "}\n"
            "trap cleanup EXIT\n"
            "if [ \"$1\" = ibus ]; then\n"
            "  for _ in $(seq 1 200); do\n"
            "    if ibus list-engine 2>/dev/null | grep -q 'sora-ja'; then break; fi\n"
            "    kill -0 \"$daemon\"\n"
            "    sleep 0.02\n"
            "  done\n"
            "fi\n"
            "shift\n"
            "\"$@\"\n"
        )
        command = [
            "dbus-run-session",
            "--",
            "bash",
            "-eu",
            "-s",
            "--",
            engine,
            sys.executable,
            *driver_args,
        ]
        try:
            result = subprocess.run(
                command,
                input=script,
                check=False,
                capture_output=True,
                text=True,
                env=env,
                cwd=str(REPO_ROOT),
                timeout=timeout,
            )
        except subprocess.TimeoutExpired as exc:
            raise RuntimeError(
                f"{engine} {mode} trial timed out after {timeout}s\n"
                f"stdout:\n{exc.stdout or ''}\nstderr:\n{exc.stderr or ''}"
            ) from exc
        if result.returncode != 0:
            log = ""
            try:
                log = daemon_log.read_text(encoding="utf-8", errors="replace")[-4000:]
            except OSError:
                pass
            raise RuntimeError(
                f"{engine} {mode} trial exited {result.returncode}\n"
                f"stdout:\n{result.stdout[-4000:]}\n"
                f"stderr:\n{result.stderr[-4000:]}\n"
                f"daemon log:\n{log}"
            )
        payloads = [
            line for line in result.stdout.splitlines() if line.lstrip().startswith("{")
        ]
        if not payloads:
            raise RuntimeError(
                f"{engine} {mode} trial produced no JSON\n"
                f"stdout:\n{result.stdout[-4000:]}\nstderr:\n{result.stderr[-4000:]}"
            )
        return json.loads(payloads[-1])
    finally:
        shutil.rmtree(runtime, ignore_errors=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--trials", type=int, default=30)
    parser.add_argument("--full-trials", type=int, default=1)
    parser.add_argument("--samples", type=int, default=1000)
    parser.add_argument("--soak-samples", type=int, default=3000)
    parser.add_argument("--warmup", type=int, default=20)
    parser.add_argument("--engines", default="fcitx5,ibus")
    parser.add_argument("--queries", default=str(QUERY_FILE))
    parser.add_argument("--out")
    parser.add_argument("--timeout", type=int, default=900)
    args = parser.parse_args()
    engines = [name.strip() for name in args.engines.split(",") if name.strip()]
    if any(name not in DRIVERS for name in engines):
        raise SystemExit(f"unknown engine list: {args.engines}")
    if args.trials < 0 or args.full_trials < 0:
        raise SystemExit("trial counts must be non-negative")
    if args.samples <= 0 or args.soak_samples < 0 or args.warmup < 0:
        raise SystemExit("samples must be positive; soak/warmup non-negative")
    queries = Path(args.queries).resolve()
    load_query_groups(queries)

    startup = time.monotonic()
    result = {
        "schema_version": 1,
        "environment": collect_environment(queries),
        "parameters": {
            "trials": args.trials,
            "full_trials": args.full_trials,
            "samples": args.samples,
            "soak_samples": args.soak_samples,
            "warmup": args.warmup,
            "engines": engines,
            "page_cache": "warm (not dropped between trials)",
            "readiness_definition": "activation request to first key accepted by the Japanese engine",
        },
        "readiness": {},
        "full": {},
    }
    for engine in engines:
        trials = []
        for index in range(args.trials):
            print(f"[{engine}] readiness trial {index + 1}/{args.trials}", file=sys.stderr)
            trials.append(run_driver(engine, "ready", args, queries, args.timeout))
        result["readiness"][engine] = {
            "raw": trials,
            "summary": summarize_readiness(trials) if trials else None,
        }
        full = []
        for index in range(args.full_trials):
            print(f"[{engine}] full trial {index + 1}/{args.full_trials}", file=sys.stderr)
            full.append(run_driver(engine, "full", args, queries, args.timeout))
        result["full"][engine] = full
    result["elapsed_seconds"] = time.monotonic() - startup

    text = json.dumps(result, ensure_ascii=False, indent=2, sort_keys=True)
    if args.out:
        Path(args.out).write_text(text + "\n", encoding="utf-8")
        print(f"wrote {args.out}", file=sys.stderr)
    else:
        print(text)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
