"""Exercise jmctl against real Windows services on an isolated CI runner.

Build each input directory from the same sources with a distinct injected
version. Keep credentials, component logs and complete JSON responses off CI
stdout. Every service name, path and account belongs to this invocation.
"""

import argparse
import ctypes
import hashlib
import http.client
import json
import os
import re
import secrets
import shutil
import socket
import subprocess
import sys
import time
import traceback
from contextlib import ExitStack
from pathlib import Path


LOOPBACK = "127.0.0.1"
ROLES = ("control-plane", "worker", "jmctl")
SERVICES = ("cp", "worker")


class CheckFailed(Exception):
    """Only pass non-sensitive diagnostics through this exception."""


def check(ok, label):
    if not ok:
        raise CheckFailed(label)


def wait_until(predicate, label, timeout=45):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        value = predicate()
        if value:
            return value
        time.sleep(0.5)
    raise CheckFailed("timeout waiting for " + label)


def run(*args, stdin="", timeout=40, env=None):
    return subprocess.run(
        list(map(str, args)), input=stdin, capture_output=True, timeout=timeout,
        encoding="utf-8", errors="replace", env=env, check=False,
    )


def system(tool, *args):
    exe = Path(os.environ["SystemRoot"]) / "System32" / tool
    return run(exe, *args)


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def local_dir(path, parent):
    check(path.is_dir() and path.resolve() == path and path.parent == parent,
          "unexpected test directory")


def private_fixture(parent):
    # Set the complete protected DACL at creation. Editing inherited rights
    # on a tempfile leaves any explicit creator grants in place.
    from ctypes import wintypes as w

    class SecurityAttributes(ctypes.Structure):
        _fields_ = (("size", w.DWORD), ("descriptor", w.LPVOID), ("inherit", w.BOOL))

    base = parent / ("jmctl-ci-" + secrets.token_hex(16))
    kernel = ctypes.WinDLL("kernel32", use_last_error=True)
    create = kernel.CreateDirectoryW
    create.argtypes = (w.LPCWSTR, ctypes.POINTER(SecurityAttributes))
    create.restype = w.BOOL
    kernel.LocalFree.argtypes = (w.LPVOID,)
    kernel.LocalFree.restype = w.LPVOID
    convert = ctypes.WinDLL("advapi32").ConvertStringSecurityDescriptorToSecurityDescriptorW
    convert.argtypes = (w.LPCWSTR, w.DWORD, ctypes.POINTER(w.LPVOID), ctypes.POINTER(w.DWORD))
    convert.restype = w.BOOL
    sd = w.LPVOID()
    # Full access only for LocalSystem and local administrators.
    check(convert("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", 1, ctypes.byref(sd), None),
          "private fixture descriptor")
    try:
        security = SecurityAttributes(ctypes.sizeof(SecurityAttributes), sd, False)
        check(create(str(base), ctypes.byref(security)), "create private fixture")
    finally:
        kernel.LocalFree(sd)
    local_dir(base, parent)
    return base


def release(source, directory, version):
    directory.mkdir()
    artifacts = []
    for role in ROLES:
        path = directory / (role + ".exe")
        shutil.copyfile(source / path.name, path)
        result = run(path, "--version")
        check(result.returncode == 0 and result.stdout.strip() == version, role + " version")
        artifacts.append(dict(role=role, file=path.name, version=version, os="windows",
                              arch="amd64", sha256=digest(path), size=path.stat().st_size))
    manifest = dict(formatVersion=1, version=version, os="windows", arch="amd64", artifacts=artifacts)
    (directory / "manifest.json").write_text(json.dumps(manifest), encoding="utf-8")
    return {entry["role"]: entry["sha256"] for entry in artifacts}


def reserve_ports(count=3):
    # Reserve all ports simultaneously to avoid allocating the same port twice.
    with ExitStack() as stack:
        endpoints = [stack.enter_context(socket.socket()) for _ in range(count)]
        for endpoint in endpoints:
            endpoint.bind((LOOPBACK, 0))
        return [s.getsockname()[1] for s in endpoints]


def listeners():
    result = system("netstat.exe", "-ano", "-p", "tcp")
    check(result.returncode == 0, "netstat query")
    rows = {}
    for line in result.stdout.splitlines():
        fields = line.split()
        if len(fields) == 5 and fields[3] == "LISTENING":
            host, port = fields[1].rsplit(":", 1)
            rows[int(port)] = (host, int(fields[4]))
    return rows


def registered_image(name):
    import winreg

    key = "SYSTEM\\CurrentControlSet\\Services\\" + name
    try:
        with winreg.OpenKey(winreg.HKEY_LOCAL_MACHINE, key) as service:
            return tuple(winreg.QueryValueEx(service, k)[0] for k in ("ImagePath", "Start"))
    except FileNotFoundError:
        return None


def verify_recovery(name):
    # Read SCM's typed recovery actions. Localized sc.exe text may omit a
    # terminal no-op, causing the final restart to repeat indefinitely.
    from ctypes import wintypes as w

    class Action(ctypes.Structure):
        _fields_ = (("kind", w.DWORD), ("delay", w.DWORD))

    class FailureActions(ctypes.Structure):
        _fields_ = (("reset", w.DWORD), ("message", w.LPWSTR), ("command", w.LPWSTR),
                    ("count", w.DWORD), ("actions", ctypes.POINTER(Action)))

    scm = ctypes.WinDLL("advapi32")
    scm.OpenSCManagerW.argtypes = (w.LPCWSTR, w.LPCWSTR, w.DWORD)
    scm.OpenServiceW.argtypes = (w.HANDLE, w.LPCWSTR, w.DWORD)
    scm.OpenSCManagerW.restype = scm.OpenServiceW.restype = w.HANDLE
    scm.CloseServiceHandle.argtypes = (w.HANDLE,)
    scm.QueryServiceConfig2W.argtypes = (w.HANDLE, w.DWORD, w.LPVOID, w.DWORD, w.LPDWORD)
    with ExitStack() as handles:
        manager = scm.OpenSCManagerW(None, None, 1)  # SC_MANAGER_CONNECT
        check(manager, "SCM connect")
        handles.callback(scm.CloseServiceHandle, manager)
        service = scm.OpenServiceW(manager, name, 1)  # SERVICE_QUERY_CONFIG
        check(service, "SCM read service")
        handles.callback(scm.CloseServiceHandle, service)
        buffer = ctypes.create_string_buffer(8192)
        size = w.DWORD()
        check(scm.QueryServiceConfig2W(service, 2, buffer, len(buffer), ctypes.byref(size)),
              "SCM read failure actions")
        config = FailureActions.from_buffer(buffer)
        check(config.reset == 300 and config.count == 4 and config.actions, "SCM recovery count")
        actions = [(item.kind, item.delay) for item in config.actions[:config.count]]
        check(actions == [(1, 5000), (1, 15000), (1, 30000), (0, 0)], "SCM bounded recovery")


class Lifecycle:
    def __init__(self, base, first, second):
        self.base = base
        self.root = base / "部署 one"
        self.first, self.second = first, second
        self.sources = {first: base / "source", second: base / "next"}
        self.hashes = {}
        self.deployment = hashlib.sha256(str(self.root).lower().encode()).hexdigest()[:16]
        prefix = "jianmanager-" + self.deployment + "-"
        self.names = {"cp": prefix + "cp", "worker": prefix + "worker-default"}
        self.cp, self.worker = self.root / "cp", self.root / "workers/default"
        self.identity = self.worker / "data/etc/node-identity.json"
        self.db = self.cp / "data/jianmanager.db"
        self.manifest = self.root / "install.json"
        self.secrets = []
        self.installers = {}
        self.created = False
        self.auth = self.node = ""
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("JIANMANAGER_")}
        for key in ("LOCALAPPDATA", "APPDATA"):
            folder = base / key
            folder.mkdir()
            self.env[key] = str(folder)
        self.http, self.grpc, self.ws = reserve_ports()

    def registration(self, key, version=None):
        # A partially completed switch can point at either release. Never send a
        # control to an unrecognized image, even on the failure cleanup path.
        entry = registered_image(self.names[key])
        if entry is None:
            return None
        folder = self.cp if key == "cp" else self.worker
        role = "control-plane" if key == "cp" else "worker"
        for v in self.sources:
            exe = folder / "versions" / v / (role + ".exe")
            config = folder / (role + ".yml")
            if entry[0] == f'"{exe}" "{config}"':
                check(not version or v == version, key + " registered version")
                return entry[1]
        raise CheckFailed(key + " unexpected service image")

    def scm(self, key, action):
        check(action in ("queryex", "start", "stop", "delete"), "SCM verb")
        if action != "queryex":
            check(self.registration(key) is not None, key + " service ownership")
        result = system("sc.exe", action, self.names[key])
        if action == "queryex" and result.returncode == 1060:
            return None
        check(result.returncode == 0, f"SCM {action} {key} code={result.returncode}")
        return result.stdout

    def state(self, key):
        raw = self.scm(key, "queryex")
        if raw is None:
            return None
        state = re.search(r"\bSTATE\s*:\s*(\d+)", raw)
        pid = re.search(r"\bPID\s*:\s*(\d+)", raw)
        check(state and pid, key + " SCM state and PID")
        return int(state[1]), int(pid[1])

    def permission_failure(self, reason):
        # Report the failing level without exposing the runner path, SID or raw output.
        match = re.search(r"\[(acl-[a-z0-9-]+)\]", reason)
        if not match:
            return "unknown"
        path = Path(reason.rsplit(": ", 1)[-1])
        levels = {
            self.base.parent: "volume", self.base: "fixture", self.root: "root",
            self.manifest: "manifest", self.cp: "cp", self.worker: "worker",
            self.cp / "control-plane.yml": "config", self.worker / "worker.yml": "config",
            self.cp / "data/etc/jmctl-jwt.key": "key",
            self.cp / "data/etc": "private", self.worker / "data/etc": "private",
        }
        return levels.get(path, "child") + "/" + match[1]

    def jm(self, *args, stdin="", refusal=""):
        tool = (self.sources[self.first] if args[0] == "install" else self.root) / "jmctl.exe"
        if self.installers:
            if args[0] == "install" or args[:2] == ("worker", "repair"):
                tool = self.installers[self.first]
            elif args[0] in ("check-update", "upgrade", "rollback"):
                tool = self.installers[self.second]
        target = ["--name", "default"] if args[0] == "worker" else []
        result = run(tool, *args, "--dir", self.root, *target, "--json",
                     stdin=stdin, timeout=360, env=self.env)
        check(not any(s in result.stdout + result.stderr for s in self.secrets if s),
              "credential in jmctl output")
        data = json.loads(result.stdout)
        command = " ".join(args[:2] if args[0] in SERVICES else args[:1])
        if refusal:
            check(result.returncode == data.get("exitCode") == 4 and refusal in str(data.get("error")),
                  command + " expected refusal")
        elif result.returncode:
            # Categorize common failures without copying paths or server responses.
            reason = str(data.get("error", ""))
            tags = [s for s in ("权限", "注册", "启动", "服务", "路径", "摘要", "停机",
                                 "绑定", "监听", "就绪", "身份", "IPC", "SCM", "超时") if s in reason]
            if "写权限不可信" in reason:
                tags.append(self.permission_failure(reason))
            raise CheckFailed(f"{command} exit={result.returncode} tags={','.join(tags)}")
        return data

    def api(self, route, body=None, expected=(200, 201, 202, 204)):
        # Check ownership before submitting even disposable credentials.
        state, pid = self.state("cp")
        check(state == 4 and pid > 0 and listeners().get(self.http) == (LOOPBACK, pid),
              "HTTP endpoint belongs to the running service")
        conn = http.client.HTTPConnection(LOOPBACK, self.http, timeout=15)
        try:
            headers = {"Content-Type": "application/json"}
            if self.auth:
                headers["Authorization"] = "Bearer " + self.auth
            conn.request("GET" if body is None else "POST", "/api/v1" + route,
                         None if body is None else json.dumps(body).encode(), headers)
            response = conn.getresponse()
            check(response.status in expected, f"{route} HTTP {response.status}")
            raw = response.read()
            return json.loads(raw) if raw else None
        finally:
            conn.close()

    def status(self, key):
        rows = self.jm(key, "status")["components"]
        check(len(rows) == 1 and rows[0]["serviceName"] == self.names[key], key + " unique target")
        return rows[0]

    def running(self, key, version):
        row = self.status(key)
        check(self.registration(key, version) == 2 and row["autoStart"], key + " auto start")
        check(row["running"] and row["pid"] > 0 and self.state(key) == (4, row["pid"]),
              key + " running PID")
        check(row["source"] == "scm+ipc" and row["generation"] and row["ready"]
              and row["runtimeVersion"] == row["version"] == version, key + " live IPC version")
        ports = listeners()
        for port in ((self.http, self.grpc) if key == "cp" else (self.ws,)):
            check(ports.get(port) == (LOOPBACK, row["pid"]), key + " loopback listener")
        if key == "worker":
            check(row["identitySaved"] and row["nodeUuid"] == self.node and row["tunnelOnline"],
                  "worker identity and tunnel")
        return row

    def stopped(self, key):
        row = self.status(key)
        check(self.state(key) == (1, 0) and row["running"] is False
              and row["serviceState"] == "stopped", key + " stopped")

    def stop(self, key):
        args = []
        if key == "worker":
            impact = self.jm(key, "stop", "--preview")["result"]
            check(not impact["blocked"] and not impact["interruptions"], "idle worker")
            args += ["--accept-impact", impact["fingerprint"]]
        self.jm(key, "stop", *args)
        self.stopped(key)

    def deny_unsafe(self, action, *, signing_key=False):
        # Only a newly installed test file is changed. Remove the temporary ACE
        # before launching a service and verify the original contents.
        target = self.cp / ("data/etc/jmctl-jwt.key" if signing_key else "control-plane.yml")
        level = "key" if signing_key else "config"
        # The path is created by the caller in this isolated fixture. Resolve may normalize the runner temporary drive alias. Product path checks still reject reparse points and foreign roots.\n        check(target.is_file(), "private test file")
        before = digest(target)
        users = "*S-1-5-32-545"
        check(system("icacls.exe", target, "/grant", users + ":W").returncode == 0,
              "create writable file fixture")
        try:
            reason = self.jm("cp", action, refusal="写权限不可信")["error"]
            tag = self.permission_failure(reason)
            check(tag.startswith(level + "/acl-writer-") and reason.endswith(str(target)),
                  "unsafe file check stopped at " + tag)
            expected = None if action == "apply" else (1, 0)
            check(self.state("cp") == expected, "untrusted file caused SCM mutation")
        finally:
            # Restore this fixture's inherited ACL before any service runs.
            check(system("icacls.exe", target, "/reset").returncode == 0,
                  "remove temporary file permission")
        check(digest(target) == before, "temporary file changed")

    def reject_unmanaged_bot(self):
        path = self.worker / "worker.yml"
        check(self.state("worker") is None and path.is_absolute() and path.parent.is_dir(), "unregistered worker fixture")
        original = path.read_bytes()
        check(b"bot_worker:" not in original, "bot already configured")
        # A different configured path must be refused by the registration
        # check itself. No bot executable or service is launched.
        alternate = json.dumps(str(self.base / "other-bot.exe"))
        try:
            path.write_bytes(original + f"\nbot_worker:\n  binary: {alternate}\n".encode())
            self.jm("worker", "apply", refusal="机器人程序与受管节点目录不符")
            check(self.state("worker") is None, "wrong bot path created a service")
        finally:
            path.write_bytes(original)

    def reject_empty_backup(self):
        # Before the very first panel start, exclusively create a disposable
        # empty file. Never truncate a database to exercise this guard.
        check(all(self.state(k) == (1, 0) for k in SERVICES), "stopped services before backup")
        with self.db.open("xb"):
            pass
        try:
            self.jm("backup", refusal="SQLite 主库为空")
            check(self.jm("backup", "list")["snapshots"] == [], "invalid snapshot registered")
        finally:
            check(self.db.stat().st_size == 0 and self.state("cp") == (1, 0),
                  "empty database fixture changed")
            self.db.unlink()
        print("PASS ordinary backup rejected empty SQLite without registering a snapshot", flush=True)

    def install(self):
        check(not self.root.exists() and all(self.state(k) is None for k in SERVICES), "fresh deployment")
        self.created = True
        self.jm("install", "all", "--source", self.sources[self.first], "--scope", "system",
                "--grpc-bind", LOOPBACK, "--http-port", self.http,
                "--grpc-port", self.grpc, "--ws-port", self.ws)
        manifest = json.loads(self.manifest.read_bytes())
        check(manifest["serviceScope"] == "system" and manifest["deploymentId"] == self.deployment,
              "installation target")
        check(all(self.state(k) is None for k in SERVICES), "unexpected file-only registration")
        self.deny_unsafe("apply")
        self.reject_unmanaged_bot()
        for key in SERVICES:
            self.jm(key, "apply")
            self.stopped(key)
            check(self.registration(key, self.first) == (2 if key == "cp" else 3), key + " startup type")
            verify_recovery(self.names[key])
        self.deny_unsafe("start")
        self.deny_unsafe("start", signing_key=True)
        print("PASS registration rejected bot path drift and startup rejected writable signing key", flush=True)
        self.reject_empty_backup()
        self.jm("cp", "start")
        check(self.running("cp", self.first)["setupRequired"] is True, "new panel")
        pending = self.status("worker")
        check(pending["installPhase"] == "pending-enrollment" and not pending["autoStart"],
              "worker awaits enrollment")
        print("PASS file install, ACL rejection, SCM registration and recovery policy", flush=True)

    def guided(self, installers):
        """Validate both signed-off CI builds before running an installer against SCM."""
        for version, tool in zip((self.first, self.second), installers):
            check(tool.is_file() and not tool.is_symlink(), "portable installer file")
            probe = run(tool, "--contents", "--json", timeout=120)
            check(probe.returncode == 0, "portable installer self-check")
            manifest = json.loads(probe.stdout)
            check(manifest["version"] == version and manifest["os"] == "windows"
                  and manifest["arch"] == "amd64", "portable version and target")
            artifacts = {a["role"]: a for a in manifest["artifacts"]}
            check(set(artifacts) == set(ROLES) | {"victoria-logs"}, "portable components")
            check(all(artifacts[r]["sha256"] == self.hashes[version][r] for r in ROLES),
                  "bundled components match verified fixture")
            self.installers[version] = tool
        print("PASS Windows portable executables and component manifests", flush=True)
        check(not self.root.exists() and all(self.state(k) is None for k in SERVICES), "fresh guided deployment")
        self.http, self.grpc, self.ws, log_port = reserve_ports(4)
        self.created = True
        self.jm("install", "all", "--scope", "system", "--guided", "--apply", "--log-port", log_port,
                "--http-port", self.http, "--grpc-port", self.grpc, "--ws-port", self.ws)
        check(self.api("/setup/status") == {"guided": True, "setupRequired": True}, "guided welcome")
        self.stopped("worker")
        self.user, self.password = "qa_" + secrets.token_hex(5), self.new_password()
        self.auth = self.api("/setup", {"username": self.user, "password": self.password})["accessToken"]
        self.secrets.append(self.auth)
        view = self.api("/setup/guide")
        check(view["managed"] and view["platform"] == "windows" and view["secure"], "Windows guided TLS")
        metadata = self.api("/setup/worker", {"action": "authorize"})
        check(set(metadata) == {"expiresAt", "pending"} and metadata["pending"], "private handoff")
        self.jm("worker", "enroll", "--local")
        wait_until(lambda: bool(self.api("/setup/guide")["digest"]), "guided verification", timeout=90)
        view = self.api("/setup/guide")
        check(view["online"] and view["fresh"] and view["logging"], "worker and log store")
        check(self.api("/setup/confirm", {"confirm": True, "digest": view["digest"]})["accepted"],
              "guided confirmation")
        self.node = self.api("/nodes")[0]["uuid"]
        self.stable = {path: digest(path) for path in (
            self.identity, self.identity.parent / "node-binding.json",
            self.identity.parent / "log-store.zip", self.cp / "data/etc/jmctl-jwt.key",
            self.cp / "data/etc/local.crt", self.cp / "data/etc/local.key",
            self.cp / "control-plane.yml", self.worker / "worker.yml",
        )}
        self.healthy(self.first)
        self.switch()
        self.recover()
        self.uninstall()
        print("PASS guided SCM, private enrollment, log store, upgrade, rollback and restore", flush=True)

    def new_password(self):
        value = secrets.token_urlsafe(26) + "!4Aa"
        self.secrets.append(value)
        return value

    def enroll(self):
        user = "test_" + secrets.token_hex(5)
        initial, self.password = self.new_password(), self.new_password()
        self.user = user
        self.auth = self.api("/setup", {"username": user, "password": initial})["accessToken"]
        self.secrets.append(self.auth)
        check(not self.api("/setup/status")["setupRequired"], "initialized panel")
        check(self.jm("cp", "users")["result"]["users"] == [user], "one administrator")
        result = self.jm("cp", "reset-password", "--user", user, "--password-stdin",
                         stdin=self.password + "\n")["result"]
        check(result["reset"] and result["unlocked"], "password reset")
        self.api("/nodes", expected=(401,))
        self.auth = ""
        self.api("/auth/login", {"username": user, "password": initial}, (401,))
        self.login()
        token = self.api("/nodes/enroll-token", {"nodeName": "default", "ttlMinutes": 5})["token"]
        self.secrets.append(token)
        self.jm("worker", "enroll", "--token-stdin", stdin=token + "\n")
        nodes = self.api("/nodes")
        check(len(nodes) == 1 and nodes[0]["name"] == "default", "first node")
        self.node = nodes[0]["uuid"]
        entries = self.api("/nodes/enroll-tokens")
        check(len(entries) == 1 and entries[0]["used"] and entries[0]["usedByNode"] == self.node,
              "single enrollment")
        check(self.identity.is_file() and not list(self.identity.parent.glob("jmctl-enroll.token*")),
              "identity retained, token consumed")
        self.stable = {path: digest(path) for path in (
            self.identity, self.identity.parent / "node-binding.json", self.cp / "data/etc/jmctl-jwt.key",
            self.cp / "control-plane.yml", self.worker / "worker.yml",
        )}
        self.healthy(self.first)
        print("PASS panel setup, session revocation, login, enrollment and tunnel", flush=True)

    def login(self):
        self.auth = ""
        self.auth = self.api("/auth/login", {"username": self.user, "password": self.password})["accessToken"]
        self.secrets.append(self.auth)

    def healthy(self, version):
        check(self.db.stat().st_size and all(digest(p) == d for p, d in self.stable.items()),
              "database, identity, keys and configuration")
        manifest = json.loads(self.manifest.read_bytes())
        check(not manifest.get("pendingUpgrade") and len(manifest["components"]) == 3,
              "settled deployment")
        check({c["role"] for c in manifest["components"]} == set(ROLES), "component inventory")
        for c in manifest["components"]:
            path = self.root / c["programPath"]
            check(c["version"] == version and c["sha256"] == digest(path) == self.hashes[version][c["role"]],
                  "installed artifact")
            if c["role"] == "worker":
                check(digest(path.parent / "bin/jmctl.exe") == self.hashes[version]["jmctl"],
                      "emergency tool version")
        check(self.running("cp", version)["setupRequired"] is False, "same initialized panel")

        def online():
            nodes = self.api("/nodes")
            return (len(nodes) == 1 and nodes[0]["uuid"] == self.node and nodes[0]["status"] == 1
                    and self.status("worker")["tunnelOnline"])

        wait_until(online, "same node online", timeout=75)
        self.running("worker", version)

    def cycle(self):
        before = {key: self.running(key, self.first) for key in SERVICES}
        spare = reserve_ports()[0]
        self.jm("cp", "config", "set", "--http-port", spare)
        check(self.jm("cp", "info")["result"]["httpPort"] == spare, "staged panel port")
        self.jm("cp", "config", "restore")
        check(self.jm("cp", "info")["result"]["httpPort"] == self.http
              and self.status("cp")["generation"] == before["cp"]["generation"],
              "restored in-use panel port without restart")
        self.login()
        print("PASS restored active panel port before restart, login still works", flush=True)
        for key in SERVICES:
            for verb, auto in (("disable", False), ("enable", True)):
                self.jm(key, verb)
                check(self.registration(key) == (2 if auto else 3)
                      and self.status(key)["autoStart"] is auto
                      and self.state(key) == (4, before[key]["pid"]), "live startup policy")
        self.jm("cp", "restart")
        self.healthy(self.first)
        check(self.status("cp")["generation"] != before["cp"]["generation"]
              and self.status("worker")["generation"] == before["worker"]["generation"],
              "CP-only replacement")
        impact = self.jm("worker", "restart", "--preview")["result"]
        self.jm("worker", "restart", "--accept-impact", impact["fingerprint"])
        self.healthy(self.first)
        current = self.status("worker")["generation"]
        check(current != before["worker"]["generation"], "worker replacement")
        self.jm("worker", "restart", "--accept-impact", impact["fingerprint"], refusal="影响或目标已变化")
        check(self.status("worker")["generation"] == current, "stale preview changed worker")
        self.stop("worker")
        self.stop("cp")
        # Boot the registered node without a panel, like SCM at machine startup.
        self.scm("worker", "start")

        def reconnecting():
            row = self.status("worker")
            return (row["source"] == "scm+ipc" and row["identitySaved"]
                    and row["nodeUuid"] == self.node and row["tunnelOnline"] is False
                    and row.get("reconnecting") is True and row.get("ready") is False)

        wait_until(reconnecting, "offline Worker management IPC")
        self.stop("worker")
        self.stopped("cp")
        for key in SERVICES:
            self.jm(key, "start")
        self.healthy(self.first)
        print("PASS three starts, autostart changes, stale preview and offline Worker stop", flush=True)

    def crash_recovery(self):
        # Use one handle for both inspection and termination so a recycled
        # service PID can never target a different process.
        from ctypes import wintypes

        kernel = ctypes.WinDLL("kernel32", use_last_error=True)
        kernel.OpenProcess.argtypes = (wintypes.DWORD, wintypes.BOOL, wintypes.DWORD)
        kernel.OpenProcess.restype = wintypes.HANDLE
        kernel.QueryFullProcessImageNameW.argtypes = (
            wintypes.HANDLE, wintypes.DWORD, wintypes.LPWSTR, wintypes.LPDWORD,
        )
        kernel.TerminateProcess.argtypes = (wintypes.HANDLE, wintypes.UINT)
        kernel.CloseHandle.argtypes = (wintypes.HANDLE,)
        old = self.running("cp", self.first)
        worker = self.running("worker", self.first)
        handle = kernel.OpenProcess(0x1000 | 0x0001, False, old["pid"])
        check(handle, "opening disposable panel process")
        try:
            name = ctypes.create_unicode_buffer(32768)
            size = wintypes.DWORD(len(name))
            expected = self.cp / "versions" / self.first / "control-plane.exe"
            check(kernel.QueryFullProcessImageNameW(handle, 0, name, ctypes.byref(size))
                  and Path(name.value) == expected and self.state("cp") == (4, old["pid"]),
                  "unexpected process before simulated panel crash")
            check(kernel.TerminateProcess(handle, 77), "simulated panel crash")
        finally:
            kernel.CloseHandle(handle)

        def replaced():
            row = self.status("cp")
            return row.get("ready") and row.get("generation") != old["generation"]

        wait_until(replaced, "SCM restart after abnormal exit", timeout=75)
        self.healthy(self.first)
        check(self.status("worker")["generation"] == worker["generation"], "unexpected worker restart")
        print("PASS SCM recovered panel crash, worker reconnected without restart", flush=True)

    def switch(self):
        source = () if self.installers else ("--source", self.sources[self.second])
        check(self.jm("check-update", *source)["updateAvailable"], "offline upgrade available")
        for verb, version, options in (("upgrade", self.second, source), ("rollback", self.first, ())):
            before = digest(self.manifest)
            active = {k: self.status(k)["generation"] for k in SERVICES}
            plan = self.jm(verb, *options, "--dry-run")
            check(plan["dryRun"] and before == digest(self.manifest), "read-only preview")
            check([c["role"] for c in plan["components"]] == list(ROLES), "deployment order")
            impact = plan["components"][1]["impact"]
            check(not impact["blocked"] and not impact["interruptions"], "idle switch")
            result = self.jm(verb, *options, "--expected-plan", plan["fingerprint"],
                             "--accept-impact", impact["fingerprint"])
            check(not result["dryRun"] and result["fingerprint"] == plan["fingerprint"]
                  and result["backupId"], verb + " committed")
            self.healthy(version)
            check(all(self.status(k)["generation"] != active[k] for k in SERVICES),
                  "both service generations replaced")
            print("PASS", verb, "runtime versions, digests, identities and startup policy", flush=True)

    def restore_missing_config(self, source):
        config = self.cp / "control-plane.yml"
        check(self.registration("cp", self.first) == 2
              and all(self.state(k) == (1, 0) for k in SERVICES), "registered stopped deployment")
        check(config.resolve() == config and digest(config) == self.stable[config]
              and digest(Path(source) / "cp/control-plane.yml") == self.stable[config],
              "known panel configuration in both fixture and snapshot")
        config.unlink()
        preview = self.jm("restore", "--from", source)
        check(not config.exists() and preview["result"] == "preview"
              and any("cp/control-plane.yml" in s.replace("\\", "/") for s in preview["changes"]),
              "missing configuration preview")
        result = self.jm("restore", "--from", source, "--yes")
        check(result["changes"] == preview["changes"] and digest(config) == self.stable[config]
              and self.registration("cp", self.first) == 2, "registered panel configuration restored")
        for key in SERVICES:
            self.stopped(key)
        print("PASS restored missing configuration with both SCM services stopped", flush=True)

    def recover(self):
        self.stop("worker")
        self.stop("cp")
        snapshot = self.jm("backup")["snapshots"][0]
        source = snapshot["directory"]
        check(snapshot["fileCount"] >= 6, "configuration, database, keys and identity")
        # Make a real account change through the panel, then require the
        # original password and original node to work after restoring SQLite.
        changed_password = self.new_password()
        self.jm("cp", "start")
        self.jm("cp", "reset-password", "--user", self.user, "--password-stdin",
                stdin=changed_password + "\n")
        self.auth = ""
        self.api("/auth/login", {"username": self.user, "password": self.password}, (401,))
        login = self.api("/auth/login", {"username": self.user, "password": changed_password})
        check(login["accessToken"], "post-backup account change")
        self.stop("cp")
        config = self.cp / "control-plane.yml"
        self.jm("cp", "config", "set", "--log-level", "warn")
        changed = digest(config)
        check(changed != self.stable[config], "configuration change")
        preview = self.jm("restore", "--from", source)
        check(preview["result"] == "preview" and digest(config) == changed
              and any("jianmanager.db" in change for change in preview["changes"]),
              "read-only restore preview")
        restored = self.jm("restore", "--from", source, "--yes")
        check(restored["changes"] == preview["changes"] and digest(config) == self.stable[config],
              "snapshot restored")
        for key in SERVICES:
            self.stopped(key)
        self.restore_missing_config(source)
        emergency = self.worker / "versions" / self.first / "bin/jmctl.exe"
        emergency.unlink()
        source = () if self.installers else ("--source", self.sources[self.first])
        report = self.jm("worker", "repair", *source)
        check(any(c["changed"] for c in report["components"])
              and digest(emergency) == self.hashes[self.first]["jmctl"], "same-version repair")
        for key in SERVICES:
            self.jm(key, "start")
        self.login()
        self.healthy(self.first)
        print("PASS private backup, restore, repair, restart and original login", flush=True)

    def uninstall(self):
        for key in ("worker", "cp"):
            self.jm(key, "uninstall", "--yes")
            wait_until(lambda: self.state(key) is None, key + " deregistration")
            check(self.db.stat().st_size and digest(self.identity) == self.stable[self.identity],
                  "uninstall retained data")
            if key == "worker":
                self.stop("cp")
                check(self.jm("backup")["snapshots"][0]["fileCount"] > 0, "remaining CP backup")
        rows = json.loads(self.manifest.read_bytes())["components"]
        check(all(row["installPhase"] == "detached" and not row["managed"]
                  for row in rows if row["role"] != "jmctl"), "detached service records")
        print("PASS partial uninstall, remaining backup, data retention and deregistration", flush=True)

    def file_only_uninstall(self):
        check(not self.root.exists() and all(self.state(k) is None for k in SERVICES),
              "fresh file-only deployment")
        self.created = True
        self.jm("install", "cp", "--source", self.sources[self.first], "--scope", "system",
                "--grpc-bind", LOOPBACK, "--http-port", self.http, "--grpc-port", self.grpc)
        check(self.state("cp") is None, "file install registered a service")
        saved = {path: digest(path) for path in (
            self.cp / "control-plane.yml", self.cp / "data/etc/jmctl-jwt.key",
        )}
        self.jm("cp", "uninstall", "--yes")
        rows = [c for c in json.loads(self.manifest.read_bytes())["components"]
                if c["role"] == "control-plane"]
        check(len(rows) == 1 and rows[0]["installPhase"] == "detached" and not rows[0]["managed"]
              and self.state("cp") is None and all(digest(p) == d for p, d in saved.items()),
              "file-only uninstall must retain original key and configuration")
        print("PASS file-only uninstall retained configuration and signing key without SCM", flush=True)

    def cleanup(self):
        # Fallback only for services owned by this temporary install on a
        # failed test. Normal success requires jmctl to remove both above.
        if not self.created:
            return
        for key in ("worker", "cp"):
            state = self.state(key)
            if state is None:
                continue
            if state[0] != 1:
                if state[0] != 3:
                    self.scm(key, "stop")
                wait_until(lambda: self.state(key) == (1, 0), key + " service cleanup")
            self.scm(key, "delete")
            wait_until(lambda: self.state(key) is None, key + " cleanup")
        check(not {self.http, self.grpc, self.ws}.intersection(listeners()), "test listeners released")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, required=True)
    parser.add_argument("--upgrade-source", type=Path, required=True)
    parser.add_argument("--version", default="1.2.3")
    parser.add_argument("--upgrade-version", default="1.2.4")
    parser.add_argument("--portable-installers", nargs=2, type=Path)
    args = parser.parse_args()
    check(os.name == "nt" and os.environ.get("GITHUB_ACTIONS") == "true"
          and ctypes.windll.shell32.IsUserAnAdmin(), "requires an elevated Windows Actions runner")
    versions = (args.version, args.upgrade_version)
    check(all(re.fullmatch(r"\d+\.\d+\.\d+", v) for v in versions)
          and versions[0] != versions[1], "two distinct fixture versions")
    # Avoid permission changes inherited from image-specific development tools.
    # Only change permissions on this invocation's newly created directory.
    parent = Path(Path(os.environ["SystemRoot"]).anchor).resolve(strict=True)
    base = private_fixture(parent)
    remove = True
    try:
        case = Lifecycle(base, *versions)
        for version, src in zip(versions, (args.source, args.upgrade_source)):
            case.hashes[version] = release(src, case.sources[version], version)
        check(all(case.hashes[case.first][r] != case.hashes[case.second][r] for r in ROLES),
              "two distinct builds")
        remove = False
        try:
            case.install()
            case.enroll()
            case.cycle()
            case.crash_recovery()
            case.switch()
            case.recover()
            case.uninstall()
        finally:
            case.cleanup()
            remove = True
        if args.portable_installers:
            folder = base / "guided"
            folder.mkdir()
            guided = Lifecycle(folder, *versions)
            guided.sources, guided.hashes = case.sources, case.hashes
            remove = False
            try:
                guided.guided(args.portable_installers)
            finally:
                guided.cleanup()
                remove = True
        # Use a second installation root and separate local discovery index.
        files = base / "files-only"
        files.mkdir()
        other = Lifecycle(files, *versions)
        other.sources = case.sources
        remove = False
        try:
            other.file_only_uninstall()
        finally:
            other.cleanup()
            remove = True
    finally:
        if remove:
            local_dir(base, parent)
            shutil.rmtree(base)
    print("PASS temporary files, listeners and SCM services removed", flush=True)


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        frames = traceback.extract_tb(exc.__traceback__)
        where = " > ".join(f"{f.name}:{f.lineno}" for f in frames if f.filename == __file__)
        reason = str(exc) if isinstance(exc, CheckFailed) else type(exc).__name__
        print(f"FAIL {where} {reason}", file=sys.stderr)
        sys.exit(1)
