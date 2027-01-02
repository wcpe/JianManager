"""镜像分发的离线契约测试。运行时不访问镜像仓库或启动服务。"""
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import tarfile
import unittest

import yaml

ROOT = Path(__file__).resolve().parents[1]
TOOLS = ("control-plane", "worker", "jm")


def load(relative):
    return yaml.load((ROOT / relative).read_text(encoding="utf-8"), Loader=yaml.BaseLoader)


class ContainerDistribution(unittest.TestCase):
    def test_compose_ready_for_pull_and_same_storage(self):
        build = load("docker-compose.yml")
        remote = load("docker-compose.ghcr.yml")
        self.assertEqual(set(remote["services"]), set(build["services"]))
        self.assertEqual(remote["volumes"], build["volumes"])
        for name, original in build["services"].items():
            service = remote["services"][name]
            self.assertIn("build", original)
            self.assertNotIn("build", service)
            role = "worker" if name == "worker-01" else name
            self.assertEqual(service["image"], f"ghcr.io/wcpe/jianmanager-{role}:${{JM_IMAGE_TAG:-latest}}")
            self.assertEqual(service["volumes"], original["volumes"])
            self.assertEqual({e.split("=")[0] for e in service["environment"]},
                             {e.split("=")[0] for e in original["environment"]})
        panel = remote["services"]["control-plane"]
        self.assertTrue(all(p.startswith("${JM_BIND_IP:-127.0.0.1}:") for p in panel["ports"]))
        for cp in (panel, build["services"]["control-plane"]):
            self.assertIn("${JIANMANAGER_JWT_SECRET:?", str(cp["environment"]))
            self.assertIn("JIANMANAGER_SERVER_DEV_MODE=false", cp["environment"])
            self.assertIn("JIANMANAGER_CLIENT_KEY_ENC_SECRET=${JIANMANAGER_CLIENT_KEY_ENC_SECRET:-}", cp["environment"])
            self.assertIn("JIANMANAGER_CONTAINER_MODE=true", cp["environment"])
        self.assertEqual(build["services"]["control-plane"]["build"]["args"]["VERSION"], "${JM_VERSION:-0.0.0-dev}")
        self.assertEqual(build["services"]["worker-01"]["build"]["args"]["VERSION"], "${JM_VERSION:-0.0.0-dev}")
        self.assertIn("JIANMANAGER_CONTAINER_MODE=true", build["services"]["worker-01"]["environment"])

    def test_native_matrix_and_publish_boundary(self):
        flow = load(".github/workflows/container-images.yml")
        self.assertEqual(set(flow["on"]), {"workflow_call"})
        self.assertEqual(flow["on"]["workflow_call"]["inputs"]["reuse_release"]["default"], "false")
        build = flow["jobs"]["build"]
        self.assertEqual(build["permissions"], {"contents": "read"})
        self.assertEqual({i["arch"] for i in build["strategy"]["matrix"]["include"]}, {"amd64", "arm64"})
        self.assertIn("jm-image-web", str(build["steps"]))
        self.assertIn("embed-controlplane", str(build["steps"]))
        self.assertIn("embed-worker", str(build["steps"]))
        self.assertIn("scripts/container/smoke.sh", str(build["steps"]))
        self.assertIn("-tags=docker_integration", str(build["steps"]))
        self.assertIn("TestDockerRealMachine", str(build["steps"]))
        self.assertNotIn("publish", flow["jobs"])
        publisher = load(".github/workflows/container-publish.yml")
        self.assertEqual(set(publisher["on"]), {"workflow_call"})
        publish = publisher["jobs"]["publish"]
        self.assertEqual(publish["concurrency"]["queue"], "max")
        self.assertIn("scripts/verify-release-tag.sh", str(publish))
        self.assertEqual(publish["concurrency"]["group"], "jianmanager-ghcr-latest")
        self.assertEqual(publish["permissions"], {"contents": "read", "packages": "write"})
        for guard in ["inputs.version", "refs/tags/v", "wcpe/JianManager"]:
            self.assertIn(guard, publish["if"])
        self.assertIn("scripts/container/publish.sh", str(publish["steps"]))
        self.assertNotIn("packages: write", str(flow))
        self.assertNotIn("docker login", str(build["steps"]))
        self.assertNotIn("docker push", str(build["steps"]))
        self.assertNotIn("container-publish.yml", str(load(".github/workflows/ci.yml")))
        release = load(".github/workflows/release.yml")["jobs"]
        caller, = (job for job in release.values() if job.get("uses", "").endswith("/container-publish.yml"))
        self.assertTrue({"metadata", "images", "release"}.issubset(caller["needs"]))

    def test_images_share_the_same_runtime(self):
        for role in TOOLS:
            recipe = (ROOT / f"Dockerfile.{role}").read_text(encoding="utf-8")
            self.assertIn("ARG JM_PAYLOAD=builder", recipe)
            self.assertIn("FROM ${JM_PAYLOAD} AS selected", recipe)
            self.assertIn("internal/version.Version=", recipe)
            self.assertIn(f'ENTRYPOINT ["/app/{role}"]', recipe)
        worker = (ROOT / "Dockerfile.worker").read_text(encoding="utf-8")
        self.assertIn("FROM eclipse-temurin:21-jre", worker)
        self.assertIn("SOURCE_DATE_EPOCH", (ROOT / "scripts/container/build.sh").read_text(encoding="utf-8"))
        self.assertIn("scripts/container/mcbot.sh", worker)
        cp = (ROOT / "Dockerfile.control-plane").read_text(encoding="utf-8")
        self.assertIn("ENV JIANMANAGER_SERVER_DEV_MODE=false", cp)
        self.assertIn("ENV JIANMANAGER_CONTAINER_MODE=true", cp)
        self.assertIn("go run ./scripts/embed-worker-manifest.go", cp)

    def test_reject_missing_or_mismatched_image_config(self):
        import sys
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / "preview.tar"
            tag = "jianmanager-control-plane:" + "1" * 40 + "-amd64"
            for records in ([], [{"RepoTags": [tag], "Config": "wrong.json"}]):
                with tarfile.open(path, "w") as archive:
                    for name, data in (("manifest.json", json.dumps(records).encode()), ("wrong.json", b"{}")):
                        header = tarfile.TarInfo(name)
                        header.size = len(data)
                        archive.addfile(header, io.BytesIO(data))
                result = subprocess.run([sys.executable, "-B", "scripts/container/image-config.py",
                                         str(path), "1" * 40, "amd64"], cwd=ROOT, capture_output=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(b"ValueError", result.stderr)

    @unittest.skipUnless(os.name == "posix" and shutil.which("bash"), "需要 Bash")
    def test_guards_reject_nonrelease_events_before_registry_access(self):
        with tempfile.TemporaryDirectory() as d:
            trap = Path(d) / "forbidden"
            for exe in ("gh", "docker", "git"):
                cmd = Path(d) / exe
                cmd.write_text('#!/bin/sh\ntouch "$FORBIDDEN"\nexit 90\n')
                cmd.chmod(0o755)
            env = dict(GITHUB_ACTIONS="true", GITHUB_REPOSITORY="wcpe/JianManager", GITHUB_EVENT_NAME="push",
                       GITHUB_REF="refs/tags/v1.2.3", GITHUB_SHA="1" * 40, FORBIDDEN=str(trap),
                       PATH=d + os.pathsep + os.environ["PATH"])
            for overrides in ({"GITHUB_REF": "refs/heads/master"}, {"GITHUB_REF": "refs/tags/v1.2.4"},
                              {"GITHUB_EVENT_NAME": "pull_request"}, {"GITHUB_REPOSITORY": "example/fork"},
                              {"GITHUB_ACTIONS": "false"}):
                result = subprocess.run(["bash", "scripts/container/publish.sh", d, "1.2.3"],
                                        cwd=ROOT, env={**env, **overrides})
                self.assertEqual(result.returncode, 1)
                self.assertFalse(trap.exists())


    @unittest.skipUnless(os.name == "posix" and shutil.which("bash") and shutil.which("jq"), "需要 Bash 和 jq")
    def test_version_and_manifest_recovery_without_publishing(self):
        # 全部外部写入命令由临时进程替身捕获，本测试没有网络或 Docker 副作用。
        with tempfile.TemporaryDirectory() as d:
            base = Path(d)
            tool = base / "fixture"
            tool.write_text(MOCK_REGISTRY)
            tool.chmod(0o755)
            for exe in ("gh", "docker", "git"):
                (base / exe).symlink_to(tool)
            for arch in ("amd64", "arm64"):
                with tarfile.open(base / f"images-{arch}.tar", "w") as archive:
                    def add(name, data):
                        entry = tarfile.TarInfo(name)
                        entry.size = len(data)
                        archive.addfile(entry, io.BytesIO(data))
                    records = []
                    for role in TOOLS:
                        config = f"{role}-{arch}".encode()
                        digest = hashlib.sha256(config).hexdigest()
                        path = f"blobs/sha256/{digest}" if arch == "amd64" else digest + ".json"
                        add(path, config)
                        records.append({"Config": path, "RepoTags": [f"jianmanager-{role}:{'1' * 40}-{arch}"]})
                    add("manifest.json", json.dumps(records).encode())
            env = dict(GITHUB_ACTIONS="true", GITHUB_REPOSITORY="wcpe/JianManager", GITHUB_EVENT_NAME="push",
                       GITHUB_REF="refs/tags/v1.2.3", GITHUB_SHA="1" * 40, GH_TOKEN="test", GITHUB_ACTOR="example",
                       TMPDIR=d, PATH=d + os.pathsep + os.environ["PATH"])
            for case, ok, pushes, tags in (("retag", False, 1, 0),
                                           ("late_version", False, 0, 0), ("late_match", True, 0, 0),
                                           ("late_arch_conflict", False, 0, 0), ("late_arch_match", True, 0, 0),
                                           ("late_denied", False, 0, 0),
                                           ("split", False, 0, 0), ("stale_index", True, 0, 3),
                                           ("bad_copy", False, 0, 1),
                                           ("switch", False, 6, 7), ("new", True, 6, 9), ("buildx_new", True, 6, 9),
                                           ("buildx_partial", True, 0, 3), ("rerun", True, 0, 0),
                                           ("wrong_ref", False, 0, 0), ("ambiguous", False, 0, 0),
                                           ("conflict", False, 0, 0), ("stale", True, 0, 0),
                                           ("inaccessible", False, 0, 0), ("partial", True, 0, 3),
                                           ("different_payload", False, 0, 0),
                                           ("different_config", False, 0, 0),
                                           ("blob_404", False, 0, 0)):
                with self.subTest(case=case):
                    log = base / "calls"
                    log.write_text("")
                    result = subprocess.run(["bash", "scripts/container/publish.sh", d, "1.2.3"],
                                            cwd=ROOT, env={**env, "CASE": case}, capture_output=True, text=True)
                    self.assertEqual(result.returncode == 0, ok, result.stderr)
                    calls = log.read_text().splitlines()
                    self.assertEqual(calls.count("push"), pushes)
                    self.assertEqual(calls.count("create"), tags)


MOCK_REGISTRY = r"""#!/usr/bin/env python3
import hashlib
import json
import os
import sys
from pathlib import Path

exe, *args = sys.argv
sha, case = os.environ["GITHUB_SHA"], os.environ["CASE"]
tool = Path(exe).name
if tool == "git" or tool == "gh" and "commits" in args[1]:
    print(sha)
elif tool == "gh":
    if "git/ref/tags/" in args[1]:
        moved = case == "retag" and "push" in (Path(os.environ["TMPDIR"]) / "calls").read_text()
        print("commit", "2"*40 if moved else sha)
    elif "releases/latest" in args[1]:
        switched = case == "switch" and (Path(os.environ["TMPDIR"]) / "calls").read_text().count("create") >= 7
        print("v1.2.4" if case == "stale" or switched else "v1.2.3")
    else:
        print(json.dumps(dict(tag_name="v1.2.3", draft=False, prerelease=False)))
else:
    assert tool == "docker"
    def copied(ref):
        return Path(os.environ["TMPDIR"]) / (case + "-" + ref.split("/")[-1])
    if args[0] in ("login", "tag") or args[:2] == ["image", "load"]:
        sys.exit(0)
    if args[:3] == ["buildx", "imagetools", "create"] or args[0] == "push":
        if args[0] != "push":
            target = args[4]
            if target.endswith((":latest", ":1.2.3")):
                assert len(args) == 6 and args[5].endswith("@sha256:" + "f"*64), "必须复用顶层索引"
            copied(target).write_text("ok")
        with (Path(os.environ["TMPDIR"]) / "calls").open("a") as f:
            print("push" if args[0] == "push" else "create", file=f)
        if args[0] == "push":
            print("test: digest: sha256:" + ("a" if args[1].endswith("amd64") else "b") * 64 + " size: 100")
        sys.exit(0)
    local = args[:2] == ["image", "inspect"]
    ref = args[2] if local else args[3]
    role = ref.split("jianmanager-")[1].split(":")[0].split("@")[0]
    arch = "amd64" if ref.endswith("amd64") or ref.endswith("a"*64) else "arm64"
    label = {"org.opencontainers.image.source": "https://github.com/wcpe/JianManager",
             "org.opencontainers.image.version": "1.2.3", "org.opencontainers.image.revision": sha,
             "org.opencontainers.image.title": "jianmanager-" + role, "io.jianmanager.payload.sha256": "d"*64}
    entries = [dict(platform=dict(os="linux", architecture=a), digest="sha256:" + d * 64)
               for a, d in [("amd64", "a"), ("arm64", "b")]]
    if local:
        if len(args) == 3:
            print(json.dumps([dict(Os="linux", Architecture=arch, Config=dict(Labels=label))]))
        else:
            print("sha256:" + "c"*64 if args[-1] == "{{.Id}}" else "d"*64)
    elif args[-1] == "{{json .Image}}":
        if case == "conflict" and role == "jm":
            label["org.opencontainers.image.revision"] = "2"*40
        if case == "different_payload":
            label["io.jianmanager.payload.sha256"] = "e"*64
        print(json.dumps(dict(os="linux", architecture=arch, config=dict(Labels=label))))
    elif args[-1] == "--raw":
        if "@" in ref:
            config_digest = "sha256:" + hashlib.sha256(f"{role}-{arch}".encode()).hexdigest()
            if case == "different_config":
                config_digest = "sha256:" + "f" * 64
            print(json.dumps(dict(config=dict(digest=config_digest))))
        else:
            print(json.dumps(dict(manifests=entries)))
    elif args[-1] == "{{json .Manifest}}":
        # 预查返回缺失，在写入前才看到其他发布者已经创建的标签。
        late_version = case in ("late_version", "late_match") and ref.endswith("jianmanager-jm:1.2.3")
        late_arch = case in ("late_arch_conflict", "late_arch_match", "late_denied") and "jianmanager-control-plane:" in ref and not ref.endswith(":latest")
        if late_version or late_arch:
            if not copied(ref).exists():
                copied(ref).write_text("absent")
                sys.exit("manifest unknown")
            if late_version:
                top = "e" if case == "late_version" else "f"
                print(json.dumps(dict(digest="sha256:"+top*64, manifests=entries)))
            elif ref.endswith("-amd64") or ref.endswith("-arm64"):
                if case == "late_denied":
                    sys.exit("permission denied")
                if case == "late_arch_conflict" and ref.endswith("-amd64"):
                    print(json.dumps(dict(digest="sha256:"+"b"*64)))
                    sys.exit(0)
                print(json.dumps(dict(digest=entries[int(arch=="arm64")]["digest"])))
            else:
                print(json.dumps(dict(digest="sha256:"+"f"*64, manifests=entries)))
            sys.exit(0)
        if copied(ref).exists():
            index = "e" if case=="bad_copy" else "f"
            print(json.dumps(dict(digest="sha256:"+index*64, manifests=entries)))
            sys.exit(0)
        if case=="split" and ref.endswith(":1.2.3") or case in ("stale_index","bad_copy") and ref.endswith(":latest"):
            print(json.dumps(dict(digest="sha256:"+"e"*64, manifests=entries)))
            sys.exit(0)
        if case == "inaccessible":
            sys.exit("permission denied")
        if case == "buildx_new" or case == "buildx_partial" and ref.endswith(":1.2.3"):
            sys.exit("ERROR: " + ref + ": not found")
        if case == "wrong_ref":
            sys.exit("ERROR: " + ref + "-other: not found")
        if case == "ambiguous":
            sys.exit("ERROR: failed to authorize\nERROR: " + ref + ": not found")
        if case in ("new", "switch", "retag") or case == "partial" and ref.endswith(":1.2.3"):
            sys.exit("manifest unknown")
        if case == "blob_404" and ref.endswith(":1.2.3"):
            sys.exit("config blob sha256:missing: 404 Not Found")
        if ref.endswith("-amd64") or ref.endswith("-arm64"):
            print(json.dumps(dict(digest=entries[int(arch=="arm64")]["digest"])))
        else:
            print(json.dumps(dict(digest="sha256:"+"f"*64, manifests=entries)))
    else:
        sys.exit(91)
"""
