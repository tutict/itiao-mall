# 数字资源模块

本模块扩展现有商城，处理商户上传、文件隔离、病毒扫描、平台审核和授权下载。商品、SKU、订单与支付继续使用商城核心；一个数字资源绑定一个 `DIGITAL` 商品、一个 SKU 和一个下载包。数字资源单独下单，数量固定为 1，不进实物购物车，不扣实物库存。

## 生命周期

```text
DRAFT → SCANNING → READY_FOR_REVIEW → PENDING_REVIEW → PUBLISHED → OFF_SALE
          │                │                  └────────→ REJECTED → SCANNING
          └→ SCAN_FAILED ──┴──────────────────────────────────→ SCANNING
```

上传前产生随机对象键；multipart body 按配置上限流式读入私有存储，同时计算 SHA-256。服务不解压或执行文件。PostgreSQL 持久化扫描任务，worker 使用 ClamAV `INSTREAM` 扫描；文件大小/hash 不符、发现恶意内容或扫描器不可用时不会进入审核状态。扫描通过后，商户显式提交审核，管理员用版本号 CAS 发布或驳回。下架会阻止新票据签发和文件下载，但保留资源与下载权益审计。

## 交易与下载

- 免费资源通过唯一 `(resource_id, user_id)` 权益行幂等领取。
- 付费资源在支付回调确认订单后、与订单改为 `PAID` 的同一个数据库事务内授予下载权益。
- 一次性下载票据仅以 SHA-256 哈希存库，有效期 2 分钟；兑换时原子消费，并再次检查权益未撤销、资源仍发布。
- 文件通过同源静态 GET `/api/v1/resources/download` 以 `X-Download-Ticket` header 传票据，不把秘密放进 URL、Referer 或访问路径日志。响应强制 `application/octet-stream`、`Content-Disposition: attachment`、`nosniff`、`private, no-store`。
- 订单进入 `REFUNDED` 时数据库触发器在同一提交中撤销关联权益；成功下载、已签发票据及可识别票据的拒绝记录保留。同一已签发票据最多产生一条拒绝记录；格式错误、随机未知票据不逐请求持久化。

## 配置与运行

| 环境变量 | 默认值 | 用途 |
| --- | --- | --- |
| `RESOURCE_STORAGE_ROOT` | `.tmp/resources` | 私有文件根目录，必须在 Web 静态根目录之外 |
| `RESOURCE_STORAGE_MAX_BYTES` | `10737418240` | 本地存储的总字节配额；达到后新上传失败，启动时也会校验已有文件占用 |
| `RESOURCE_MAX_FILE_BYTES` | `104857600` | 单个下载包的字节上限 |
| `RESOURCE_TRANSFER_TIMEOUT` | `10m` | 大文件上传/下载的 server deadline |
| `EXPO_PUBLIC_RESOURCE_TRANSFER_TIMEOUT_MS` | `600000` | Web XHR 上传超时毫秒数；客户端构建时与 server deadline 对齐 |
| `CLAMD_ADDR` | `127.0.0.1:3310` | ClamAV `clamd` TCP 地址 |

本地开发 Compose 启动 ClamAV 1.5 容器，数据库卷保存病毒特征库；host 端口只绑定 loopback。`deploy/clamd.conf` 将 clamd 的 INSTREAM 与单文件扫描上限设为 100 MiB，并在扫描超出配额时 fail-closed。调整上传上限时要同步审视 ClamAV 扫描额度、RESOURCE_STORAGE_MAX_BYTES 磁盘配额和备份容量。

单机本地存储只支持单 API 实例。多实例部署前必须增加 S3 兼容 `Storage` 实现并切换私有对象存储；不能把共享公共目录当成下载权限层。

## 单机监控与备份恢复

扫描 worker 每 30 秒写一条 `resource.ops.snapshot` 结构化日志，字段包括扫描队列的 `scan_pending`、`scan_processing`、`scan_done`、`scan_failed`、`scan_failed_recent`，以及本地存储的 `storage_used_bytes`、`storage_reserved_bytes`、`storage_quota_bytes`。扫描错误以 `resource.scan` 事件记录；下载请求的拒绝由 `http.request` 中固定下载路径和 HTTP 状态码统计。`/readyz` 会报告 `checks.resources` 的 `ok` 或 `degraded`，但扫描器故障不会令核心商城 API 变为不可就绪。日志平台至少设置以下告警：

- `scan_failed_recent > 0` 时检查 clamd、任务错误与对象文件完整性；`scan_failed` 是待人工处理/重传的累计任务数。
- `scan_pending > 0` 连续 5 分钟时检查 worker、数据库和扫描器；`scan_processing` 长时间不变时检查租约超时和扫描耗时。
- `storage_used_bytes + storage_reserved_bytes` 达到 `storage_quota_bytes` 的 80% 时扩容或清理，并在达到配额前处理。
- 下载路由的 404/403 比率异常升高时检查票据重放、用户权益、资源状态与流量来源。无效或未知票据不逐请求写入数据库审计表，避免匿名探测造成无界数据库增长。

全局 `/readyz` 仍表示 API 核心依赖状态；ClamAV 暂时不可用应让资源进入失败/重试并告警，不能因此把整个商城从服务发现中摘除。

备份必须在**同一维护窗口**内覆盖 PostgreSQL 与 `RESOURCE_STORAGE_ROOT`。先停止 API 和扫描 worker 的写入，再执行以下 Bash 流程（备份目录位于资源存储根目录之外，并由部署方加密保管）：

```bash
set -euo pipefail
: "${DATABASE_URL:?DATABASE_URL must point to the source database}"
: "${RESOURCE_STORAGE_ROOT:?RESOURCE_STORAGE_ROOT must point to the private resource directory}"
backup_dir="${BACKUP_DIR:-${1:-}}"
: "${backup_dir:?usage: set BACKUP_DIR or pass a new backup directory}"
resource_dir=$(cd "$RESOURCE_STORAGE_ROOT" && pwd -P)
backup_parent=$(cd "$(dirname "$backup_dir")" && pwd -P)
backup_dir="$backup_parent/$(basename "$backup_dir")"
case "$backup_dir/" in
  "$resource_dir/"*) echo "backup directory must be outside resource storage" >&2; exit 1 ;;
esac
mkdir "$backup_dir"
pg_dump --format=custom --file="$backup_dir/itiao.dump" "$DATABASE_URL"
tar --create --file="$backup_dir/resources.tar" --directory="$resource_dir" .
(cd "$backup_dir" && sha256sum itiao.dump resources.tar > SHA256SUMS)
```

恢复演练必须使用**空的临时数据库和临时资源目录**，不得覆盖生产数据；`BACKUP_DIR` 指向上一步生成的归档：

```bash
set -euo pipefail
: "${BACKUP_DIR:?BACKUP_DIR must point to the complete backup}"
: "${RESTORE_DATABASE_URL:?RESTORE_DATABASE_URL must point to an empty test database}"
: "${RESTORE_STORAGE_ROOT:?RESTORE_STORAGE_ROOT must be a new private directory}"
(cd "$BACKUP_DIR" && sha256sum --check SHA256SUMS)
tables=$(psql -XAt -v ON_ERROR_STOP=1 "$RESTORE_DATABASE_URL" \
  -c "SELECT count(*) FROM pg_tables WHERE schemaname = 'public'")
[[ "$tables" == 0 ]] || { echo "restore database is not empty" >&2; exit 1; }
mkdir "$RESTORE_STORAGE_ROOT"
pg_restore --exit-on-error --single-transaction --no-owner \
  --dbname="$RESTORE_DATABASE_URL" "$BACKUP_DIR/itiao.dump"
tar --extract --file="$BACKUP_DIR/resources.tar" --directory="$RESTORE_STORAGE_ROOT"
manifest=$(mktemp)
objects=$(mktemp)
trap 'rm -f -- "$manifest" "$objects"' EXIT
psql -XAt -F '|' -v ON_ERROR_STOP=1 "$RESTORE_DATABASE_URL" \
  -c "SELECT object_key, sha256, file_size_bytes FROM resources_items WHERE object_key IS NOT NULL" > "$manifest"
while IFS='|' read -r key expected expected_size; do
  [[ "$key" =~ ^[A-Za-z0-9_-]+$ ]] || { echo "invalid stored object key" >&2; exit 1; }
  file="$RESTORE_STORAGE_ROOT/$key"
  [[ -f "$file" ]] || { echo "missing resource object: $key" >&2; exit 1; }
  actual=$(sha256sum -- "$file" | cut -d' ' -f1)
  [[ "$actual" == "$expected" ]] || { echo "hash mismatch: $key" >&2; exit 1; }
  [[ "$(stat --format='%s' -- "$file")" == "$expected_size" ]] || { echo "size mismatch: $key" >&2; exit 1; }
done < "$manifest"
find "$RESTORE_STORAGE_ROOT" -maxdepth 1 -type f -printf '%f\n' | sort > "$objects"
orphans=$(comm -13 <(cut -d'|' -f1 "$manifest" | sort) "$objects")
[[ -z "$orphans" ]] || { printf 'unreferenced objects (review before removal):\n%s\n' "$orphans" >&2; exit 1; }
```

将 API 指向这组恢复目标后，逐项验证：公开目录与状态正常、扫描队列可读取、测试用户的已授权下载成功。记录备份时间和恢复耗时；恢复目标与源存储必须使用独立目录。每次文件上限或配额调整后重做一次恢复演练。

## 前端入口

- 用户：`/resources`、`/resource/:id`、`/resource-entitlements`（App + Web）。网页用浏览器下载 Blob；原生端选择保存目录，票据仍仅通过 header 发送。
- 商户：`/merchant/login` 与 `/merchant`（商户 App/Web 路由），包括入驻登录/申请、草稿、上传进度、扫描状态、提交审核和上下架。
- 管理员：`/admin/resources`，提供待审队列、扫描结果、版本冲突反馈、通过/驳回理由。

新模块默认 `DISABLED`。先在管理员模块管理页启用 `resources`，再进入资源审核页。生产收费前还需要可用的真实支付 provider；现有 mock 支付仅用于本地开发和验收。
