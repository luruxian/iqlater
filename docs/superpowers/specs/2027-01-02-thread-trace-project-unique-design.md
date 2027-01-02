# 会话标识按部门唯一

状态：已确认（2027-01-02）。采用方案 1，会话和轮次一起改。

## 目的

同一个客户端会话换用另一个部门的 Key 后，新部门的调用仍应归到会话和轮次下。

## 现状与原因

- `threads.thread_id` 和 `traces.trace_id` 全局唯一，但代码按"部门 + 标识"查找。
- 第二个部门用同一标识时：查不到 → 新建撞唯一索引 → 按本部门再查仍查不到 → 中间件只记警告并放行。
- 结果是调用成功、费用照记，但没有会话或轮次归属。已用临时测试在 PostgreSQL 上复现。

| 标识 | 来源 | 是否已含部门 |
|---|---|---|
| 会话 `thread_id` | Claude Code、Codex 的原始会话 ID | 否，会冲突 |
| 会话 `thread_id` | 按开场内容推导的 `gn-` | 是 |
| 轮次 `trace_id` | 推导的 `cc-`、`cx-`、`oc-`、`gn-` | 是 |
| 轮次 `trace_id` | Codex 的 `turn_id`、请求头显式传入 | 否，会冲突 |

## 目标与非目标

目标

- 两个部门可以各有一条标识相同的会话和轮次，数据互不可见。
- 同一部门内标识仍然唯一，并发创建不产生重复。

非目标

- 不合并不同部门的同名会话。
- 不补历史数据：当时没有保存归属关系，无法可靠还原。

## 方案

1. **改为"部门 + 标识"联合唯一（推荐）**：与现有查询条件一致，标识保持客户端原值，业务代码不用改。需要改索引。
2. **把部门混入标识**：不改表，但新旧标识格式不同，升级时进行中的会话会断成两段，也不便用客户端会话 ID 排查。

## 数据库设计

不增删表和列，只换唯一索引：

| 表 | 删除 | 新增（唯一） |
|---|---|---|
| `threads` | `threads_by_thread_id`、`threads_thread_id_key` | `threads_by_project_id_thread_id (project_id, thread_id)` |
| `traces` | `traces_by_trace_id`、`traces_trace_id_key` | `traces_by_project_id_trace_id (project_id, trace_id)` |

- 每张表现在有两个等价的唯一索引：一个来自 `Indexes()`，一个来自字段上的 `.Unique()`。两处都要改，只改一处冲突仍在。
- 现有数据全局唯一，必然满足新约束，不需要清理数据。
- 新索引以 `project_id` 开头，能覆盖现有的单列 `project_id` 索引。本次先保留单列索引，避免扩大范围。
- 现有查询都带 `project_id`，能使用新索引。

## 代码改动

- `internal/ent/schema/thread.go`、`trace.go`：去掉字段的 `.Unique()`，替换索引，注释改为"部门内唯一"。
- 运行 `make generate`，再运行 `make migrate-diff name=thread_trace_project_unique`，迁移文件同一提交带上。
- 人工检查迁移 SQL：应只有 4 条 `DROP INDEX` 和 2 条 `CREATE UNIQUE INDEX`，没有删表、删列。
- `GetOrCreateThread`、`GetOrCreateTraceWithKind` 和标识缓存已按部门区分，不用改。

## 上线与回退

- 建索引期间会短暂阻塞这两张表的写入。上线前先查生产库行数；数据量大时改用 `CREATE INDEX CONCURRENTLY`，并单独处理迁移事务。
- 旧版本代码可以在新索引上运行，因此可以只回退程序。
- 一旦出现跨部门同名标识，就不能直接恢复旧的全局唯一索引，需要先处理重复数据。

## 测试

- 两个部门用同一会话标识，各得到一条会话；轮次同理。
- 同一部门并发创建同一标识，只产生一条。
- 一个部门看不到另一个部门的同名会话。
- 经中间件用两个部门的 Key 发送同一 Claude Code 会话，两次请求都有会话和轮次归属。
- 从现有迁移升级到新迁移，已有数据保留；`make migrate-check` 通过。

## 已确认

1. 采用方案 1。
2. 会话和轮次一起改。只改会话时，Codex 的 `turn_id` 和显式传入的轮次标识仍会冲突。
