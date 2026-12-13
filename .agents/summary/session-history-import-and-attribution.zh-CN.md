# IQLater 会话历史：导入与实时会话归属推断详解

## 1. 范围与实现状态

本文对应 `feat/codex-session-import` 分支，说明 Codex 历史导入、Claude Code 扩展、标题显示修正，以及现有实时会话归属解析机制。内容以实现为准，不代表已经兼容所有客户端版本。

功能已部署到实验虚拟机 `http://192.168.4.10:8090`。本次部署的制品版本显示为 `5631ffac`：这是构建时的基础 Git 提交号，不是包含全部新增功能的提交号。文档随本次功能提交纳入版本管理；最终提交号及远程推送结果以交付消息和 Git 记录为准。提交代码不会自动重新构建虚拟机。

Claude Code 支持依据官方格式资料及明确标注的合成测试数据开发，尚无真实登录后的 Claude Code 会话用于验收。排查过的默认目录及 PATH 未定位到用户安装的程序和历史，不代表软件没有安装。开发过程没有使用 Claude 登录凭据，也没有调用 Claude 模型。

## 2. 必须区分的两套机制

| 机制 | 输入 | 如何判断身份 | 保存内容与用途 |
|---|---|---|---|
| 历史导入 | 用户选择并上传的本地 JSONL | 提供方 + 源会话 ID，受项目和所有者约束 | 归档会话与归档消息 |
| 实时会话历史 | 网关请求事件、调用者身份与消息上下文 | 优先显式外部会话 ID，否则进行确定性哈希匹配与分支对齐 | 实时会话、请求关联及诊断信息 |
| Threads 页面 | 现有实时查询 + 独立归档查询 | 两者保留各自身份 | 同一张视觉表格，不是统一查询或统一数据模型 |

历史导入不会调用实时解析器“猜测”会话。文字相似不会使两个归档合并，也不会把旧日志自动接到已有实时线程上。导入不重放工具、不恢复客户端运行状态、不续聊，也不重建可信用量或费用。

```text
本地 JSONL → 浏览器选择 → 服务端预览 → 用户明确确认
           → 完整解析 → 前缀校验 → 事务写入 → 归档

网关请求 → 收集调用者及上下文 → 显式 ID 或哈希解析
         → 识别历史上下文与新增消息 → 实时历史写入器
```

## 3. 本地文件位置与目录选择

### 3.1 Codex

Windows 默认目录为 `%USERPROFILE%\.codex\sessions\`；Unix/WSL 为 `~/.codex/sessions/`，可能受 `CODEX_HOME` 配置影响。文件通常按日期分层。权威会话 ID 来自文件内部的 `session_meta`，不是文件名或目录日期。

一个文件不一定对应一次桌面人工聊天，还可能来自 CLI、非交互式 `codex exec`、分叉或其他来源。一个文件内部的工具调用、响应事件和进度记录不是独立会话。

此前对指定 `2026/12/08` 目录的检查发现 16 个不同会话 ID：2 个带 Codex Desktop 来源，14 个为执行来源。执行会话同样是可导入的有效历史，只是默认不勾选。其准确创建者尚未证实，不能直接解释为 14 次人工桌面聊天，也不能断言都是先前测试生成。

### 3.2 Claude Code

默认历史位置：

```text
%USERPROFILE%\.claude\projects\<编码后的项目路径>\<session-id>.jsonl
~/.claude/projects/<encoded-project-path>/<session-id>.jsonl
```

`CLAUDE_CONFIG_DIR` 可覆盖配置根目录，子代理历史也可能独立保存。可以选择项目目录或具体 JSONL 文件。现有目录按钮仍沿用“sessions 文件夹”的文案，这是界面帮助尚未细分提供方的限制。

系统不会自动扫描任意主机目录、监听文件变化、发现远程虚拟机历史或持续同步。目录选择是浏览器上传所选 JSONL，本地原文件不被修改。虚拟机把导入内容写入数据库，不会按客户端原路径复制整棵目录。

## 4. 批量选择、预览与确认

1. 选择多个文件或一个目录，只处理 JSONL 候选文件，每批最多 2,000 个。
2. 逐文件顺序上传预览。服务端解析并检查已有归档哈希，但不创建或修改归档会话、消息。
3. 每行显示提供方、来源分类、源会话 ID、提取标题、消息数量及状态。
4. 默认只勾选已知 Codex `desktop` 和 `interactive` 来源。
5. 可切换来源筛选或明确选择当前可见行。Claude 全部归类为 `other`，不会由日志推测其交互式或执行式来源，因此必须手动勾选。
6. 点击确认导入，仅导入当前筛选条件下可见且已勾选的行。
7. 单文件失败不会阻止后续文件。“停止”在当前请求结束后阻止下一个请求，不会取消正在执行的请求。

预览状态包括 `new`、`existing`、`append`、`conflict`。预览只是建议结果：导入时重新解析，并在事务中再次校验，避免预览后数据变化。相同文件可作为多行出现，但持久化层会处理重复导入。没有持久后台任务、自动重试队列或断点续传。

**隐私边界：预览已经把文件内容发送给服务器。**“只预览”仅表示不持久化为归档，不表示数据完全留在本机。历史可能包含源码、凭据、私聊、工具输出与思考内容，目前没有自动脱敏。请求基础设施仍可能观察到上传，不保证所有运行日志均不记录内容。只上传有权处理的数据。

## 5. 格式识别与通用校验

`ParseSessionArchive` 要求非空 UTF-8、无 NUL，允许开头存在 UTF-8 BOM；单文件上限 16 MiB。先扫描类型和身份字段判断提供方，再由对应解析器检查后续全部行。开头格式正确不能使末尾损坏的 JSON 获得放行。

Codex 识别标记包括 `session_meta`、`response_item`、`event_msg`；Claude 标记包括 `sessionId`、`uuid`、`file-history-snapshot`、`queue-operation`、`summary`。识别标记之前可以有未知记录；完全无可识别标记则拒绝。混合提供方文件不是支持的交换格式。

消息候选数最多 10,000 条。元数据和进度行不一定是消息；不支持的事件记为忽略，系统不会逐字节保存原始完整文件。

## 6. Codex 解析规则

- 必须从 `session_meta` 获得非空会话 ID。不同元数据中的 ID 冲突，或 `id` 与 `session_id` 别名矛盾时拒绝。
- 有对应数据时，保留 CLI 版本、originator、原始 source、forked-from ID 等元数据。
- 优先采用支持的 `response_item` 消息；只有完全没有支持的 response 消息时，才回退到 `event_msg` 的用户/助手文本，避免同一历史的两种记录重复计数。
- `developer` 归一化为 `system`，支持 user、assistant、system、tool 角色。
- 文本块转成结构化文本，不支持的消息块保留原始载荷并加上 unsupported 包装。
- 函数及自定义工具调用保存为不可执行的助手工具调用内容；输出保存为不可执行的工具结果行，保留名称、参数和调用标识。
- 支持的消息必须具有有效 RFC3339 时间戳，存储时转换为 UTC。
- 按文件顺序构造消息父链。`forked_from_id` 只是说明元数据，不指示合并两个归档。

消息哈希保持原 Codex 导入器兼容：

```text
SHA256(role + 换行 + 选定内容的序列化结果 + 换行 + 原始时间戳字符串)
```

所以语义相同但写法不同的时间戳仍可能冲突。仅补充元数据可以不新增消息，但也必须先通过消息前缀校验。

## 7. Codex 来源分类

按以下优先级判断：

| 分类 | 条件 |
|---|---|
| `exec` | `source == "exec"` 或 `originator == "codex_exec"` |
| `desktop` | `originator == "Codex Desktop"` |
| `interactive` | `source == "cli"` 或 `source == "vscode"` |
| `unknown` | source 缺失或为 JSON null |
| `other` | 其他情况，包括 source 为对象 |

这些只是显示和默认勾选分类，不判断历史是否有效、是谁创建，也不是人工聊天的精确计数。Claude 无论主会话还是子代理都使用 `other`。

## 8. Claude Code 解析、分支与子代理

主要字段包括 `type`、`sessionId`、`uuid`、`parentUuid`、`timestamp`、`version`、`isSidechain`、`agentId`、`message.role`、`message.content`、`isMeta`、`isCompactSummary`。

### 8.1 支持的消息及内容保存

- 接受具有 UUID、会话 ID、匹配角色、有效时间戳和支持内容形状的 `user`、`assistant` 记录。
- content 可为字符串或对象块数组；工具调用/结果、图片、thinking 和未知块均以不可执行内容保留。
- 保存形状为 `{ "blocks": [...], "claude_record": <原始支持记录> }`。简化显示省略的字段仍可在原始记录中检查。
- 工具结果仍位于对应 user 消息块内，不拆成独立 `tool` 行。
- 普通用户显示文本只取文本块，避免工具输出 JSON 被当成标题。`isMeta` / `isCompactSummary` 用户记录仍归档，但显示文本为空，不参与标题选择。
- 非消息事件不作为消息持久化，但其 UUID/parent 元数据可能用于追溯祖先。

### 8.2 分支保存策略

导入器按文件顺序保存**全部分支中支持的消息**，并保留显式父关系。它不是 Claude SDK 的“当前可恢复对话”投影：SDK 会选取主链叶节点，可能恢复并行工具兄弟节点，且不会通过 `logicalParentUuid` 跨越压缩连接。这里不声称两者显示范围、分支选择及恢复语义一致。

沿 `parentUuid` 穿过已知非消息 UUID 链接，找到最近的支持消息祖先。父记录缺失或未知时存为无父根消息，原值仍保留在 `claude_record` 中。拒绝循环以及指向尚未出现的支持消息的前向引用；对元数据前向引用只追踪验证其最终支持祖先。`logicalParentUuid` 仅保留，不用于拼接。

规范化后完全相同的重复 UUID 记录忽略；内容冲突的重复 UUID 或矛盾父定义拒绝。一个文件中的所有非空 session ID 必须一致。

### 8.3 子代理隔离

- 拒绝主消息与 sidechain 消息混合的文件。
- 纯 sidechain 文件必须提供 `agentId`，身份为 `<sessionId>/agent/<agentId>`。
- 同一文件存在多个不同非空 agent ID 时拒绝。
- 不根据上传文件名猜测缺失的 agent 身份。

这些保守规则优先防止静默误合并，可能拒绝尚未经夹具覆盖的真实版本或目录布局，后续需用真实客户端历史验证。

### 8.4 Claude 消息哈希

使用 Go JSON 解码的 `UseNumber` 规范化整个原始支持记录并计算哈希，再添加 `claude-import:` 命名空间并再次哈希。缩进或键顺序变化不改变结果；元数据、父关系、标志等字段变化可能导致前缀冲突，刻意比仅比较文字更严格。

## 9. 数据库表与归档身份

无需新增表或 schema 迁移。

`chat_conversations` 保存内部 UUID、项目、认证所有者、外部归档身份、提供方平台、标题、元数据、消息数量、末条消息时间。platform 为 `codex_import` 或 `claude_code_import`。

```text
Codex 外部身份：      codex-import:SHA256(sourceSessionID)
Claude Code 外部身份：claude-code-import:SHA256(sourceSessionID)
```

查询还约束项目 ID 与所有者用户 ID。相同源会话 ID 在不同提供方、用户或项目之间不是同一归档；既有 Codex 身份规则不变。

`chat_messages` 保存消息 UUID、会话/项目、sequence、父 UUID、角色、结构化内容、显示文本、内容哈希、前缀哈希及源消息时间。sequence 表示文件/落库顺序，不一定是时间顺序，也不代表当前选中的单条分支。

Claude 源 UUID 导入时映射为内部 UUID；已有消息利用已验证前缀位置恢复映射。原 UUID 和 parent 仍保留在原始记录中。`last_message_at` 取最终选定消息的时间，不对全部分支求最大值。

导入**不会创建** `requests`、`usage_logs`、`chat_llm_requests`、实时 trace 或可信计费数据。Claude 原始记录中的 token/费用类字段只是未经核实的历史载荷，不参与正式用量统计。

## 10. 幂等、追加和冲突

写入前先完整解析文件。服务级互斥锁串行化同一进程内的导入；每个文件的写操作由事务保护。

按 sequence 比较上传内容与已存消息的共同长度：

```text
完整历史相同       → 新增 0 条
前缀相同 + 新尾部  → 仅追加尾部
上传较短且前缀相同 → 保留已有尾部，不删除
任何共同前缀变化   → 冲突，事务回滚，不覆盖
```

`existing` 是共同前缀中已比较的消息数，不一定是归档总数。上传更早的短文件不是回滚操作；重导出若改变或重排旧消息，不允许静默替换。

归档前缀哈希使用包含会话 UUID、sequence 和消息哈希的归档命名空间，而不是实时累积前缀链。出于兼容，即使 Claude 的前缀哈希字符串仍使用 `codex-import:`；提供方区分由外部身份、platform 和 Claude 内容哈希承担。导入没有 API key 身份。这使正常匹配路径保持分离，但不是对刻意伪造外部 ID 或未来路径的形式化安全证明。

互斥锁仅在单进程有效；多实例竞争没有实现超出数据库约束的协调。大文件解析和全前缀比较在限制范围内同步执行并消耗内存。

## 11. 权限与接口

要求直接认证用户、有效当前公司和项目、用户所属公司匹配，并具备对应项目成员资格或有效系统权限。所有者来自认证身份，不接受 JSONL 指定。

- 预览、导入需要 `write_requests`。
- 归档列表、详情需要 `read_requests`。
- 读取始终约束当前认证所有者，管理员也不例外。
- 跨所有者详情返回不存在，避免泄露其他用户归档。
- 只有显式完成租户、项目、权限校验之后，才执行 host 授权写入。

保留现有 Codex 路由名兼容调用，但两种提供方均由共享服务处理：

| 方法 | 路由 | 行为 |
|---|---|---|
| POST | `/admin/codex/session-preview` | 原始 JSONL 请求体；校验及预计新增情况 |
| POST | `/admin/codex/session-import` | 原始 JSONL 请求体；事务导入 |
| GET | `/admin/codex/imported-sessions` | 所有者归档分页；`offset`、`category`、`include_tests` |
| GET | `/admin/codex/imported-sessions/:conversation_id/messages` | 所有者消息分页；`offset` |

采用正常管理员 bearer 认证和选中项目上下文 `X-Project-ID`。错误映射：无效或不支持输入 400，无权限 403，不存在 404，前缀变化 409，请求体超限或读取失败 413；内部错误返回通用提示。无效 offset 拒绝。文件名不构成权威身份输入。

归档每页 50 个会话，消息每页 100 条。测试数据可见性依据 `metadata.test_data`，导入器不会自动识别合成内容并打标。已知验收夹具在测试后按精确内部 ID 单独标记，没有删除归档。

## 12. 标题、首个用户问题与 Threads 展示

`conversation_user_text.go` 仅去掉已知的**前导**注入上下文，包括 environment context、system reminder 和客户端指令包装。前导 AGENTS 指令不作为真正首问；不会任意删除普通消息中间的 XML 样式文字。

选取清理后第一条非空用户文字、折叠空白、限制为 200 个 Unicode 码点。无有效文字时回退到 `Session <sessionId>`。这是显示规则，不修改原消息，也不修改实时哈希。旧归档读取时重新计算标题，无需重新导入。

Threads 在实时行前展示归档行，标识 Codex/Claude Code 和历史导入，点击打开归档详情。用量、费用和请求指标展示 `—`，不伪造为零。归档支持来源筛选和测试数据可见性开关。

**当前并未彻底统一：**实时线程搜索、筛选、排序、页脚总数及底部分页只作用于实时数据；归档独立分页。同表展示不代表总数合并或共享时间排序。详情仍是顺序/结构化内容查看器，不是 Claude 分支树、恢复或回放界面。

## 13. 实时归属推断前的事件收集

现有 orchestrator 的 `chat_history.go` 从调用者公司、项目、用户、API key、可选 end-user 身份、thread 上下文、请求消息和响应构建事件，排除辅助 trace 和非聊天请求。缺少用户或公司可能跳过历史收集，但不阻塞模型请求。

显式外部会话 ID 来自 thread 上下文。应用、版本及 user-agent 是描述信息，不是主要身份键。Responses 续接会尝试从已保存的 continuation 历史恢复先前输入/输出；失败时设置 `HistoryIncomplete`，只留下新输入。

解析器计算归属结果，外围写入器分配 sequence，保存消息、上下文及请求关联。SQL 读取必须看到同事务之前的写入，并使用事件公司/系统上下文。

## 14. 实时消息归一化与确定性哈希

这不是让大模型判断“两句话是不是同一个意思”，而是确定性匹配。

`ContentHash` 构造固定归一化文档：

- developer 转为 system。
- 文本按空白分词后以单空格连接。
- 包含角色及有序内容块。
- 包含工具名和规范化 JSON 参数；参数无法解析则保留原字符串。
- 内联附件按解码字节计算 SHA256，其他附件使用 URL/file ID，不下载远程附件。
- 排除 reasoning、签名、多种 ID 和 cache-control 字段。
- 排除以 `x-anthropic-billing-header:` 开头的 system 文本片段，因为 Claude Code 会逐请求变化，纳入会导致每轮第一个前缀失配。

非回答消息指所有非 assistant 角色，包括 system、user、tool：

```text
P0 = ""
Pi = SHA256(Pprevious + ContentHash(message_i))
```

assistant 沿用前一个非回答消息的前缀，不推进链；其自身仍计算内容哈希，用于历史回答映射。

哈希规则属于兼容性契约，改变归一化就可能破坏旧历史匹配。因此标题显示清理必须与哈希分离。

## 15. 实时解析器决策顺序

### A. 显式外部会话 ID

在公司及软删除约束下查询 `(project_id, user_id, external_id)`，不存在则创建会话。此入口**不额外加入 API key/end-user 条件**，不能把它与无 ID 推断的候选范围描述成完全一致。

显式会话已存在且 `HistoryIncomplete`，或没有非回答消息时，直接接到最大 sequence 消息后，不猜前缀。该仅追加路径先按 LLM request ID 查询 `chat_llm_requests`，防止请求重放重复追加。

### B. 最长严格前缀

用请求前缀哈希查询已存非 assistant 消息。已确定显式会话时只查该会话，否则候选限定同项目、用户、API key、end-user；缺失 API key/end-user 匹配 NULL，同时受公司和软删除约束。

选择请求中位置最靠后的命中。同会话并列选最大 sequence，跨会话并列按创建时间及 ID 决定。所以单看标题相似或消息数量不能决定归属。

### C. 逐消息锚点回退

只有锚点匹配到比严格前缀更靠后的请求位置，才采用锚点结果。

1. 优先选择显式会话，其次严格命中会话；再否则，从调用者范围内选择共享最多**不同**非回答内容哈希的会话。
2. 最后一种候选要求活跃时间不早于事件开始前七天，并按最近活跃及 ID 打破并列。SQL 只设置下界，并未显式要求活跃时间不晚于事件开始。
3. 当前分支定义为最大 sequence 消息及其祖先，按分支顺序提取非回答行。
4. 对请求的非回答哈希执行按顺序的贪心对齐，每个已存行最多使用一次。重复“继续”或相同工具结果不能全部映射到同一行。
5. 若严格命中在旧分支，不把它重新对齐到当前分支，保留旧分支续接。

这允许部分前导上下文变化或缺失，但共享模板仍可能产生歧义。稳定客户端会话 ID 比启发式更可靠。

### D. 完全无匹配

- 有显式已有会话：设置 `HistoryRewritten`，保留会话，在同会话追加新根分支。
- 无显式会话：创建新会话。

### E. 映射历史助手回答并追加

通过周边已知消息的父关系映射历史 assistant；否则查找子回答，优先精确内容，回退到最新子节点。匹配点后的回退设置 `ParentInferred`。匹配上下文只记录一次；缺失或重复使用的上下文增加 `UnmatchedContextCount`。

在解析出的父节点下追加未匹配尾部，从已存命中/锚点前缀继续累积，再追加本事件输出。锚定后必须沿用已存前缀，若从变化后的请求根重算，会破坏后续轮次匹配。

客户端提交的历史助手回答标记为客户端历史，不证明这些回答曾由本网关生成。

## 16. 推断示例、诊断与局限

| 场景 | 预期行为 |
|---|---|
| 相同显式 thread ID，正常下一轮 | 留在原会话，映射已有上下文并追加尾部 |
| 无 ID，包含完整旧非回答前缀 | 复用调用者范围内最长严格命中 |
| system 前导变化，后续已知消息仍存在 | 有序锚点可能恢复当前分支 |
| 继续较早的分叉 | 保留严格旧分支命中，不挪到当前分支 |
| 显式 ID 相同但上下文完全重写 | 同会话创建新根分支并打诊断标志 |
| 无 ID 且无可用重叠 | 新会话 |
| 不同 API key/end-user 使用相同提示词 | 无 ID 推断候选保持隔离 |
| 相同调用者、相同上下文、两个匿名会话 | 仍有歧义，最近命中启发式可能误合并 |
| 导入历史内容与实时请求相似 | 不自动归档/实时合并 |

诊断字段：`history_rewritten`、`parent_inferred`、`anchored`、`unmatched_context_count`、`history_incomplete`。它们解释处理路径，不是数值置信度或语义正确证明。排查时先看调用者身份、显式 ID、归一化前缀、当前/旧分支及续接恢复情况。

## 17. 验证证据与运行状态

### 17.1 已完成的检查

- 定向导入器、解析器、API 权限/错误映射和标题测试通过。
- Claude 合成用例覆盖提供方识别、格式变化哈希稳定、分支父关系、跨元数据父链、合法子代理身份、重复 UUID 和多种拒绝情况。
- 服务用例覆盖首次导入、重复新增零条、尾部追加、短前缀保留、旧前缀冲突、跨所有者拒绝，以及 Codex/Claude 相同源 ID 隔离。夹具导入不增加 request/usage/chat-request 数据。
- 虚拟机合成 API/浏览器验收通过：Claude 提供方和分类、重复导入、四消息交替分支、正确父关系、工具结果保留、409 冲突、400 损坏输入、Claude 默认未勾选、明确确认和零浏览器页面错误。
- 健康接口正常、UI HTTP 200、axonhub/magpie/PostgreSQL 健康、迁移容器退出码 0。

最终定向回归命令：

```bash
go test ./internal/server/biz ./internal/server/api ./internal/server/chathistory -run 'Test(CodexArchive|ClaudeArchive|ConversationUserText|SegmentFirstUserQuerySkipsContext|CodexConversationTitle|ContentHash|Resolve|Anchor)' -count=1
```

三包通过。但实时解析器 PostgreSQL 测试需要 `AXONHUB_TEST_PG_DSN`，未配置则跳过。包显示绿色不能证明这些集成测试执行。本轮未修改实时解析器，也未在 PostgreSQL 上独立验证其全部路径。

前端生产构建、Linux 后端交叉编译已成功。仍有大 chunk/Vite 兼容等非致命警告。不能声称全仓库测试或类型检查完全干净：较早更大范围检查发现无关的前端 TypeScript 问题，以及 `TestCodexCatalog_CredentialConflictReconcilesLegacyOAuthJSON` 失败。

### 17.2 工作区证据

- `output/claude-import-results.json`：合成 API/浏览器结果及精确归档 ID。
- `output/claude-synthetic-import.png`：完成导入的页面截图，拍摄时夹具尚未标为测试数据。
- 既有 Codex 证据：`output/codex-batch-results.json`、`output/codex-directory-preview.png`、`output/codex-batch-import.png`。

部署前备份：

```text
/opt/iqlater/backups/db-20261213-143143.sql
/opt/iqlater/backups/magpie-config-20261213-143143.tar.gz
```

合成 Claude 归档 `01a26e1e-3252-7c36-bfcc-a56433d8ddb2` 验收后按精确 ID 标记为 `metadata.test_data=true`，默认列表隐藏。没有删除或重新标记任何真实历史。

## 18. 源码索引与后续真实客户端验收

| 范围 | 主要文件 |
|---|---|
| 提供方识别 / Claude | `internal/server/biz/claude_session_parser.go` 及测试 |
| Codex 解析 | `internal/server/biz/codex_session_parser.go` 及测试 |
| 权限 / 身份 / 落库 | `internal/server/biz/codex_session_import.go` 及测试 |
| REST 限制与错误映射 | `internal/server/api/codex_session_import.go` 及测试 |
| 显示提取 | `internal/server/biz/conversation_user_text.go`、`trace.go` |
| 导入对话框 | `frontend/src/features/threads/components/codex-import-dialog.tsx` |
| 主列表 | `frontend/src/features/threads/components/threads-table.tsx`、`threads/index.tsx` |
| 中英文文案 | `frontend/src/locales/en/codexArchive.json`、`zh-CN/codexArchive.json` |
| 实时事件收集 | `internal/server/orchestrator/chat_history.go` |
| 实时匹配 | `internal/server/chathistory/resolve.go`、`resolve_anchor.go` |
| 实时哈希 | `internal/server/chathistory/normalize.go` |

获得真实 Claude 历史后，应验证客户端版本与自定义根目录、普通多轮、工具调用/结果、反复恢复、上下文压缩、分支、带/不带 agent ID 子代理、末行中断、长会话、图片/thinking、重复或拆分助手记录，以及跨元数据/缺失历史的父关系。

消息数应对比文件中支持记录的集合，**不能只对比 Claude 当前界面显示的那条分支**。修改保守限制需要真实证据，并维护身份和哈希向后兼容。

尚未实现的改进：通用历史路由/文件命名、提供方专属目录帮助、完整分支查看器、更大或持久导入任务、跨进程并发保护、导出/脱敏策略、实时/归档统一搜索与总数，以及带来源说明且用户主动选择的归档/实时关联，而非静默合并。

## 参考资料

- Claude Agent SDK 官方会话文档：https://platform.claude.com/docs/en/agent-sdk/sessions
- 官方 Python SDK 历史读取实现：https://raw.githubusercontent.com/anthropics/claude-agent-sdk-python/main/src/claude_agent_sdk/_internal/sessions.py
- 既有 Codex 实现说明：`.agents/summary/codex-session-import.md`

上述官方资料用于格式调查。本机安装客户端的精确版本及真实历史布局未经登录运行核实，上游实现也可能独立演进。
