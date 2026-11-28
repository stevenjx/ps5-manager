#!/usr/bin/env bash
# 量 NAS 上 CIFS 挂载的真实顺序读速度，判断瓶颈在「存储这一跳」还是「网络那一跳」。
#
#   bash scripts/probe-cifs.sh                 # 默认 root@10.10.10.252
#   COUNT=2048 bash scripts/probe-cifs.sh      # 每种块大小各读 2GB，更准但更慢
#   NAS=root@192.168.1.9 bash scripts/probe-cifs.sh
#
# 只读，不改任何挂载。
#
# 为什么要单独测这一段：PS5 装游戏时的链路是
#   QNAP 磁盘 → SMB → 路由器(cifs 客户端 + Go) → TCP → PS5
# 这条命令量的是前两段。如果这里就跑不到 100 MB/s，后面再怎么调网络都没用。
#
# 同时用 1MiB 和 32KiB 两种块大小各读一遍：Go 的 http.ServeContent 在 sendfile
# 不可用时会退回 32KiB 的拷贝缓冲，两者差距大就说明服务端的缓冲也得加大。
set -euo pipefail

NAS="${NAS:-root@10.10.10.252}"
# 每种块大小各读多少 MiB。1GB 在 66MB/s 下约 15 秒，两次共半分钟。
COUNT="${COUNT:-1024}"

CTL="$(mktemp -u "${TMPDIR:-/tmp}/probe-cifs.XXXXXX")"
SSH=(ssh -o ControlMaster=auto -o "ControlPath=$CTL" -o ControlPersist=5m "$NAS")
trap 'ssh -o "ControlPath=$CTL" -O exit "$NAS" >/dev/null 2>&1 || true' EXIT

"${SSH[@]}" bash -s "$COUNT" <<'REMOTE'
set -eu
COUNT="$1"

rule() { printf '%s\n' "────────────────────────────────────────────"; }

rule
printf '%s\n' "1) 当前挂载参数"
rule
LINE=$(grep -i " cifs " /proc/mounts | head -1 || true)
if [ -z "$LINE" ]; then
  printf '%s\n' "没有 cifs 挂载，退出"
  exit 1
fi
POINT=$(printf '%s\n' "$LINE" | cut -d' ' -f2)
for key in rsize wsize vers actimeo; do
  value=$(printf '%s\n' "$LINE" | tr ',' '\n' | sed -n "s/^$key=//p" | head -1)
  [ -n "$value" ] && printf '  %-8s %s\n' "$key" "$value"
done
if printf '%s\n' "$LINE" | tr ',' '\n' | grep -qx 'soft'; then
  printf '  %-8s %s\n' 'soft' '是（读失败直接报错）'
fi

# 优先在真正的游戏目录里找，跳过回收站——回收站里的文件常年没人读，测出来偏低。
SEARCH="$POINT"
for candidate in "$POINT/PS5GAMES" "$POINT/PS5"; do
  if [ -d "$candidate" ]; then SEARCH="$candidate"; break; fi
done

FILE=$(find "$SEARCH" -name "*.pkg" -not -path "*/@Recycle/*" -exec stat -c '%s %n' {} \; 2>/dev/null \
       | sort -n | tail -1 | cut -d' ' -f2- || true)
if [ -z "$FILE" ]; then
  printf '%s\n' "在 $SEARCH 下找不到 pkg，无法测速"
  exit 1
fi

SIZE=$(stat -c '%s' "$FILE")
SIZE_MB=$((SIZE / 1048576))
rule
printf '%s\n' "2) 顺序读 $COUNT MiB × 2"
rule
printf '  搜索目录: %s\n' "$SEARCH"
printf '  文件: %s\n' "$FILE"
printf '  大小: %s MiB\n' "$SIZE_MB"
if [ "$SIZE_MB" -lt "$((COUNT * 2))" ]; then
  printf '  注意: 文件比两次读取的总量还小，第二段读不满，结果不准\n'
fi
printf '  负载(前): %s\n' "$(cut -d' ' -f1-3 /proc/loadavg)"

# 两次读不同区域，避免第二次吃到第一次留下的页缓存。
OUT1=$(dd if="$FILE" of=/dev/null bs=1048576 count="$COUNT" 2>&1 | tail -1 || true)
printf '  1MiB 块 : %s\n' "$OUT1"
OUT2=$(dd if="$FILE" of=/dev/null bs=32768 skip="$((COUNT * 32))" count="$((COUNT * 32))" 2>&1 | tail -1 || true)
printf '  32KiB 块: %s\n' "$OUT2"
printf '  负载(后): %s\n' "$(cut -d' ' -f1-3 /proc/loadavg)"

rate() {
  # 从 "…, 52.1 MB/s" 里取出数字并换算成 MB/s
  printf '%s\n' "$1" | sed -n 's/.*, \([0-9.]*\) *\([kMG]*\)B\/s.*/\1 \2/p' | \
    awk '{ v=$1; u=$2; if (u=="G") v*=1000; else if (u=="k") v/=1000; printf "%.1f", v }'
}
R1=$(rate "$OUT1" || true)
R2=$(rate "$OUT2" || true)

rule
printf '%s\n' "3) 结论"
rule
if [ -z "$R1" ]; then
  printf '%s\n' "  没解析出速度，请把上面两行 dd 发出来"
  exit 0
fi

printf '  1MiB 块 : %s MB/s\n' "$R1"
printf '  32KiB 块: %s MB/s\n\n' "${R2:-?}"

if [ -n "$R2" ] && [ "$(awk -v a="$R1" -v b="$R2" 'BEGIN{print (b < a*0.85)?1:0}')" = "1" ]; then
  printf '%s\n' "  32KiB 块明显更慢 → 小缓冲是硬伤。"
  printf '%s\n' "  说明 sendfile 在 cifs 上没生效，Go 退回 32KiB 拷贝；代码里加大缓冲能补回来。"
  printf '\n'
fi

if [ "$(awk -v m="$R1" 'BEGIN{print (m>=90)?1:0}')" = "1" ]; then
  printf '%s\n' "  ≥ 90 MB/s：存储这一跳没问题，瓶颈在路由器→PS5。"
elif [ "$(awk -v m="$R1" 'BEGIN{print (m>=60)?1:0}')" = "1" ]; then
  printf '%s\n' "  60~90 MB/s：存储这一跳偏慢。先看 QNAP 的 SMB 签名是否开着、阵列是否在重建。"
else
  printf '%s\n' "  < 60 MB/s：瓶颈就在 SMB 这一跳，网络那边调了也没用。"
fi
REMOTE
