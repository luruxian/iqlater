#!/usr/bin/env bash
# 在本机执行：把当前 HEAD 发布到 iqlater 服务器。
#
#   deploy/iqlater/scripts/release.sh                 # 发布 HEAD（会先预览并要求确认）
#   deploy/iqlater/scripts/release.sh --yes           # 跳过确认
#   deploy/iqlater/scripts/release.sh --build-only    # 只上传、构建镜像并预览迁移，不切换
#   deploy/iqlater/scripts/release.sh --rollback <sha>  # 切回服务器上已有的旧镜像（不回滚数据库）
#
# 流程：git archive HEAD → 服务器 $IQLATER_DIR/.releases/<sha> → 构建 iqlater:<sha> 和 iqlater-migrate:<sha>
#   → 预览 compose 差异和待执行迁移 → 确认 → 备份 → 同步源码 → 改 .env 的 IQLATER_VERSION → compose up -d → 等待健康。
#
# 注意事项：
#   镜像在服务器本地构建，.env 中 IQLATER_IMAGE=iqlater，不要执行 docker compose pull。
#   同步源码只覆盖仓库跟踪的文件，不删除服务器独有文件（.env、docker-compose.override.yml、backups/ 等）。
#   迁移一旦执行，--rollback 只切换镜像；数据库要回到旧版本必须从发布前的备份恢复。
set -euo pipefail

HOST=${IQLATER_HOST:-iqlater-server}
DIR=${IQLATER_DIR:-/opt/iqlater}
KEEP_RELEASES=3
HEALTH_TIMEOUT=240

yes=false
build_only=false
rollback=""
while [ $# -gt 0 ]; do
  case "$1" in
    -y|--yes) yes=true ;;
    --build-only) build_only=true ;;
    --rollback) rollback=${2:?--rollback 需要提交号}; shift ;;
    -h|--help) sed -n '2,17p' "$0"; exit 0 ;;
    *) echo "未知参数: $1" >&2; exit 2 ;;
  esac
  shift
done

log() { printf '\n\033[1;34m==> %s\033[0m\n' "$*"; }

remote() { ssh -o BatchMode=yes -o ServerAliveInterval=15 -o ServerAliveCountMax=8 "$HOST" "$@"; }

confirm() {
  $yes && return 0
  local ans
  read -r -p "$1 [y/N] " ans
  [ "$ans" = y ] || [ "$ans" = Y ] || { echo "已取消"; exit 1; }
}

# 切换版本、启动并等待 axonhub 健康。参数：目标版本号
switch_remote() {
  remote bash -s -- "$DIR" "$1" "$HEALTH_TIMEOUT" <<'EOF'
set -euo pipefail
dir=$1 version=$2 timeout=$3
cd "$dir/deploy/iqlater"
sed -i "s/^IQLATER_VERSION=.*/IQLATER_VERSION=$version/" .env
grep -q "^IQLATER_VERSION=$version\$" .env
docker compose up -d --remove-orphans
cid=$(docker compose ps -q axonhub)
for _ in $(seq 1 $((timeout / 5))); do
  status=$(docker inspect -f '{{.State.Health.Status}}' "$cid" 2>/dev/null || echo missing)
  [ "$status" = healthy ] && break
  sleep 5
done
docker compose ps --format '{{.Service}}\t{{.Image}}\t{{.Status}}'
if [ "$status" != healthy ]; then
  echo "axonhub 在 ${timeout}s 内未就绪（${status}），最近日志：" >&2
  docker compose logs --tail 50 migrate axonhub >&2 || true
  exit 1
fi
echo "$version" > "$dir/DEPLOYED_COMMIT"
EOF
}

current=$(remote "cat '$DIR/DEPLOYED_COMMIT' 2>/dev/null || true")

if [ -n "$rollback" ]; then
  remote "docker image inspect iqlater:$rollback iqlater-migrate:$rollback >/dev/null" \
    || { echo "服务器上没有 iqlater:$rollback 或 iqlater-migrate:$rollback 镜像" >&2; exit 1; }
  log "回滚 $current → ${rollback}（只切换镜像，数据库不回滚）"
  confirm "确认回滚？"
  switch_remote "$rollback"
  log "已回滚到 $rollback"
  exit 0
fi

cd "$(git rev-parse --show-toplevel)"
if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
  echo "工作区有未提交的改动；发布内容取自 HEAD，请先提交或暂存。" >&2
  exit 1
fi
sha=$(git rev-parse --short=8 HEAD)
stage="$DIR/.releases/$sha"

log "发布 $current → $sha 到 $HOST"
git log --oneline -1 HEAD
if [ -n "$current" ] && git cat-file -e "$current^{commit}" 2>/dev/null; then
  echo "本次包含 $(git rev-list --count "$current..HEAD") 个提交"
  git diff --stat "$current" HEAD -- internal/ent/migrate/versioned/postgres/ deploy/iqlater/ | tail -n 20
fi

log "上传源码到 $stage"
git archive --format=tar HEAD \
  | remote "rm -rf '$stage' && mkdir -p '$stage' && tar -x -C '$stage' && echo '$sha' > '$stage/.commit'"

log "在服务器上构建镜像（首次或依赖变化时需要数分钟）"
remote bash -s -- "$stage" "$sha" <<'EOF'
set -euo pipefail
stage=$1 sha=$2
cd "$stage"
DOCKER_BUILDKIT=1 docker build -t "iqlater:$sha" .
DOCKER_BUILDKIT=1 docker build -f deploy/iqlater/migrate/Dockerfile -t "iqlater-migrate:$sha" .
EOF

log "预览：部署文件差异和待执行迁移"
remote bash -s -- "$DIR" "$stage" "$sha" <<'EOF'
set -uo pipefail
dir=$1 stage=$2 sha=$3
for f in docker-compose.yml Caddyfile migrate/atlas.hcl scripts/backup.sh; do
  diff -u "$dir/deploy/iqlater/$f" "$stage/deploy/iqlater/$f" || true
done
cd "$dir/deploy/iqlater"
IQLATER_VERSION=$sha docker compose run --rm --no-deps migrate migrate status --env deploy
IQLATER_VERSION=$sha docker compose run --rm --no-deps migrate migrate apply --env deploy --dry-run
EOF

if $build_only; then
  log "--build-only：镜像已就绪，未切换。正式发布再执行一次本脚本即可（会重新构建，命中缓存）。"
  exit 0
fi

confirm "确认把生产切换到 ${sha}？"

log "备份数据库和数据卷"
remote "sudo -n '$DIR/deploy/iqlater/scripts/backup.sh'"

log "同步源码到 ${DIR}（不删除服务器独有文件）"
remote "cp -a '$stage/.' '$DIR/' && rm -f '$DIR/.commit'"

log "切换并启动"
if ! switch_remote "$sha"; then
  echo >&2
  echo "发布失败。切回旧镜像：$0 --rollback $current" >&2
  echo "如果迁移已部分执行，需要先按 deploy/iqlater/scripts/backup.sh 中的说明从刚才的备份恢复数据库。" >&2
  exit 1
fi

log "清理旧的发布目录（保留最近 $KEEP_RELEASES 个）"
remote "cd '$DIR/.releases' && ls -1t | tail -n +$((KEEP_RELEASES + 1)) | xargs -r rm -rf --"

log "发布完成：$sha"
