#!/usr/bin/env bash
# 仅在新的内部网络中检查本次镜像。面板使用容器内临时数据，不绑定宿主端口。
set -euo pipefail
arch=${1:?需要架构}
version=${2:?需要版本}
commit=${3:?需要提交}
[[ $arch == amd64 || $arch == arm64 ]]
[[ $commit =~ ^[0-9a-f]{40}$ ]]
suffix="$commit-$arch"
for role in jm worker control-plane; do
    actual=$(docker run --rm --pull=never --network none "jianmanager-$role:$suffix" --version)
    test "$actual" = "$version"
    echo "已核对 $role $version（linux/$arch）"
done
worker="jianmanager-worker:$suffix"
docker run --rm --pull=never --network none --entrypoint java "$worker" -version
docker run --rm --pull=never --network none --entrypoint /app/mcbot "$worker" --version --json |
    jq -e --arg arch "$arch" '.goos == "linux" and .goarch == $arch and .build == "release" and (.ipc.workerTransports | index("grpc") != null)' >/dev/null

net= cp= node= guard=
cleanup() {
    # 只回收本次 docker 命令成功返回的完整 ID。
    local status=$?
    trap - EXIT
    for container in "$node" "$cp" "$guard"; do
        if [[ -n "$container" ]]; then docker rm -fv "$container" >/dev/null || status=1; fi
    done
    if [[ -n "$net" ]]; then docker network rm "$net" >/dev/null || status=1; fi
    exit "$status"
}
trap cleanup EXIT
guard=$(docker run -d --pull=never --network none "jianmanager-control-plane:$suffix")
for _ in {1..15}; do
    if [[ $(docker inspect --format '{{.State.Status}}' "$guard") == exited ]]; then break; fi
    sleep 1
done
test "$(docker inspect --format '{{.State.Status}}' "$guard")" = exited
test "$(docker inspect --format '{{.State.ExitCode}}' "$guard")" != 0
docker logs "$guard" 2>&1 | grep -F 'JWT' >/dev/null
echo '缺少生产会话密钥时面板拒绝启动'
net=$(docker network create --internal "jm-check-$(openssl rand -hex 12)")
export JIANMANAGER_JWT_SECRET
JIANMANAGER_JWT_SECRET=$(openssl rand -hex 32)
cp=$(docker run -d --pull=never --network "$net" --network-alias control-plane \
    -e JIANMANAGER_JWT_SECRET -e JIANMANAGER_DATABASE_DSN=/app/data/jianmanager.db \
    "jianmanager-control-plane:$suffix")
unset JIANMANAGER_JWT_SECRET

# 使用镜像内的回环地址提交临时数据，不在主机的 docker 命令行、日志或构建上下文中传递令牌。
api() {
    docker exec -i "$cp" sh -ec '
        base=http://127.0.0.1:8080/api/v1
        IFS= read -r auth
        IFS= read -r body
        if [ -n "$auth" ]; then set -- "$1" --header "Authorization: Bearer $auth"; fi
        path=$1
        shift
        if [ -n "$body" ]; then set -- "$@" --header "Content-Type: application/json" --post-data "$body"; fi
        wget -q -O - "$@" "$base/$path"
    ' sh "$1" < <(printf '%s\n%s\n' "${access:-}" "${2:-}")
}
access=
for _ in {1..45}; do
    if api setup/status 2>/dev/null | jq -e '.setupRequired == true' >/dev/null; then break; fi
    sleep 1
done
api setup/status | jq -e '.setupRequired == true' >/dev/null
docker exec "$cp" test -s /app/data/etc/ws-token-secret.key
docker exec "$cp" wget -q -O - http://127.0.0.1:8080/ | grep -F '/assets/' >/dev/null
echo '面板已加载内嵌前端，首次初始化状态正常'
access=$(api setup "$(jq -cn --arg value "$(openssl rand -hex 24)Aa!" '{username:"imageadmin",password:$value}')" |
    jq -er '.accessToken | strings | select(length > 0)')
export JIANMANAGER_ENROLL_TOKEN
JIANMANAGER_ENROLL_TOKEN=$(api nodes/enroll-token '{"nodeName":"main","ttlMinutes":5}' |
    jq -er '.token | strings | select(length > 0)')
node=$(docker run -d --pull=never --network "$net" \
    -e JIANMANAGER_ENROLL_TOKEN -e JIANMANAGER_NODE_NAME=main \
    -e JIANMANAGER_CONTROL_PLANE_GRPC=control-plane:9100 -e JIANMANAGER_DATA_DIR=/app/data "$worker")
unset JIANMANAGER_ENROLL_TOKEN
for _ in {1..75}; do
    if api nodes | jq -e 'length == 1 and .[0].name == "main" and .[0].status == 1' >/dev/null; then
        docker exec "$node" test -s /app/data/etc/node-identity.json
        echo '节点已注册、身份已保存且面板报告在线'
        exit 0
    fi
    sleep 1
done
echo '等待节点上线超时' >&2
exit 1
