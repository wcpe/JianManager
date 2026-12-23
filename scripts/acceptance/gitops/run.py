#!/usr/bin/env python3
"""在隔离临时目录内验证集成分支的真实 CP/Worker 纵向流程，不复用既有数据。"""
import base64
import hashlib
import json
import os
import shutil
import signal
import socket
import sqlite3
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
OUT = Path(__file__).resolve().parent
RUN = OUT / ("run-" + uuid.uuid4().hex[:8])
FIXTURE = ROOT.parent / "gitops-config-source" / ".tmp" / "fr-services"


def free_ports(count: int) -> list[int]:
    socks = []
    ports = []
    try:
        for _ in range(count):
            s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            s.bind(("127.0.0.1", 0))
            socks.append(s)
            ports.append(s.getsockname()[1])
    finally:
        for s in socks:
            s.close()
    return ports


class Client:
    def __init__(self, base: str, token: str | None = None):
        self.base = base
        self.token = token

    def call(self, method: str, path: str, body=None, expect=(200,), raw: bytes | None = None,
             content_type: str = "application/json", headers: dict | None = None):
        data = raw
        hdrs = dict(headers or {})
        if body is not None:
            data = json.dumps(body).encode()
            hdrs["Content-Type"] = "application/json"
        if data is not None:
            hdrs.setdefault("Content-Type", content_type)
        if self.token:
            hdrs["Authorization"] = "Bearer " + self.token
        req = urllib.request.Request(self.base + path, data=data, method=method, headers=hdrs)
        try:
            with urllib.request.urlopen(req, timeout=60) as resp:
                status = resp.status
                payload = resp.read()
        except urllib.error.HTTPError as e:
            status = e.code
            payload = e.read()
        except Exception as e:
            raise RuntimeError(f"{method} {path} 请求异常 {type(e).__name__}") from None
        try:
            parsed = json.loads(payload) if payload else None
        except Exception:
            parsed = payload.decode(errors="replace")[:500]
        if status not in expect:
            brief = parsed
            if isinstance(brief, dict):
                brief = {k: brief.get(k) for k in ("error", "message") if k in brief}
            raise AssertionError(f"{method} {path} -> {status}, want {expect}, response={brief}")
        return status, parsed


def wait_for(fn, timeout: float, reason: str):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = fn()
        if value:
            return value
        time.sleep(0.5)
    raise AssertionError("等待超时: " + reason)


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def multipart(fields: dict[str, str], file_field: str, filename: str, content: bytes):
    boundary = "----jm-accept-" + uuid.uuid4().hex
    parts = []
    for k, v in fields.items():
        parts.append(f"--{boundary}\r\nContent-Disposition: form-data; name=\"{k}\"\r\n\r\n{v}\r\n".encode())
    parts.append((f"--{boundary}\r\nContent-Disposition: form-data; name=\"{file_field}\"; filename=\"{filename}\"\r\n"
                  "Content-Type: application/octet-stream\r\n\r\n").encode() + content + b"\r\n")
    parts.append(f"--{boundary}--\r\n".encode())
    return b"".join(parts), f"multipart/form-data; boundary={boundary}"


def stop(proc):
    if proc is None or proc.poll() is not None:
        return
    proc.terminate()
    try:
        proc.wait(timeout=15)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=5)


def main():
    if len(sys.argv) != 1:
        raise SystemExit("无参数运行")
    RUN.mkdir(parents=True, exist_ok=False)
    cp = wk = None
    cp_port, cp_grpc, wk_grpc, wk_ws = free_ports(4)
    base = f"http://127.0.0.1:{cp_port}"
    db_path = RUN / "cp.db"
    cp_env = os.environ.copy()
    gh_token = subprocess.check_output(["gh", "auth", "token"], text=True).strip()
    if not gh_token:
        raise AssertionError("gh 登录令牌不可用")
    cp_env.update({
        "JIANMANAGER_SERVER_PORT": str(cp_port),
        "JIANMANAGER_DATABASE_DRIVER": "sqlite",
        "JIANMANAGER_DATABASE_DSN": str(db_path),
        "JIANMANAGER_GRPC_PORT": str(cp_grpc),
        "JIANMANAGER_DATA_DIR": str(RUN / "cp-data"),
        "JIANMANAGER_LOG_LEVEL": "info",
        "JIANMANAGER_LOG_FORMAT": "text",
        "JIANMANAGER_JWT_SECRET": "acceptance-jwt-secret",
        "JIANMANAGER_JWT_WS_SECRET": "acceptance-ws-secret",
        "JM_GITOPS_TOKEN_ACCEPT": gh_token,
        "JM_GITOPS_WRITE_TOKEN_1": gh_token,
        "JM_GITOPS_WRITE_TOKEN_2": gh_token,
        "JM_GITOPS_WRITE_TOKEN_3": gh_token,
    })
    cp_log = open(RUN / "cp.log", "wb")
    try:
        subprocess.run(["go", "build", "-o", str(RUN / "cp"), "./apps/control-plane"], cwd=ROOT, check=True,
                       stdout=subprocess.DEVNULL)
        subprocess.run(["go", "build", "-o", str(RUN / "worker"), "./apps/worker"], cwd=ROOT, check=True,
                       stdout=subprocess.DEVNULL)
        cp = subprocess.Popen([str(RUN / "cp")], cwd=ROOT, env=cp_env, stdout=cp_log, stderr=subprocess.STDOUT,
                              start_new_session=True)
        anon = Client(base)
        wait_for(lambda: _ready(base), 30, "CP 就绪")
        _, setup = anon.call("POST", "/api/v1/setup", {"username": "admin", "password": "acceptance-password-123"},
                             expect=(200, 201))
        token = setup.get("accessToken") or setup.get("token")
        assert token, "初始化未返回访问令牌"
        api = Client(base, token)

        # P1：绑定并同步真实隔离私有仓
        src = api.call("PUT", "/api/v1/gitops/source", {
            "revision": 0, "owner": "wcpe", "repo": "jm-gitops-acceptance-20261221", "branch": "acceptance",
            "enabled": True, "pollSeconds": 300, "tokenEnv": "JM_GITOPS_TOKEN_ACCEPT", "webhookEnv": "",
        })[1]
        api.call("POST", "/api/v1/gitops/source/sync", expect=(202,))
        src = wait_for(lambda: _source_ready(api), 40, "GitHub 配置源同步")
        source_commit, source_tree, source_revision = src["commit"], src["tree"], src["revision"]
        assert len(source_commit) == 40 and len(source_tree) == 40 and source_revision >= 1

        # Worker 注册与反向隧道
        enroll = api.call("POST", "/api/v1/nodes/enroll-token", {"name": "acceptance-worker"}, expect=(200, 201))[1]
        enroll_token = enroll.get("token") or enroll.get("enrollToken")
        assert enroll_token, "签发注册令牌失败"
        wk_env = os.environ.copy()
        wk_env.update({
            "PATH": str(FIXTURE) + os.pathsep + wk_env.get("PATH", ""),
            "JIANMANAGER_CONTROL_PLANE_GRPC": f"127.0.0.1:{cp_grpc}",
            "JIANMANAGER_GRPC_PORT": str(wk_grpc),
            "JIANMANAGER_WS_PORT": str(wk_ws),
            "JIANMANAGER_HOST": "127.0.0.1",
            "JIANMANAGER_NODE_NAME": "acceptance-worker",
            "JIANMANAGER_DATA_DIR": str(RUN / "worker-data"),
            "JIANMANAGER_ENROLL_TOKEN": enroll_token,
            "JIANMANAGER_JWT_SECRET": "acceptance-jwt-secret",
            "JIANMANAGER_GRACEFUL_STOP_TIMEOUT": "2s",
        })
        wk_log = open(RUN / "worker.log", "wb")
        wk = subprocess.Popen([str(RUN / "worker")], cwd=ROOT, env=wk_env, stdout=wk_log, stderr=subprocess.STDOUT,
                              start_new_session=True)
        node = wait_for(lambda: _online_node(api), 40, "Worker 注册上线")
        node_id = node["id"]

        # 创建并登记实例（真实 Worker 目录）
        _, inst = api.call("POST", "/api/v1/instances", {
            "nodeId": node_id, "name": "acceptance-instance", "type": "generic", "role": "universal",
            "processType": "direct", "startCommand": "while true; do sleep 5; done", "autoRestart": False,
        }, expect=(201, 200))
        instance_id, instance_uuid, work_rel = inst["id"], inst["uuid"], inst["workDir"]
        wait_for(lambda: _instance_visible(api, instance_id), 20, "实例登记可见")
        work_dir = RUN / "worker-data" / work_rel
        (work_dir / "config").mkdir(parents=True, exist_ok=True)
        props = b"motd=Acceptance Worker\nview-distance=8\n"
        cfg = b"feature: true\n"
        (work_dir / "server.properties").write_bytes(props)
        (work_dir / "config" / "acceptance.yml").write_bytes(cfg)

        # P2：真实上传制品 -> 登记目录 -> 经反向隧道分发到真实 Worker
        jar = b"PK\x03\x04" + b"acceptance-artifact-" * 64
        jar_sha = sha256_bytes(jar)
        body, ctype = multipart({"type": "core", "name": "acceptance-core", "version": "1.0.0"},
                                "file", "acceptance-core.jar", jar)
        _, asset = api.call("POST", "/api/v1/assets", raw=body, content_type=ctype, expect=(201, 200))
        assert asset["sha256"] == jar_sha
        _, version = api.call("POST", "/api/v1/artifact-catalog", {
            "assetId": asset["id"], "type": "core", "packageKey": "acceptance",
            "sourceKey": "acceptance", "version": "1.0.0", "sha256": jar_sha,
        }, expect=(201, 200))
        _, detail = api.call("GET", f"/api/v1/artifact-catalog/assets/{asset['id']}")
        assert detail["references"]["catalogVersions"] >= 1
        _, receipt = api.call("POST", f"/api/v1/artifact-catalog/versions/{version['id']}/distribute",
                              {"nodeId": node_id}, expect=(200, 201, 202))
        assert receipt["sha256"] == jar_sha and receipt["size"] == len(jar)
        cache_path = RUN / "worker-data" / "var" / "artifact-cache" / jar_sha[:2] / jar_sha
        wait_for(lambda: cache_path.is_file() and cache_path.stat().st_size == len(jar), 15, "Worker 制品缓存落盘")
        api.call("DELETE", f"/api/v1/assets/{asset['id']}", expect=(409, 422))

        # P3：真实工作区读取、编辑、暂存、提交（不推送改动）
        _, ws = api.call("POST", "/api/v1/gitops/workspaces", {"sourceId": 1, "branch": "acceptance"}, expect=(201, 200))
        ws_id = ws["id"]
        _, detail_ws = api.call("GET", f"/api/v1/gitops/workspaces/{ws_id}")
        path = "acceptance-note.properties"
        api.call("PUT", f"/api/v1/gitops/workspaces/{ws_id}/files/{urllib.parse.quote(path)}",
                 {"content": "note=acceptance\n", "revision": 0}, expect=(200, 201))
        _, diff = api.call("GET", f"/api/v1/gitops/workspaces/{ws_id}/diff")
        assert any(i.get("path") == path for i in diff.get("items", [])), "工作区差异未包含新文件"
        api.call("POST", f"/api/v1/gitops/workspaces/{ws_id}/stage", {"paths": [path]}, expect=(200,))
        _, detail_ws = api.call("GET", f"/api/v1/gitops/workspaces/{ws_id}")
        _, commit = api.call("POST", f"/api/v1/gitops/workspaces/{ws_id}/commits", {
            "message": "test: 集成验收提交", "expectedHead": detail_ws["headCommit"],
        }, expect=(201, 200))
        assert len(commit.get("commit", "")) == 40 or len(commit.get("commitSha", "")) == 40

        # P4：Worker 只读采集、导入预览与确认、漂移采样
        _, allow = api.call("GET", f"/api/v1/gitops/collection-allowlists/{instance_id}")
        allow_rev = allow["revision"]
        _, coll = api.call("POST", "/api/v1/gitops/collections", {
            "instanceIds": [instance_id], "allowlistRevision": allow_rev,
        }, expect=(201, 200))
        coll_id = coll["collectionId"]
        _, coll_detail = api.call("GET", f"/api/v1/gitops/collections/{coll_id}")
        assert coll_detail["state"] == "finished" and coll_detail.get("errorCode", "") == ""
        snaps = {s["path"]: s for s in coll_detail["snapshots"]}
        assert snaps["server.properties"]["sha256"] == sha256_bytes(props)
        assert snaps["config/acceptance.yml"]["sha256"] == sha256_bytes(cfg)
        _, preview = api.call("POST", "/api/v1/gitops/imports/preview", {
            "sourceType": "flat_git", "sourceId": 1, "revision": source_commit, "environment": "default",
        }, expect=(200, 201))
        batch_id = preview["id"]
        entry = next(e for e in preview["entries"] if e["targetPath"] == "acceptance-flat.properties")
        _, confirmed = api.call("POST", f"/api/v1/gitops/imports/{batch_id}/confirm", {
            "revision": preview["revision"], "entries": [{"entryId": entry["id"], "selected": True}],
        }, expect=(200,))
        assert confirmed.get("workspaceId"), "导入确认未生成工作区"
        api.call("GET", f"/api/v1/gitops/workspaces/{confirmed['workspaceId']}")
        _, drift_sample = api.call("POST", f"/api/v1/gitops/drift/{instance_id}/sample", expect=(200,))
        assert drift_sample["instanceId"] == instance_id

        # 启动实例使 P5 目标快照满足在线条件
        api.call("POST", f"/api/v1/instances/{instance_id}/start", expect=(200, 202))
        wait_for(lambda: _instance_running(api, instance_id), 25, "实例运行")

        # P5：注入隔离制品锁后创建、读取、验证与列表查询清单
        lock_id = "acceptance-lock-1"
        entries = [{
            "targetId": instance_id, "kind": "artifact", "path": "core/acceptance-core.jar",
            "version": "1.0.0", "digest": jar_sha, "source": "artifact",
        }]
        lock_entries = json.dumps(entries, separators=(",", ":"), sort_keys=True)
        lock_digest = hashlib.sha256(lock_entries.encode()).hexdigest()
        con = sqlite3.connect(str(db_path), timeout=20)
        try:
            con.execute(
                "INSERT OR REPLACE INTO release_artifact_locks (id, digest, entries, available, created_at) VALUES (?,?,?,?,datetime('now'))",
                (lock_id, lock_digest, lock_entries, 1))
            con.commit()
        finally:
            con.close()
        manifest_body = {
            "sourceCommit": source_commit, "environment": "default", "artifactLockId": lock_id,
            "targetIds": [instance_id], "expectedRevision": source_revision,
        }
        _, manifest = api.call("POST", "/api/v1/gitops/manifests", manifest_body, expect=(201, 200))
        manifest_id = manifest["id"]
        assert len(manifest["digest"]) == 64 and manifest["state"] == "candidate"
        _, manifest_get = api.call("GET", f"/api/v1/gitops/manifests/{manifest_id}")
        assert manifest_get["digest"] == manifest["digest"]
        _, items = api.call("GET", f"/api/v1/gitops/manifests/{manifest_id}/items")
        assert items["total"] >= 2
        _, listed = api.call("GET", "/api/v1/gitops/manifests?environment=default")
        assert any(m["id"] == manifest_id for m in listed["items"])
        _, verified = api.call("POST", f"/api/v1/gitops/manifests/{manifest_id}/verify")
        assert verified["state"] == "verified", verified
        _, reused = api.call("POST", "/api/v1/gitops/manifests", manifest_body, expect=(200, 201))
        assert reused["id"] == manifest_id

        # P8 路由集成（真实 RustFS 恢复另由 P8 真实验收覆盖）
        api.call("GET", f"/api/v1/instances/{instance_id}/world-backups/policy", expect=(200,))
        api.call("GET", f"/api/v1/instances/{instance_id}/world-backups/runs", expect=(200,))

        # 重启 CP，验证完整数据库迁移和持久化数据
        stop(cp)
        cp_log.close()
        cp_log = open(RUN / "cp.log", "ab")
        cp = subprocess.Popen([str(RUN / "cp")], cwd=ROOT, env=cp_env, stdout=cp_log, stderr=subprocess.STDOUT,
                              start_new_session=True)
        wait_for(lambda: _ready(base), 30, "CP 重启就绪")
        _, manifest_after = api.call("GET", f"/api/v1/gitops/manifests/{manifest_id}")
        assert manifest_after["digest"] == manifest["digest"] and manifest_after["state"] == "verified"
        api.call("GET", f"/api/v1/gitops/workspaces/{ws_id}")
        api.call("GET", f"/api/v1/gitops/collections/{coll_id}")

        result = {
            "branch": subprocess.check_output(["git", "branch", "--show-current"], cwd=ROOT, text=True).strip(),
            "revision": subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip(),
            "p1_source_commit": source_commit,
            "p2_asset_size": len(jar),
            "p2_distributed_sha256": receipt["sha256"],
            "p3_workspace_id": ws_id,
            "p3_commit": commit.get("commit") or commit.get("commitSha"),
            "p4_collection_id": coll_id,
            "p4_collected_paths": sorted(snaps.keys()),
            "p4_import_batch": batch_id,
            "p5_manifest_id": manifest_id,
            "p5_manifest_digest": manifest["digest"],
            "p5_verify_state": verified["state"],
            "p8_policy_route": 200,
            "restart_persisted": True,
            "schema_tables": _table_count(db_path),
        }
        (OUT / "result.json").write_text(json.dumps(result, indent=2, ensure_ascii=False) + "\n")
        print(json.dumps(result, ensure_ascii=False))
    finally:
        stop(cp)
        stop(wk)
        try:
            cp_log.close()
        except Exception:
            pass
        try:
            wk_log.close()
        except Exception:
            pass


def _ready(base: str) -> bool:
    try:
        with urllib.request.urlopen(base + "/api/v1/setup", timeout=2) as r:
            return r.status < 500
    except urllib.error.HTTPError as e:
        return e.code < 500
    except Exception:
        return False


def _source_ready(api: Client):
    try:
        src = api.call("GET", "/api/v1/gitops/source")[1]
    except Exception:
        return None
    commit = src.get("commit") or ""
    tree = src.get("tree") or ""
    if len(commit) == 40 and len(tree) == 40 and src.get("lastSuccessAt"):
        return src
    return None


def _online_node(api: Client):
    try:
        res = api.call("GET", "/api/v1/nodes")[1]
    except Exception:
        return None
    items = res if isinstance(res, list) else res.get("items") or res.get("data") or []
    for n in items:
        if n.get("name") == "acceptance-worker" and n.get("status") == 1:
            return n
    return None


def _instance_visible(api: Client, iid: int):
    try:
        api.call("GET", f"/api/v1/instances/{iid}")
        return True
    except Exception:
        return False


def _instance_running(api: Client, iid: int) -> bool:
    try:
        inst = api.call("GET", f"/api/v1/instances/{iid}")[1]
        return inst.get("status") == "RUNNING"
    except Exception:
        return False


def _table_count(db_path: Path) -> int:
    con = sqlite3.connect(str(db_path))
    try:
        return con.execute("SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'").fetchone()[0]
    finally:
        con.close()


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        print("验收失败:", type(exc).__name__, str(exc)[:500], file=sys.stderr)
        raise SystemExit(1) from None
