"""只用内存中的配置对象验证工作流规则，不依赖仓库文件。"""

import unittest

from workflow_contract import (
    check_cfr, check_cursor_sample, check_dependencies, check_release_jdk,
    check_requirement_ids, check_targets, check_triggers, check_windows, command,
)


class WorkflowContractTest(unittest.TestCase):
    def test_cursor_sample(self):
        config = {"enabled": "true", "retention_days": "7", "queue_size": "10000", "batch_size": "500"}
        check_cursor_sample({"business_cursor": config})
        for invalid in ({}, {**config, "queue_size": "0"}, {**config, "enabled": "false"}):
            with self.subTest(invalid=invalid), self.assertRaises(ValueError):
                check_cursor_sample({"business_cursor": invalid})

    def test_real_decompiler(self):
        java = {"uses": "actions/setup-java@v6", "with": {"java-version": "21"}}
        prepare = {"run": "make embed-cfr"}
        verify = {"run": "make test-real-cfr"}
        check_cfr({"steps": [java, prepare, verify]})
        for steps in ([java, verify], [java, verify, prepare], [java, prepare],
                      [java, prepare, {**verify, "if": "false"}],
                      [java, {**prepare, "continue-on-error": "true"}, verify]):
            with self.subTest(steps=steps), self.assertRaises(ValueError):
                check_cfr({"steps": steps})

    def test_release_events(self):
        ci = {"push": {"branches": ["master"], "tags": ["v*"]}, "pull_request": {}}
        release = {"push": {"tags": ["v*"]}, "workflow_dispatch": {}}
        check_triggers(ci, release, ci)
        for extra in ({"pull_request": {}}, {"push": ci["push"]}, {"push": {"tags": ["*"]}}):
            with self.subTest(extra=extra), self.assertRaises(ValueError):
                check_triggers(ci, {**release, **extra}, ci)

    def test_release_go_job_needs_its_own_jdk(self):
        java = {"uses": "actions/setup-java@v6", "with": {
            "distribution": "temurin", "java-version": "${{ env.JAVA_VERSION }}",
        }}
        verify = {"run": "go build ./...\ngo vet ./...\ngo test ./..."}
        check_release_jdk({"steps": [java, verify]}, "21")
        for steps in ([verify], [verify, java], [java, java, verify],
                      [{**java, "if": "false"}, verify],
                      [{**java, "continue-on-error": "true"}, verify],
                      [java, {**verify, "if": "false"}],
                      [{**java, "with": {**java["with"], "java-package": "jre"}}, verify],
                      [{**java, "with": {**java["with"], "java-version": "8"}}, verify]):
            with self.subTest(steps=steps), self.assertRaises(ValueError):
                check_release_jdk({"steps": steps}, "21")
        with self.assertRaises(ValueError):
            check_release_jdk({"steps": [java, verify]}, "17")

    def test_requirement_ids_unique_across_tables(self):
        def entry(number):
            return f"| FR-{number:03d} | 虚构需求 | P1 | 开发中 |"

        rows = [
            "| 编号 | 退役原因 | 退役时点 |", entry(7), "",
            "| 编号 | 需求 | 优先级 | 状态 |", "|---|---|---|---|", entry(7), entry(8), "",
            "| 编号 | 需求 | 预计版本 |", entry(3),
        ]
        check_requirement_ids(rows)
        for invalid in ([], rows[-2:], [*rows, entry(7)], [*rows, "", entry(3).replace(" |", "  |")]):
            with self.subTest(lines=invalid), self.assertRaises(ValueError):
                check_requirement_ids(invalid)

    def test_commands(self):
        task = {"run": "echo hi\ngo   build  './...' # 编译"}
        self.assertIs(command({"steps": [task]}, "go build ./..."), task)
        for line in ("# go build ./...", "echo go build ./...", "go build ./apps/..."):
            with self.subTest(line=line), self.assertRaises(ValueError):
                command({"steps": [{"run": line}]}, "go build ./...")

    def test_windows_timeout(self):
        for router, key, limit, args in ((True, "ROUTER_TIMEOUT", 30, "router"),
                                         (False, "CORE_TIMEOUT", 20, "shard ${{ matrix.shard }} 4")):
            env = {"CGO_ENABLED": "0", key: f"{limit}m"}
            job = {
                "runs-on": "windows-latest",
                "strategy": {"fail-fast": "false", "matrix": {"shard": ["0", "1", "2", "3"]}},
                "steps": [
                    {"uses": "actions/checkout@v7", "with": {"submodules": "false"}},
                    {"uses": "actions/setup-go@v7", "with": {"go-version": "1.26.2", "cache": "true"}},
                    {"run": "bash scripts/go-test.sh " + args, "env": env},
                ],
            }
            check_windows(job, router=router)
            for override in ({key: f"{limit-1}m"}, {key: ""}, {"CGO_ENABLED": "1"}):
                job["steps"][-1]["env"] = {**env, **override}
                with self.subTest(key=key, override=override), self.assertRaises(ValueError):
                    check_windows(job, router=router)

    def test_licenses(self):
        def image_build(*arches):
            return {"strategy": {"matrix": {"include": [{"arch": arch} for arch in arches]}}}

        build = {
            "strategy": {"matrix": {"include": [{"os": "linux", "arch": "amd64"}]}},
            "steps": [{"env": {"JM_TARGETS": "linux/amd64 darwin/arm64 linux/arm64"}},
                      {"env": {"JMCTL_TARGETS": "linux/amd64"}}],
        }
        images = image_build("amd64", "arm64")
        shipped = [{"goos": "darwin", "arch": "arm64", "pkgs": ["./apps/jm"]},
                   {"goos": "linux", "arch": "amd64", "pkgs": [
                       "./apps/control-plane", "./apps/worker", "./apps/jm", "./apps/jmctl",
                   ]},
                   {"goos": "linux", "arch": "arm64", "pkgs": [
                       "./apps/control-plane", "./apps/worker", "./apps/jm",
                   ]}]
        check_targets(build, shipped, images)
        for packages in (["./..."], ["./apps/control-plane"], [], shipped[1]["pkgs"] + ["./apps/testutil"]):
            with self.subTest(packages=packages), self.assertRaises(ValueError):
                check_targets(build, [shipped[0], {**shipped[1], "pkgs": packages}, shipped[2]], images)
        for packages in (["./apps/jm"], ["./apps/jm", "./apps/worker"], ["./apps/jm", "./apps/control-plane"],
                         shipped[1]["pkgs"], shipped[2]["pkgs"] + ["./apps/jm"]):
            with self.subTest(arm64=packages), self.assertRaises(ValueError):
                check_targets(build, shipped[:2] + [{**shipped[2], "pkgs": packages}], images)
        with self.assertRaises(ValueError):
            check_targets(build, shipped[1:], images)
        for arches in (("amd64",), ("amd64", "amd64", "arm64")):
            with self.subTest(arches=arches), self.assertRaises(ValueError):
                check_targets(build, shipped, image_build(*arches))
        with self.assertRaises(ValueError):
            check_targets({**build, "strategy": {"matrix": {"include": []}}}, shipped, images)
        build["steps"][0]["env"]["JM_TARGETS"] = "linux/amd64 darwin/arm64 linux/arm64 linux/arm64"
        with self.assertRaises(ValueError):
            check_targets(build, shipped, images)
        build["steps"][0]["env"]["JM_TARGETS"] = "linux/amd64 darwin/arm64"
        with self.assertRaises(ValueError):
            check_targets(build, shipped, images)
        build["steps"][0]["env"]["JM_TARGETS"] = "linux/amd64 darwin/arm64 linux/arm64"
        build["steps"][1]["env"]["JMCTL_TARGETS"] = "linux/amd64 darwin/arm64"
        with self.assertRaises(ValueError):
            check_targets(build, shipped, images)

    def test_overrides(self):
        workspace = {"overrides": {"a>b": "3", "pkg": "2"}}
        check_dependencies({}, workspace, {"overrides": {"pkg": "2", "a>b": "3"}})
        for lockfile in ({}, {"overrides": {}}, {"overrides": {"a>b": "4", "pkg": "2"}}):
            with self.subTest(lockfile=lockfile), self.assertRaises(ValueError):
                check_dependencies({}, workspace, lockfile)
        with self.assertRaises(ValueError):
            check_dependencies({"pnpm": {}}, workspace, workspace)
