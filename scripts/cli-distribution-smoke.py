"""Exercise the public installers and self-update on two offline Go releases.

No service is installed. The Windows SCM job can supply its existing build
directories, read-only. Other jobs use the module cache to build this checkout.
"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tempfile
import traceback


ROOT = Path(__file__).resolve().parents[1]
FIRST, SECOND = "1.2.3", "1.2.4"


class Failure(Exception):
    pass


def check(ok, label):
    if not ok:
        raise Failure(label)


def target(system, machine):
    arch = {"amd64": "amd64", "x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(machine.lower())
    check(arch and (system in ("Linux", "Darwin") or (system == "Windows" and arch == "amd64")),
          "no CLI distribution for this platform")
    name = f"{system.lower()}-{arch}"
    return name, ("jm", "jmctl") if name in ("windows-amd64", "linux-amd64") else ("jm",)


def installer(name, src, dest, version):
    both = name in ("windows-amd64", "linux-amd64")
    if name.startswith("windows"):
        return ["powershell.exe", "-NoProfile", "-NonInteractive", "-File",
                ROOT / "scripts/install-cli.ps1", "-Tool", "both", "-Source", src,
                "-InstallDir", dest, "-Version", "v" + version, "-NoPath"]
    return ["sh", ROOT / "scripts/install-cli.sh", "--tool", "both" if both else "jm",
            "--source", src, "--dir", dest, "--version", "v" + version, "--no-path"]


def run(args, cwd, env, timeout=120):
    return subprocess.run(list(map(str, args)), cwd=cwd, env=env, stdin=subprocess.DEVNULL,
                          capture_output=True, encoding="utf-8", errors="replace", timeout=timeout)


def digest(path):
    sha = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b""):
            sha.update(chunk)
    return sha.hexdigest()


def home_state(home):
    # Windows PowerShell itself creates this cache during -NonInteractive
    # startup even with -NoProfile. Do not treat it as an init script.
    cache = home / "AppData/Local/Microsoft/Windows/PowerShell/StartupProfileData-NonInteractive"
    state = {}
    for p in home.rglob("*"):
        check(not p.is_symlink(), "unexpected link in isolated user home")
        if not p.is_dir() and p != cache:
            state[p.relative_to(home)] = digest(p)
    return state


def snapshot(directory):
    # Even byte-identical rewrites count as a mutation during a preview.
    items = {}
    for path in directory.iterdir():
        check(path.is_file() and not path.is_symlink(), "unresolved lock, link or staging directory")
        stat = path.stat()
        items[path.name] = (digest(path), stat.st_ino, stat.st_mtime_ns)
    return items


def verify_report(proc, tool, code=0, reason=""):
    check(proc.returncode == code, f"{tool} update exit {proc.returncode}, expected {code}")
    data = json.loads(proc.stdout)
    check(data["schemaVersion"] == 1 and data["operation"] == "self-update" and data["tool"] == tool,
          "wrong CLI update response")
    if code:
        check(data["exitCode"] == code and reason and reason in data["error"], "unexpected refusal")
    return data


def prepare(src, version, name, tools, provided):
    src.mkdir()
    checksums = []
    for tool in tools:
        ext = ".exe" if name.startswith("windows") else ""
        asset = src / f"{tool}-{name}{ext}"
        if provided:
            binary = provided / (tool + ext)
            check(binary.is_file() and not binary.is_symlink(), "missing build artifact or link")
            shutil.copyfile(binary, asset)
        else:
            flags = "-s -w -X github.com/wcpe/JianManager/internal/version.Version=jm-cli[" + version + "]"
            build = run(["go", "build", "-p", "2", "-trimpath", "-ldflags", flags,
                         "-o", asset, "./apps/" + tool], ROOT,
                        dict(os.environ, GOPROXY="off", GOTOOLCHAIN="local", CGO_ENABLED="0"), 600)
            check(build.returncode == 0, f"{tool} offline build failed, verify Go module cache")
        asset.chmod(0o755)
        checksums.append(f"{digest(asset)}  {asset.name}\n")
    (src / "checksums.txt").write_bytes("".join(checksums).encode("ascii"))


def verify_install(dest, src, name, tool, version, env):
    ext = ".exe" if name.startswith("windows") else ""
    exe = dest / (tool + ext)
    expected = digest(src / f"{tool}-{name}{ext}")
    check(digest(exe) == expected, tool + " installed image")
    check((dest / f".{tool}.install").read_bytes() == f"{version} {expected}\n".encode("ascii"),
          tool + " receipt")
    proc = run([exe, "--version"], dest.parent, env)
    check(proc.returncode == 0 and proc.stdout.strip() == version and not proc.stderr, tool + " runtime")
    proc = run([exe, "--distribution-id"], dest.parent, env)
    check(proc.returncode == 0 and proc.stdout.strip() == tool and not proc.stderr, tool + " identity")
    return exe


def reject_swapped_binary(base, name, src, env):
    # Use genuine same-platform, same-version programs and matching checksums.
    # The wrong command is the only difference from a valid installation.
    swapped = base / "swapped"
    swapped.mkdir()
    ext = ".exe" if name.startswith("windows") else ""
    binary = src / f"jm-{name}{ext}"
    checksums = []
    for tool in ("jm", "jmctl"):
        asset = swapped / f"{tool}-{name}{ext}"
        shutil.copy2(binary, asset)
        checksums.append(f"{digest(asset)}  {asset.name}\n")
    (swapped / "checksums.txt").write_bytes("".join(checksums).encode("ascii"))
    dest = base / "rejected"
    dest.mkdir()
    proc = run(installer(name, swapped, dest, FIRST), base, env)
    check(proc.returncode != 0, "installer accepted jm as jmctl")
    check(not any(dest.iterdir()), "swapped binary left a partial installation")
    expected = "Unexpected distribution identity" if ext else "命令身份不符"
    check(expected in " ".join(proc.stderr.split()), "unrelated failure for swapped command")
    print("PASS installer rejected wrong command with valid version and checksum", flush=True)


def smoke(base, name, tools, dist_a, dist_b):
    home = base / "home"
    home.mkdir()
    # Do not inherit CLI credentials, package-manager mode or deployment selectors.
    env = {k: v for k, v in os.environ.items()
           if not k.upper().startswith(("JM_", "JIANMANAGER_", "NPM_", "GH_", "GITHUB_"))}
    # PowerShell 7's module search path can hide Windows PowerShell 5.1 modules.
    # Let the child initialize its own default paths.
    env.pop("PSMODULEPATH", None)
    for key in ("HOME", "USERPROFILE", "XDG_DATA_HOME", "XDG_CONFIG_HOME"):
        env[key] = str(home)
    if name.startswith("windows"):
        # Windows PowerShell initializes these even for a no-op command.
        for key, folder in (("LOCALAPPDATA", "Local"), ("APPDATA", "Roaming")):
            path = home / "AppData" / folder
            path.mkdir(parents=True)
            env[key] = str(path)
    profile = home / ".profile"
    profile.write_bytes(b"# unchanged\n")
    config = home / "jm/hosts.yml"
    config.parent.mkdir()
    config.write_bytes(b"hosts: {}\n")
    home_before = home_state(home)
    src_a, src_b, dest = base / "version a", base / "version b", base / "CLI 安装"
    prepare(src_a, FIRST, name, tools, dist_a)
    prepare(src_b, SECOND, name, tools, dist_b)
    for _ in range(2):
        proc = run(installer(name, src_a, dest, FIRST), base, env)
        check(proc.returncode == 0, f"offline installer failed, exit={proc.returncode}")
        for tool in tools:
            verify_install(dest, src_a, name, tool, FIRST, env)
    if "jmctl" in tools:
        reject_swapped_binary(base, name, src_a, env)
    print("PASS", name, "repeat offline install, binary and receipt digests, --version", flush=True)

    for tool in tools:
        exe = verify_install(dest, src_a, name, tool, FIRST, env)
        update = [exe, "self-update", "--source", src_b, "--version", "v" + SECOND, "--json"]
        before = snapshot(dest)
        report = verify_report(run([*update, "--check"], base, env), tool)
        check(report["currentVersion"] == FIRST and report["targetVersion"] == SECOND
              and report["updateAvailable"] is True and report["changed"] is False, tool + " preview")
        check(before == snapshot(dest), "preview modified an installation")
        verify_report(run(update, base, dict(env, JIANMANAGER_CLI_SOURCE="npm")), tool, 4, "@wcpe/" + tool)
        check(before == snapshot(dest), "package-manager guard altered installation")
        verify_report(run(update, base, dict(env, JIANMANAGER_CLI_SOURCE="container")), tool, 4, "镜像")
        check(before == snapshot(dest), "container guard altered installation")

        # The checksum matches the archive, but the binary was not built for
        # the requested version. Do not commit a lying receipt.
        wrong_version = [exe, "self-update", "--source", src_b, "--version", "1.2.5", "--json"]
        verify_report(run(wrong_version, base, env), tool, 1, "实际版本")
        check(before == snapshot(dest), "wrong build version changed a target")

        if tool == "jmctl":
            marker = dest / "install.json"
            marker.write_bytes(b"{}")
            protected = snapshot(dest)
            verify_report(run(update, base, env), tool, 4, "jmctl upgrade")
            check(snapshot(dest) == protected, "managed guard modified installation")
            marker.unlink()

        report = verify_report(run(update, base, env), tool)
        check(report["changed"] is True and report["currentVersion"] == FIRST
              and report["targetVersion"] == SECOND, tool + " replacement")
        verify_install(dest, src_b, name, tool, SECOND, env)
        after = snapshot(dest)
        old_hash = before[exe.name][0]
        for file in set(after) - set(before):
            check(name == "windows-amd64" and file == f"{exe.name}.{old_hash}.old"
                  and after[file][0] == old_hash, "unexpected file after update")
        for file in set(before) - {exe.name, f".{tool}.install"}:
            check(before[file] == after.get(file), "update touched sibling CLI")
        report = verify_report(run(update, base, env), tool)
        check(report["changed"] is False and report["updateAvailable"] is False, tool + " no-op")
        downgrade = [exe, "self-update", "--source", src_a, "--version", FIRST, "--json"]
        verify_report(run(downgrade, base, env), tool, 1, "降级")
        check(after == snapshot(dest), "same-version or downgrade mutated installed files")
        print("PASS", tool, "read-only check, guards, self-update, idempotence, downgrade refusal", flush=True)
    check(home_before == home_state(home), "standalone commands changed user files with PATH disabled")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dist-a", type=Path)
    parser.add_argument("--dist-b", type=Path)
    args = parser.parse_args()
    check(bool(args.dist_a) == bool(args.dist_b), "both version directories are required")
    name, tools = target(platform.system(), platform.machine())
    with tempfile.TemporaryDirectory(prefix="jm-distribution-") as tmp:
        smoke(Path(tmp).resolve(strict=True), name, tools, args.dist_a, args.dist_b)
    print("PASS temporary fixtures removed")


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        frames = traceback.extract_tb(exc.__traceback__)
        where = " > ".join(f"{f.name}:{f.lineno}" for f in frames if f.filename == __file__)
        reason = str(exc) if isinstance(exc, Failure) else type(exc).__name__
        print(f"FAIL {where} {reason}", file=sys.stderr)
        sys.exit(1)
