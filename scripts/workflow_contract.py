"""按配置结构校验 CI、发布矩阵与锁文件。单测只传入内存对象。"""

import csv
import json
import shlex
import subprocess
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent


def require(condition, description):
    if not condition:
        raise ValueError(description)


def action(job, name):
    items = [s.get("with", {}) for s in job["steps"] if s.get("uses") == name]
    require(len(items) == 1, f"预期唯一的 {name} 步骤")
    return items[0]


def command(job, expected):
    """按独立执行的参数序列比对，注释、输出文案或相邻任务不能冒充命令。"""
    argv = shlex.split(expected)
    for step in job["steps"]:
        for line in step.get("run", "").splitlines():
            if shlex.split(line, comments=True) == argv:
                return step
    raise ValueError(f"缺少命令 {expected}")


def check_triggers(ci, release, qodana):
    for workflow in (ci, qodana):
        require("pull_request" in workflow, "缺少 PR 触发器")
        require(workflow["push"] == {"branches": ["master"], "tags": ["v*"]}, "主干或版本触发条件变更")
    require(release.get("push") == {"tags": ["v*"]}, "自动发布限于版本 tag")
    require(set(release) == {"push", "workflow_dispatch"}, "发布只支持版本 tag 或手动触发")


def check_go(job):
    require(action(job, "actions/checkout@v7").get("submodules") == "false", "不检出子模块")
    setup = action(job, "actions/setup-go@v7")
    require(setup.get("go-version") == "1.26.2" and setup.get("cache") == "true", "Go 版本或缓存不符")


def check_windows(job, *, router):
    check_go(job)
    require(job["runs-on"] == "windows-latest", "Windows 必须使用原生 runner")
    if router:
        step = command(job, "bash scripts/go-test.sh router")
        timeout, minimum = "ROUTER_TIMEOUT", 30
    else:
        strategy = job["strategy"]
        require(strategy["fail-fast"] == "false", "Windows 所有分片都应完成")
        require(sorted(strategy["matrix"]["shard"]) == ["0", "1", "2", "3"], "需要四个分片")
        step = command(job, "bash scripts/go-test.sh shard ${{ matrix.shard }} 4")
        timeout, minimum = "CORE_TIMEOUT", 20
    env = {**job.get("env", {}), **step.get("env", {})}
    require(env.get("CGO_ENABLED") == "0", "Windows 测试必须与发行物一样关闭 cgo")
    value = env.get(timeout, "")
    require(value.endswith("m") and int(value[:-1]) >= minimum, f"{timeout} 不足 {minimum} 分钟")


def check_cfr(job):
    require(action(job, "actions/setup-java@v6")["java-version"] == "21", "反编译验收需要 JDK 21")
    prepare = command(job, "make embed-cfr")
    verify = command(job, "make test-real-cfr")
    require(job["steps"].index(prepare) < job["steps"].index(verify), "先准备 CFR 再执行反编译验收")
    for step in (prepare, verify):
        require(step.get("continue-on-error", "false") == "false" and "if" not in step,
                "反编译准备和验收必须执行，失败必须阻断")


def check_release_jdk(job, java_version):
    """内嵌反编译器后，执行全量 Go 测试的独立任务需要 javac。"""
    setup = "actions/setup-java@v6"
    options = action(job, setup)
    require(java_version == "21" and options.get("java-version") == "${{ env.JAVA_VERSION }}",
            "发布测试需要与构建一致的 Java 21")
    require(options.get("java-package", "jdk") == "jdk", "发布测试需要完整 JDK")
    java = next(step for step in job["steps"] if step.get("uses") == setup)
    verify = command(job, "go test ./...")
    require(job["steps"].index(java) < job["steps"].index(verify), "先安装 JDK 再测试")
    for step in (java, verify):
        require(step.get("continue-on-error", "false") == "false" and "if" not in step,
                "JDK 安装和发布测试不能跳过或忽略错误")


def check_requirement_ids(lines):
    """只校验需求登记表的首列，退役索引与正文引用不参与判重。"""
    seen = {}
    registry = False
    main_table = False
    has_main_rows = False
    for line, row in enumerate(csv.reader(lines, delimiter="|", quoting=csv.QUOTE_NONE), 1):
        if len(row) < 3 or row[0].strip():
            continue
        key = row[1].strip()
        if key == "编号":
            registry = row[2].strip() == "需求"
            main_table = registry and len(row) >= 4 and row[3].strip() == "优先级"
            continue
        if not registry:
            continue
        prefix, _, number = key.partition("-")
        if prefix != "FR" or not number.isdecimal():
            continue
        has_main_rows |= main_table
        previous = seen.setdefault(int(number), line)
        require(previous == line, f"需求编号 {key} 重复，见第 {previous} 与 {line} 行")
    require(has_main_rows, "需求登记主表为空或无法解析")


def check_jobs(ci, qodana, config):
    quality = ci["go-quality"]
    check_go(quality)
    command(quality, "go build ./...")
    command(quality, "go vet ./...")
    command(quality, "go test ./internal/controlplane/router -run "
            "LogFederation|WriteFederationError|FederationPermissionScopeDigest -count=1")
    check_cfr(quality)
    check_windows(ci["go-test-windows"], router=False)
    check_windows(ci["go-test-windows-router"], router=True)
    java = ci["java-quality"]
    matrix = java["strategy"]
    require(matrix["fail-fast"] == "false", "Java 各模块必须独立构建")
    builds = {(item["module"], item["task"]) for item in matrix["matrix"]["include"]}
    require(builds == {(m, f":{m}:build") for m in ("updater-core", "wedge")}, "Java 构建矩阵不符")
    require(action(java, "actions/setup-java@v6")["java-version"] == "21", "Java 使用 JDK 21")
    gradle = command(java, "./gradlew --no-daemon --stacktrace ${{ matrix.task }}")
    require(gradle.get("working-directory") == "client-updater", "Java 构建目录错误")
    key = "qodana-client-updater"
    require(key not in ci, "Qodana 仅作为独立的信息性检查")
    job = qodana[key]
    checkout = action(job, "actions/checkout@v7")
    require(checkout["fetch-depth"] == "0" and "ref" not in checkout, "Qodana 使用事件版本和完整历史")
    options = action(job, "JetBrains/qodana-action@v2026.3")
    args = shlex.split(options["args"])
    for flag, expected in [("--only-directory", "client-updater"), ("--config", "qodana-client-updater.yaml")]:
        require(args[args.index(flag) + 1] == expected, f"Qodana {flag} 错误")
    for setting, expected in [("upload-result", "true"), ("pr-mode", "false"), ("use-caches", "false")]:
        require(options[setting] == expected, f"Qodana {setting} 错误")
    require(config["linter"] == "jetbrains/qodana-jvm-community:2026.3" and config["projectJDK"] == "21",
            "Qodana JVM 版本不符")


def check_targets(build, shipped, images):
    full = [(row["os"], row["arch"]) for row in build["strategy"]["matrix"]["include"]]
    expected = [(os, arch, "./apps/" + app) for os, arch in full for app in ("control-plane", "worker")]
    for app in ("jm", "jmctl"):
        key = app.upper() + "_TARGETS"
        values = [s["env"][key] for s in build["steps"] if key in s.get("env", {})]
        require(len(values) == 1 and values[0].split(), f"缺少唯一的 {key}")
        # 镜像不能补位缺失的原生包。jm 覆盖所有平台，jmctl 跟随原生完整发行版。
        platforms = {(row["goos"], row["arch"]) for row in shipped} if app == "jm" else set(full)
        native = [tuple(target.split("/")) for target in values[0].split()]
        require(set(native) == platforms, f"{key} 与原生发行平台不符")
        expected.extend((os, arch, "./apps/" + app) for os, arch in native)
    require(len(expected) == len(set(expected)), "原生发行目标重复")
    arches = [row["arch"] for row in images["strategy"]["matrix"]["include"]]
    require(arches and len(arches) == len(set(arches)), "容器镜像架构缺失或重复")
    # 仅合并不同渠道交付的相同入口，许可清单本身仍须逐项唯一。
    containers = {("linux", arch, "./apps/" + app) for arch in arches for app in ("control-plane", "worker", "jm")}
    targets = sorted(set(expected) | containers)
    actual = [(row["goos"], row["arch"], pkg) for row in shipped for pkg in row["pkgs"]]
    require(targets == sorted(actual), f"许可清单发行目标不符，预期 {targets}，实际 {actual}")


def check_dependencies(package, workspace, lockfile):
    require("pnpm" not in package, "依赖覆盖必须集中在工作区配置")
    overrides = workspace.get("overrides")
    require(isinstance(overrides, dict) and overrides and overrides == lockfile.get("overrides"),
            "工作区与锁文件的 overrides 必须一致")


def check_cursor_sample(config):
    expected = {"enabled": "true", "retention_days": "7", "queue_size": "10000", "batch_size": "500"}
    require(config.get("business_cursor") == expected, "示例配置的位点账本字段和默认值应与服务一致")


def load(path):
    # 统一保留标量为字符串，避免 YAML 1.1 将 Actions 的 on 解析为布尔值。
    with (ROOT / path).open(encoding="utf-8") as stream:
        return yaml.load(stream, Loader=yaml.BaseLoader)


def main():
    ci, release, qodana = (load(f".github/workflows/{name}.yml") for name in ("ci", "release", "qodana"))
    check_triggers(ci["on"], release["on"], qodana["on"])
    check_jobs(ci["jobs"], qodana["jobs"], load("qodana-client-updater.yaml"))
    jobs = release["jobs"]
    check_release_jdk(jobs["go-test"], release["env"]["JAVA_VERSION"])
    with (ROOT / "docs/PRD.md").open(encoding="utf-8") as register:
        check_requirement_ids(register)
    require(action(jobs["metadata"], "actions/checkout@v7").get("fetch-depth") == "0", "元数据需完整历史")
    for job in jobs.values():
        for step in job.get("steps", []):
            if step.get("uses", "").partition("@")[0] == "actions/checkout":
                require(step.get("with", {}).get("submodules", "false") == "false", "发布不检出子模块")
    require("smoke" in jobs["release"]["needs"], "发布必须依赖 smoke")
    targets = subprocess.check_output([
        "node", "--input-type=module", "-e",
        "import {SHIPPED_TARGETS} from './scripts/gen-licenses.mjs'; console.log(JSON.stringify(SHIPPED_TARGETS))",
    ], cwd=ROOT, text=True)
    images = load(".github/workflows/container-images.yml")["jobs"]["build"]
    check_targets(jobs["build"], json.loads(targets), images)
    check_cursor_sample(load("configs/control-plane.yml"))
    check_dependencies(load("package.json"), load("pnpm-workspace.yaml"), load("pnpm-lock.yaml"))
    print("工作流、发行矩阵、需求编号和依赖覆盖校验通过")


if __name__ == "__main__":
    main()
