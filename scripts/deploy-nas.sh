#!/usr/bin/env bash
# 部署到 iStoreOS：本机构建 amd64 镜像 → 直接走 ssh 管道传到 NAS → 用原来的
# compose 配置重建容器 → 触发重扫并核对库里的记录。
#
#   bash scripts/deploy-nas.sh                 # 默认 root@10.10.10.252
#   NAS=root@192.168.1.9 bash scripts/deploy-nas.sh
#
# 只在这一步需要 NAS 的密码（整条流程共用一条连接，只问一次）。
# 想以后免密：ssh-copy-id root@10.10.10.252
set -euo pipefail

NAS="${NAS:-root@10.10.10.252}"
HOST="${NAS#*@}"
# 本地构建用的临时 tag，不会覆盖本机 arm64 的镜像
TAG="${TAG:-ps5-manager:local}"
# docker-compose.yml 里声明的镜像名与容器名
IMAGE="${IMAGE:-console-manager:latest}"
CONTAINER="${CONTAINER:-console-manager}"
PORT="${PORT:-8280}"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# 复用一条 SSH 连接：否则「传镜像」和「重建容器」会各问一次密码
CTL="$(mktemp -u "${TMPDIR:-/tmp}/ps5-deploy.XXXXXX")"
SSH=(ssh -o ControlMaster=auto -o "ControlPath=$CTL" -o ControlPersist=5m "$NAS")
trap 'ssh -o "ControlPath=$CTL" -O exit "$NAS" >/dev/null 2>&1 || true' EXIT

echo "→ 构建 linux/amd64 镜像 $TAG"
docker build --platform linux/amd64 -t "$TAG" "$root"

echo "→ 传到 $NAS 并载入（几 MB，很快）"
docker save "$TAG" | gzip | "${SSH[@]}" "gunzip | docker load && docker tag $TAG $IMAGE"

echo "→ 用原配置重建容器"
"${SSH[@]}" bash -s "$IMAGE" "$CONTAINER" <<'REMOTE'
set -e
IMAGE="$1"
CONTAINER="$2"
dir=$(docker inspect "$CONTAINER" --format '{{index .Config.Labels "com.docker.compose.project.working_dir"}}' 2>/dev/null || true)
if [ -z "$dir" ] || [ ! -f "$dir/docker-compose.yml" ]; then
  echo "找不到 compose 项目目录，容器 $CONTAINER 可能不是 compose 起的：" >&2
  docker inspect "$CONTAINER" --format '{{.Config.Image}} {{.HostConfig.NetworkMode}}' >&2 || true
  exit 1
fi
cd "$dir"
if docker compose version >/dev/null 2>&1; then
  docker compose up -d --force-recreate "$CONTAINER"
elif command -v docker-compose >/dev/null 2>&1; then
  docker-compose up -d --force-recreate "$CONTAINER"
else
  echo "NAS 上既没有 docker compose 插件也没有 docker-compose" >&2
  exit 1
fi
docker inspect "$CONTAINER" --format '  镜像 {{.Image}} 启动于 {{.State.StartedAt}}'
REMOTE

echo "→ 等接口起来"
for _ in $(seq 1 30); do
  if curl -sf -o /dev/null --max-time 2 "http://$HOST:$PORT/api/v1/games"; then break; fi
  sleep 1
done

echo "→ 触发一次重扫（异步），确认旧记录不会被扫回来"
curl -s --max-time 10 -X POST "http://$HOST:$PORT/api/v1/scan" >/dev/null || true

# 有隐藏文件记录时返回非零，方便直接当判断条件
read_hidden() {
  curl -s --max-time 10 "http://$HOST:$PORT/api/v1/games" | python3 -c '
import json, sys
payload = json.load(sys.stdin)
games = payload.get("data") or payload
hidden = [g for g in games if "/._" in (g.get("file_path") or "")]
print(f"  游戏数 {len(games)}，隐藏文件记录 {len(hidden)}")
for g in hidden:
    print("  !", g.get("id"), g.get("file_path"))
sys.exit(0 if not hidden else 1)
'
}

echo "→ 核对：库里不该有 ._ 记录"
status=1
for attempt in $(seq 1 18); do
  sleep 5
  if report=$(read_hidden); then
    echo "$report"
    status=0
    break
  fi
  if [ "$attempt" = 1 ]; then
    echo "$report"
  fi
done

if [ "$status" -ne 0 ]; then
  echo "仍有 ._ 记录，扫描器没生效。" >&2
  exit 1
fi
echo "完成。"
