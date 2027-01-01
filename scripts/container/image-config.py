"""核对 Docker save 归档内的配置字节，兼容传统存储和 containerd。"""
import hashlib
import json
from pathlib import PurePosixPath
import sys
import tarfile


def config_digests(path, revision, arch):
    with tarfile.open(path, "r:") as archive:
        def read(name):
            member = archive.getmember(name)
            if not member.isfile() or member.size > 4 * 1024 * 1024:
                raise ValueError("镜像配置条目类型或大小无效")
            with archive.extractfile(member) as stream:
                return stream.read()

        manifest = json.loads(read("manifest.json"))
        result = {}
        for role in ("control-plane", "worker", "jm"):
            tag = f"jianmanager-{role}:{revision}-{arch}"
            matches = [entry["Config"] for entry in manifest if tag in (entry.get("RepoTags") or [])]
            if len(matches) != 1:
                raise ValueError(f"{tag} 缺少唯一的配置文件")
            name = matches[0]
            if PurePosixPath(name).is_absolute() or ".." in PurePosixPath(name).parts:
                raise ValueError("配置路径无效")
            sha = hashlib.sha256(read(name)).hexdigest()
            if name not in (sha + ".json", "blobs/sha256/" + sha):
                raise ValueError(f"{tag} 配置文件名与内容摘要不一致")
            result[role] = "sha256:" + sha
        return result


if __name__ == "__main__":
    print(json.dumps(config_digests(*sys.argv[1:])))
