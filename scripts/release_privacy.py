"""复核发行区间内已确认的历史夹具，不改变工作树、暂存区或后续提交的扫描规则。"""

import argparse
import json
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
LEVELS = ("critical", "major", "minor")

# 只保存原始提交和脱敏指纹。同一文件再出现相同内容也必须重新审核。
REVIEWED = {
    ("42c7577a502f869510b34f677d04fd888910ecac", "internal/controlplane/gitops/remote_write_test.go",
     25, "private-key-block", "1c868cddf51fa144"): "受管输入拒绝用例只含格式起始标记，无密钥材料",
    ("0a66737fda76bc3928b48c80ee56972823facb6d", "internal/controlplane/mcp/tools_redaction_test.go",
     101, "db-uri-password", "10678ce1d47c2520"): "配置读取脱敏用例的虚构连接串",
    ("0a66737fda76bc3928b48c80ee56972823facb6d", "internal/controlplane/mcp/tools_redaction_test.go",
     162, "db-uri-password", "10678ce1d47c2520"): "实例环境变量脱敏用例的虚构连接串",
}


def status(counts, threshold):
    if counts["critical"]:
        return 2
    return int(any(counts[level] for level in LEVELS[:LEVELS.index(threshold) + 1]))


def review(report, commits, scope):
    """提交短号只用于查表。完整提交、文件、行号、规则和指纹必须全部匹配。"""
    if not scope.startswith("range ") or report["scope"] != scope:
        raise ValueError("扫描区间不一致")
    counts = dict.fromkeys(LEVELS, 0)
    reviewed = []
    for item in report["findings"]:
        severity = item["severity"]
        counts[severity] += 1
        if severity != "critical":
            continue
        key = (commits.get(item["commit"]), item["path"], item["line"], item["rule"], item["fingerprint"])
        if key in REVIEWED:
            reviewed.append({"path": item["path"], "line": item["line"], "reason": REVIEWED[key]})
    if counts != report["counts"]:
        raise ValueError("隐私扫描明细与汇总不一致")
    counts["critical"] -= len(reviewed)
    return counts, reviewed


def git(*args):
    return subprocess.check_output(["git", *args], cwd=ROOT, text=True).strip()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--scanner", required=True, type=Path, help="本地 privacy-guard 的 scan.py")
    parser.add_argument("--since", required=True, help="上个正式版本的标签")
    parser.add_argument("--fail-on", choices=LEVELS, default="major")
    args = parser.parse_args()
    base = git("rev-parse", "--verify", "--end-of-options", args.since + "^{commit}")
    head = git("rev-parse", "--verify", "HEAD")
    git("merge-base", "--is-ancestor", base, head)
    span = f"{base}..{head}"
    commits = dict(line.split() for line in git("log", "--format=%h %H", span).splitlines())
    result = subprocess.run([
        sys.executable, str(args.scanner.resolve()), "--mode", "range", "--path", str(ROOT),
        "--since", base, "--until", head, "--format", "json", "--no-baseline", "--fail-on", args.fail_on,
    ], stdout=subprocess.PIPE)
    if result.returncode not in (0, 1, 2):
        raise ValueError("隐私扫描执行失败")
    report = json.loads(result.stdout)
    counts, reviewed = review(report, commits, "range " + span)
    if result.returncode != status(report["counts"], args.fail_on):
        raise ValueError("隐私扫描退出码与汇总不一致")
    print(json.dumps({"scope": report["scope"], "raw": report["counts"], "reviewed": reviewed,
                      "counts": counts, "fail_on": args.fail_on}, ensure_ascii=False, indent=2))
    return status(counts, args.fail_on)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, subprocess.CalledProcessError, ValueError, KeyError, TypeError) as error:
        print(f"无法完成发行隐私检查（{type(error).__name__}）", file=sys.stderr)
        sys.exit(3)
