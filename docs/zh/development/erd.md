# AxonHub 实体关系图（ERD）

## 文档目的

本文档用于简要说明 AxonHub 的数据域和核心实体关系，不维护字段清单、数据库类型、默认值或索引。相关实现细节以 `internal/ent/schema/` 下的 Ent schema 为准。

## 数据域概览

| 数据域 | 主要实体 | 职责 |
|---|---|---|
| 公司（租户） | Company | 租户边界、平台公司标识和停用状态 |
| 身份与访问控制 | User、Project、UserProject、Role、UserRole、APIKey | 成员关系、认证、所有权和作用域权限 |
| 提供商配置 | Model、Channel、ChannelModelPrice、ChannelModelPriceVersion | 可用模型、提供商连接和定价 |
| 请求生命周期 | Request、RequestExecution、UsageLog | 入站请求、提供商执行、用量和成本 |
| 请求正文存储 | RequestBodyChunk、RequestBodyChunkRef | 按项目去重的正文块及其引用顺序 |
| 可观测性 | Thread、Trace、ChannelProbe、ProviderQuotaStatus | 请求分组和提供商健康状态 |
| 存储与配置 | DataStorage、System、Prompt、PromptProtectionRule | 请求载荷存储、系统配置、提示词和提示词防护规则 |
| 插件 | Plugin、PluginStorage、PluginSchedule、PluginScheduleRun、PluginTableStorage、PluginTableOperation | 插件安装、KV 存储、定时任务和插件数据表 |
| 辅助访问能力 | OIDCIdentity、Invitation、APIKeyProfileTemplate、ChannelOverrideTemplate | 登录身份、邀请和可复用模板 |

## 公司归属

```mermaid
erDiagram
    Company ||--o{ User : employs
    Company ||--o{ Project : owns
    Company ||--o{ Role : defines
    Company ||--o{ Channel : owns
    Company ||--o{ Model : owns
    Company ||--o{ PromptProtectionRule : owns
    Company ||--o{ Invitation : issues
    Project o|--o{ Invitation : targets
```

## 核心实体关系

```mermaid
erDiagram
    User ||--o{ UserProject : joins
    Project ||--o{ UserProject : has_members
    User ||--o{ UserRole : receives
    Role ||--o{ UserRole : assigned_through
    Project o|--o{ Role : defines
    User ||--o{ OIDCIdentity : signs_in_with

    User o|--o{ APIKey : owns
    Project ||--o{ APIKey : contains
    Project ||--o{ Prompt : contains
    Project ||--o{ APIKeyProfileTemplate : contains
    User ||--o{ ChannelOverrideTemplate : owns

    Project ||--o{ Thread : contains
    Project ||--o{ Trace : contains
    Thread o|--o{ Trace : groups
    Trace o|--o{ Request : groups
    Project ||--o{ Request : owns
    APIKey o|--o{ Request : authenticates
    Channel o|--o{ Request : routes
    DataStorage o|--o{ Request : stores

    Request ||--o{ RequestExecution : attempts
    Request ||--o{ UsageLog : accounts
    Project ||--o{ UsageLog : accounts
    Channel ||--o{ RequestExecution : executes
    Channel o|--o{ UsageLog : attributes
    DataStorage o|--o{ RequestExecution : stores

    Request o|--o{ RequestBodyChunkRef : body
    RequestExecution o|--o{ RequestBodyChunkRef : body
    RequestBodyChunk ||--o{ RequestBodyChunkRef : referenced_by

    Channel ||--o{ ChannelModelPrice : prices
    ChannelModelPrice ||--o{ ChannelModelPriceVersion : versions
    Channel ||--o{ ChannelProbe : probes
    Channel o|--o| ProviderQuotaStatus : reports
```

## 插件实体

插件相关表之间没有 Ent edge，而是通过 ID 字段关联：

```mermaid
erDiagram
    Plugin ||--o{ PluginStorage : installation_id
    Plugin ||--o{ PluginSchedule : installation_id
    PluginSchedule ||--o{ PluginScheduleRun : schedule_id
    Plugin ||--o{ PluginTableStorage : plugin_id
    PluginTableStorage ||--o{ PluginTableOperation : storage_id
```

一个插件可以有多代表存储（例如升级或删除过程中），其中最多一代通过 `active_plugin_id` 标记为当前生效。

## 关系说明

- 每个用户、项目、角色、渠道、模型、提示词防护规则和邀请都属于一个公司。项目下的数据（成员、API Key、请求、Trace 等）通过所属项目归属公司；用户下的数据（OIDC 身份、渠道覆盖模板、用户角色）通过所属用户归属公司；渠道下的数据（价格、探测、配额状态）通过所属渠道归属公司。
- 恰好有一个公司是平台公司（`is_platform`）。System、DataStorage 和 Plugin 是平台级资源，只有平台公司的用户可以访问。
- 用户通过 `UserProject` 加入同一公司内的多个项目，并通过 `UserRole` 获得角色。
- 角色可以是公司级角色，也可以属于特定项目；权限由所有权、成员关系、角色和 scopes 共同决定。
- 邀请可以指向某个项目；项目为空时是公司管理员邀请。
- 每个请求都属于一个项目。API Key、Trace、Channel 和 DataStorage 关联可能因请求来源或处理阶段而为空。
- `Request` 表示面向客户端的一次请求，`RequestExecution` 表示一次具体的提供商执行；重试或故障转移会产生多个执行记录。
- 请求和执行的正文可以拆成按内容去重的 `RequestBodyChunk`，由 `RequestBodyChunkRef` 按原始顺序引用；仍被引用的块不能删除。
- `UsageLog` 保存请求的计量信息，并可将用量归属到具体渠道。
- `Thread` 用于组织 Trace，Trace 用于组织相关 Request。

## 请求生命周期

```text
API Key 或管理员请求
  -> Request
  -> 一个或多个 RequestExecution
  -> UsageLog
```

请求与响应载荷可以保存在主数据库，也可以通过 `DataStorage` 存储；两种方式不会改变实体关系。

## 数据边界

- 公司是最外层的隔离边界：带公司上下文的查询只返回本公司的数据，写入会校验归属外键属于当前公司。
- 项目级数据在查询和写入过程中必须保持项目作用域。
- System、DataStorage 和 Plugin 由平台公司统一维护；其他公司的用户（包括其 owner）不能读写。
- 需要保留历史身份或唯一性语义的实体，由 Ent schema 配置软删除。

## 事实来源

本文档只用于理解数据域。精确字段、约束、索引和生成后的数据库定义请查看：

- `internal/ent/schema/`：手工维护的实体定义和关系
- `internal/ent/schema/schematype/company_scope.go`：公司归属的查询过滤和写入校验
- `internal/ent/migrate/schema.go`：生成的迁移 schema
- `internal/server/biz/`：生命周期和业务约束

## 相关资源

- [数据库表结构](database-tables.md)：按数据域列出全部表的字段
- [转换流程架构](transformation-flow.md)
- [细粒度权限指南](../guides/permissions.md)
- [追踪指南](../guides/tracing.md)
