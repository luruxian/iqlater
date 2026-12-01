# 公司（Company）实体与多租户隔离 设计

日期：2026-12-01

## 意图

iqlater 有两种部署形态，共用同一套代码：

- **公网 SaaS**：一套部署同时服务多家公司，公司之间的数据、成员、配置完全隔离（真正的多租户）。
- **私有化部署**：只有一家公司，体验和现在一致，用户感觉不到多了一层"公司"。

目前租户只有 project（部门）一层，所有渠道、模型、用户、系统角色都是全局的，无法支撑公网多租户。本期新增 `company` 实体，用户归属于公司，租户由 **company + project** 共同确定。

本期是后续"公司级预算 / 钱包 / 平台级渠道"等功能的地基，只做实体、归属和隔离。

## 目标

- 新增 `companies` 表。每个用户、部门、渠道、模型、公司级角色、提示词防护规则都属于且只属于一家公司。
- 公司之间完全隔离：A 公司的任何用户、API Key、插件委托，都读不到、改不了、路由不到 B 公司的任何数据和渠道。
- 公司自带上游 Key（BYOK）：每家公司配置自己的渠道和模型，请求只路由到本公司渠道。
- 平台管理员（最高权限）：
  - 新建、停用公司；为公司生成第一个公司管理员的邀请链接；
  - 可以选择"进入"任意一家公司**只读查看**该公司的全部数据；进入别的公司后不能做任何修改；
  - 管理平台级设置、数据存储、插件、备份恢复。
- 公司管理员：在本公司内拥有现在 `is_owner` 的全部权限（建部门、邀请员工、配渠道和模型等），但出不了本公司。
- 停用公司后，该公司所有用户无法登录、所有 API Key 调用被拒绝。
- 私有化部署和已有数据：升级时自动建一个"默认公司"，现有数据全部归入，现有 `is_owner` 用户升级后同时是平台管理员和默认公司管理员，所有登录、Key、页面照常可用。

## 非目标

- 平台级渠道的路由和管理界面（只预留 `channels.company_id` 可空的结构，见下）。
- 自助注册公司、邮箱验证、防滥用。
- 钱包、对客户计费、公司级预算或限额。
- 公司自带数据存储（`data_storages` 保持平台级）。
- 公司自装或自行启用插件（`plugins` 保持平台级，只有平台管理员能装；只有平台公司的用户能使用插件界面，见第 11 节）。
- 一个用户同时属于多家公司。
- 在 `requests`、`usage_logs`、`threads`、`traces`、`request_executions`、`api_keys` 等表上冗余 `company_id`（考虑过的方案 B，本期不做）。
- 数据库层面的复合主键或复合外键。
- 平台管理员进入公司的正式审计表或审计页面（只写结构化日志）。
- 物理删除公司（本期只有停用；软删除也不做）。

## 反目标（出现即视为失败）

- A 公司的用户（包括公司管理员）通过任何 GraphQL 查询、REST 接口、导出或插件，看到 B 公司的渠道、模型、用户、部门、请求、用量、角色、提示词或防护规则。
- A 公司的 API Key 请求被路由到 B 公司的渠道。
- A 公司在 API Key profile 或模板里引用了 B 公司的渠道 ID 或模型，且被保存成功。
- 平台管理员在一个浏览器标签里选的公司，影响到其他请求或其他用户。
- 升级后已有用户无法登录、已有 Key 调不通、原来的 `is_owner` 失去任何权限。
- 升级时用户缓存里的旧数据（没有公司字段）被当成"公司 0"放行，或者让所有人被拒绝超过缓存过期时间。
- 公司被停用后，其用户还能用已签发的 JWT 或 API Key 继续调用。
- 平台管理员进入别的公司后，能修改该公司的任何数据。
- 任何配置下，不带有效 API Key 的模型调用请求能够成功。

## 约束

- 本仓库 fork 自上游 axonhub，尽量放新文件，少改上游文件，减少合并冲突。
- 所有表结构变更必须同时适用于 SQLite、PostgreSQL、MySQL/TiDB。iqlater 生产 PostgreSQL 用 Atlas 版本化迁移：同一提交带上 `make migrate-diff name=<name>` 生成的 SQL 和 `atlas.sum`，人工审查 NOT NULL 新列和唯一索引变化（`.agents/rules/database-schema.md`）。历史数据回填放在 `internal/ent/migrate/datamigrate/`，必须幂等。
- 数据库不建外键（`WithForeignKeys(false)`），关联一致性由应用层保证。
- 现有隔离机制：Ent privacy 规则（`internal/scopes/`）+ `privacy.FilterFunc` 往查询注入 `WHERE` 条件（参考 `rule_project_owner_read_project.go`、`rule_user_project_scope_requests.go`）。公司隔离沿用这套机制。
- 授权主体模型见 `internal/authz/README.md`：每个请求只有一个主体（System / User / APIKey / Plugin）；System 主体（后台任务、`RunAsHost`）不受公司过滤。
- 用户缓存存的是 `ent.User` 及其边。新增字段后旧缓存反序列化为零值，必须按 `.agents/rules/cache-compat.md` 处理。部署为单机，本地缓存失效即可。
- 渠道路由读的是内存缓存 `ChannelService.GetEnabledChannels()`（全部启用渠道），模型同样有缓存（`model_cache.go`）。
- 现有唯一索引是全局的：`channels(name, deleted_at)`、`projects(name, deleted_at)`、`models(name, deleted_at)`、`models(model_id, deleted_at)`、`prompt_protection_rules(name, deleted_at)`、`roles(project_id, name)`（系统角色 project_id = 0）。多租户后不同公司必须可以同名。
- `users.email` 保持全局唯一（`(email, deleted_at)`），登录凭 email 就能确定公司。
- 新增 Go / TS 文件按 AGENTS.md 写文件头；用户可见文案同时补 en / zh。

## 考虑过的方案

| 方案 | 取舍 | 结论 |
| --- | --- | --- |
| A. 只在"归属表"（users、projects、channels、models、roles、prompt_protection_rules）加 `company_id`；带 project_id 的表通过 project 推出公司；上下文同时带 company 和 project，中间件校验二者一致 | 迁移只涉及小表，不回填大表；上游冲突少。公司级跨部门汇总要经 projects 关联查询，一致性靠应用层 | **选用**（用户选定） |
| B. 在 A 的基础上，所有租户表都冗余 `company_id`，建 `(company_id, project_id)` 复合索引 | 公司级统计快，每行都能独立判断归属；但大表要回填，所有写入路径都要带 company_id，上游冲突多 | 不选；将来某张大表的公司级查询慢了，可以单独升级 |
| C. 数据库复合主键 / 复合外键，或每公司一个独立库 / schema | Ent 不支持复合外键，要在三种方言上手写迁移；独立库让运维成倍增加；比 A、B 多出的保证在应用层也能做到 | 排除 |

渠道归属另有三种选择：平台统一提供 / 公司自带 Key / 两者都支持。用户选定**公司自带 Key，结构上预留平台级**。公司开通方式用户选定**平台管理员手动开通**（不做自助注册）。平台管理员可见范围用户选定**可进入任意公司，但只读**。

## 已定的做法

### 1. 数据模型

新增 `companies`（`TimeMixin` + `SoftDeleteMixin`，与其他业务实体一致）：

| 字段 | 说明 |
| --- | --- |
| `name` | 公司名，`(name, deleted_at)` 唯一 |
| `status` | `active` / `suspended` |
| `is_platform` | 是否为平台公司（运营方自己的公司，有且只有一家），见第 11 节 |
| `suspended_at` | 可空，停用时间 |

在以下表上加 `company_id`（`field.Int`，带 edge）：

| 表 | 是否必填 | 唯一索引调整 |
| --- | --- | --- |
| `users` | 必填 | email 保持全局唯一，不变 |
| `projects` | 必填 | `(name, deleted_at)` → `(company_id, name, deleted_at)` |
| `channels` | **可空**；本期所有写入路径都必须填，空值预留给将来的平台级渠道，本期路由和列表都不包含空值渠道 | `(name, deleted_at)` → `(company_id, name, deleted_at)` |
| `models` | 必填 | `(name, deleted_at)`、`(model_id, deleted_at)` 都加 `company_id` 前缀 |
| `roles` | 必填（系统级角色改称公司级角色，含义为"全公司范围的权限"；项目级角色的 company_id 与其项目一致） | `(project_id, name)` → `(company_id, project_id, name)` |
| `prompt_protection_rules` | 必填 | `(name, deleted_at)` → `(company_id, name, deleted_at)` |
| `invitations` | 必填；`project_id` 改为可空（公司管理员邀请不属于任何部门） | — |

跟随父实体、不加字段的表：`channel_model_prices`、`channel_model_price_versions`、`channel_probes`、`provider_quota_status` 跟随 channel；`user_projects`、`user_roles`、`oidc_identities`、`channel_override_templates` 跟随 user；`api_keys`、`api_key_profile_templates`、`prompts`、`requests`、`request_executions`、`usage_logs`、`threads`、`traces`、`request_body_chunks` 跟随 project。

保持平台级、不加字段：`systems`、`data_storages`、`plugins` 及插件存储表。

### 2. 角色与权限

- **保留 `users.is_owner` 的现有语义"拥有全部权限"，但它的范围收窄为"本公司内"**，即它就是公司管理员。这样上游里 17 处读 `IsOwner` 的代码大部分不用改，隔离由下面的公司过滤规则统一兜底。
- **新增 `users.is_platform_admin`**（bool，默认 false），表示平台管理员。平台管理员本身也属于某家公司（运营方自己的公司，私有化部署就是默认公司）。
- 只有平台管理员能做的事：公司的增改停用、生成公司管理员邀请、平台设置（`systems`）、数据存储、插件安装与管理、备份恢复。目前这些操作靠 `is_owner` 放行的地方，要改为要求 `is_platform_admin`。具体有哪些点，由实现者逐一排查 `IsOwner` 的使用点后列出（第 8 节）。
- 公司管理员不能把别人设为平台管理员；`is_platform_admin` 只能由平台管理员修改。

### 3. 请求上下文中的"当前公司"

新增 `contexts.WithCompanyID / GetCompanyID`。每个已认证请求都确定一个当前公司：

| 主体 | 当前公司 |
| --- | --- |
| 用户 JWT（普通用户、公司管理员） | `user.company_id`；带了 `X-Company-ID` 且与之不同 → 403 |
| 用户 JWT（平台管理员） | 有 `X-Company-ID` 就用它（该公司必须存在，否则 400 / 404），没有就用自己的 `company_id` |
| API Key | Key 所属 project 的 `company_id` |
| 插件委托 | 委托用户的当前公司（同上规则，委托快照固定） |
| System（后台任务、`RunAsHost`） | 无；不受公司过滤 |

- `X-Company-ID` 用 GraphQL GUID 格式，和 `X-Project-ID` 一致；中间件放在 `WithProjectID` 之前。
- `X-Project-ID` 指定的 project 必须属于当前公司，否则 403。这条是"company + project 复合租户"的落点。
- 平台管理员每次带 `X-Company-ID` 进入**非本人所属**的公司时，写一条结构化日志（操作者 user id、目标 company id、请求路径），用现有日志系统（`.agents/rules/logging.md`），不建表。

### 4. 公司隔离规则（Ent 拦截器 + 写入钩子）

- **不用 privacy 规则实现**（实施前核实）：Ent 的 `Policies.eval` 在上下文已有 privacy 决定时整个跳过策略，仓库里 36 处 `RunWithScopeDecision`（仪表盘、分析、渠道、价格、模型）会绕过任何 privacy 过滤。
- 改用 Ent **查询拦截器 + 写入钩子**（与 `schematype.SoftDeleteMixin` 同一机制，privacy 决定绕不过去）：对带 `company_id` 的实体注入 `WHERE company_id = 当前公司`；对按 project 归属的实体注入 `WHERE project_id IN (SELECT id FROM projects WHERE company_id = 当前公司)`；按 user、channel 归属的实体同理用子查询。
- 只有上下文里有当前公司时才过滤。后台任务和 `RunAsHost`（上下文被剥离）没有当前公司，不过滤。
- 平台管理员进入别家公司只读：在 GraphQL（所有 mutation）和 HTTP（非 GET）入口统一拒绝，因为很多写操作经 `RunAsHost` 执行，数据库钩子拦不到；数据库层另加一个全局写入钩子作为第二道防线。
- 写操作（Create）：新建上述实体时，`company_id` 由当前公司填入，不接受客户端传入；带了与当前公司不同的值一律拒绝。
- 跨实体引用的校验：API Key profile 和 profile 模板中的 `channelIDs`、模型映射，invitation 的 `role_id`，用户加入 project 等，保存时校验被引用的对象属于当前公司。
- `users` 列表、`roles` 列表、`projects` 列表都受同一过滤约束，公司管理员看不到别家公司的用户。

### 5. 渠道路由与缓存

- 路由在内存缓存的启用渠道里选候选时，按请求的当前公司过滤（`channel.company_id == 当前公司`）。本期 `company_id` 为空的渠道不参与路由。
- 模型缓存、模型列表接口（`/v1/models` 等）同样按公司过滤。
- 每家公司的渠道和模型数量都不大，所以缓存仍可以是一份全量数据，按公司在读取时过滤，或按公司分组索引，由实现者决定。

### 6. 公司停用

- 停用后立即生效：用户登录被拒；已签发的 JWT 在每次请求的鉴权中被拒；该公司所有 API Key 调用被拒（在 `AuthService` 的 Key 鉴权路径上检查）；Playground 被拒。
- 公司状态通过用户缓存或独立的公司缓存读取；修改状态时让相关缓存失效（单机部署，本地失效即可）。
- 平台管理员自己所属的公司不能被停用。
- 停用后可以恢复。

### 7. 开通流程与邀请

- 平台管理员在"公司管理"页新建公司（填名称），然后为该公司生成**公司管理员邀请链接**。
- 被邀请人通过现有邀请流程设密码激活，账号的 `company_id` = 该公司、`is_owner` = true。
- 公司内邀请员工的流程不变，邀请记录带上 `company_id`，被邀请人归属该公司。
- 已有账号（email 已存在）接受**别的公司**的邀请 → 拒绝，提示该邮箱已属于其他公司（一个用户只属于一家公司）。

### 8. 平台管理员与 `IsOwner` 使用点

实现者需要逐一排查 `IsOwner` 的使用点（目前 17 个非生成文件，见 `grep -rln "\.IsOwner\b" internal`），分成两类：

- 公司内的"全部权限"，保持 `IsOwner`，依赖公司过滤规则兜底；
- 平台级操作（系统设置、数据存储、插件、备份恢复、公司管理等），改为要求 `IsPlatformAdmin`。

分类结果写进实施计划，并在代码审查时逐条核对。

### 9. 升级迁移与私有化部署

- **`company_id` 列在数据库中一律可空，必填由应用层保证**（实施前核实）：本仓库数据迁移在 DDL 之后执行，SQLite 自动迁移无法"加列 → 回填 → 改非空"，且 `versioned_equivalence_test` 要求自动迁移与 PostgreSQL 版本化迁移结构一致。写入钩子保证新数据必有公司；旧数据由启动引导回填。
- 结构迁移：建 `companies`、各表加可空 `company_id`、替换唯一索引。
- 启动引导（每次启动都执行、幂等、不按版本号门控，因为 datamigrate 按版本号跳过）：系统已初始化且没有平台公司时建默认公司（`is_platform = true`）；把各表 `company_id IS NULL` 的行回填为平台公司；`is_owner = true` 的用户回填 `is_platform_admin = true`；`noauth` 类型 Key 设为禁用。
- 默认公司名：用现有系统设置里的品牌名，没有就用 "Default"。
- 新装首次初始化（onboarding 创建第一个管理员的流程）：同时建默认公司，第一个管理员 `is_owner = true` 且 `is_platform_admin = true`。
- 只有一家公司时，前端不显示公司切换器，私有化部署的体验不变。
- 用户缓存兼容：旧缓存里的 `ent.User` 没有 `company_id`（零值 0）。读到 `company_id == 0` 的缓存条目时，当作缓存失效、从数据库重新加载，**不能**当作公司 0 放行，也不能直接拒绝。

### 10. 前端

- 平台管理员专属：
  - **公司管理**页：列表（名称、状态、用户数、创建时间）、新建、停用 / 恢复、生成公司管理员邀请链接；
  - 顶栏**公司切换器**（只有一家公司时隐藏），选中后所有请求带 `X-Company-ID`；切换公司时清空当前选中的部门和相关查询缓存。
- 公司管理员和普通用户：界面不变，只看得到本公司的数据。
- 平台级设置页（系统设置、数据存储、插件、备份）只对平台管理员显示。
- 文案补 en / zh。

### 11. 审阅后补充的决定（标"我方决定"的是设计者的判断，用户可推翻）

- **平台级 scope（我方决定）**：`read/write_settings`、`read/write_data_storages`、`read/write_plugins` 以及备份恢复相关权限是平台级权限。`companies` 加 `is_platform`（bool，有且只有一家为 true，迁移时默认公司设为 true，新建公司为 false）。上述 scope **只对平台公司里的用户生效**；其他公司的公司管理员不能在角色或用户 scope 中授予它们，前端的角色 / scope 编辑界面对非平台公司隐藏这些项；API Key 的 `read_data_storages` 同理。这样私有化部署升级后，已有的非 owner 用户的这些权限原样保留。
- **没有部门的请求（`project_id = 0`，如渠道测试，见 `internal/server/biz/request.go`）（我方决定）**：按 `channel_id` 所属的公司归属。requests、request_executions、usage_logs 的公司过滤条件为"`project_id` ∈ 本公司部门，或 `project_id = 0` 且 `channel_id` ∈ 本公司渠道"。旧数据不需要回填，因为渠道在迁移后都属于默认公司。
- **OIDC JIT 用户（我方决定）**：OIDC provider 配置新增可选的 `company` 字段（公司 ID），JIT 创建的用户归属这家公司，`role_mappings` 中的角色名在这家公司内解析；不填时归属平台公司。`role_mappings` 最多只能授予公司管理员（`is_owner`），**永远不能**授予 `is_platform_admin`。
- **平台管理员进入别的公司时只读（用户选定）**：当前公司 ≠ 本人所属公司时，平台管理员只能查询，所有写操作（GraphQL mutation、REST 写接口、Playground 调用、插件委托）一律拒绝，包括改配置、建部门、管成员、发员工邀请、建 Key、保存模板。这条在公司过滤规则里统一实现：对 Mutation 检查"主体是平台管理员且当前公司 ≠ 本人公司"就 Deny。例外只有平台自身的公司管理操作（第 7 节：新建、停用 / 恢复公司，在"公司管理"页为公司生成**第一个公司管理员**邀请），它们不属于"进入公司后的操作"，不受此限制。
- **插件（用户选定：插件只作为平台运营工具）**：
  - 插件界面的打开和调用（`internal/server/gql/plugin_call.go` 的委托入口）、插件 KV / 表的读写，**只对平台公司里的用户开放**，在此基础上仍按现有 scope 判断。其他公司的用户看不到插件入口，调用一律拒绝。
  - 请求钩子（`onRequest` / `onAttempt`）照常在所有公司的流量上运行，这是平台方的能力。
  - `sql` 授权只能由平台管理员批准（插件安装和授权本来就只有平台管理员能做）。
  - 私有化部署只有一家公司，它就是平台公司，所有现有用户的插件使用不受影响。
  - "各公司按需启用插件、插件存储按公司分区"留作以后的独立功能。
- **无认证 API Key（`allow_no_auth`）直接失效（用户选定，确认无人使用）**：这是上游功能，打开后调用 `/v1/*` 等模型接口不带 Key 也会被当作内置 Key 处理。iqlater 中让 `AuthService.AuthenticateNoAuth` 始终返回"需要 API Key"，不论配置如何；`EnsureNoAuthAPIKey` 不再被调用。为减少与上游的合并冲突，**只做失效、不删代码**：配置项、`noauth` 枚举值、其他 `TypeNoauth` 判断都保留。迁移时把已存在的 `noauth` 类型 Key 设为禁用。它因此不需要公司归属。

### 12. 测试重点

- 隔离测试：两家公司各建一套部门、用户、渠道、模型、Key、请求日志，用 A 公司的每类主体（普通用户、部门负责人、公司管理员、API Key、插件委托）逐一查询 B 的每类实体，结果必须为空或被拒。参考现有 `rule_user_project_scope_requests_isolation_test.go` 的写法。
- 路由测试：A 公司的 Key 请求某模型，B 公司也有同名模型和渠道，必须只路由到 A 的渠道。
- 跨公司引用：在 A 的 Key profile 里填 B 的渠道 ID，保存失败。
- `X-Company-ID`：普通用户伪造 → 403；平台管理员切换 → 只看到目标公司；`X-Project-ID` 不属于当前公司 → 403。
- 停用公司：JWT、API Key、Playground、登录全部被拒；恢复后可用。
- 平台管理员进入别的公司：查询成功，任意 mutation / 写接口被拒；在公司管理页新建公司、停用公司、生成公司管理员邀请成功。
- `allow_no_auth: true` 时不带 Key 调 `/v1/chat/completions` 返回 401。
- 平台级权限：非平台公司的公司管理员授予 `write_settings` 等平台 scope 失败；非平台公司用户调用插件、读写插件 KV 被拒；`project_id = 0` 的渠道测试日志只有渠道所属公司看得到。
- 迁移测试：在一份有数据的旧库上跑迁移，所有数据归入默认公司，原 owner 有平台管理员和公司管理员权限，同名唯一约束按公司生效。
- 缓存兼容：旧格式的用户缓存条目被重新加载。

## 留给实现者

- 拦截器和钩子的代码组织（每类归属一个 mixin，还是一个通用函数按表配置）。
- 渠道和模型缓存是在读取时过滤，还是按公司分组。
- `X-Company-ID` 中间件放在哪个文件、各个 REST 和 GraphQL 路由组上怎么挂载。
- 第 8 节 `IsOwner` 使用点的具体分类。
- `systems` 里有没有应该按公司区分的设置项（例如币种、时区）：本期一律保持平台级；如果发现某项不按公司区分会直接造成数据串到别的公司（而不只是"不够灵活"），写进实施计划交给用户确认。
- 公司管理页和切换器的具体布局，沿用现有 shadcn 组件和管理页样式。
