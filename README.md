# iqlater

iqlater 基于 [AxonHub](https://github.com/looplj/axonhub) fork。axonhub 是唯一对外入口；[magpie](https://github.com/yetone/magpie) 作为上游渠道，负责登录各订阅账号和保管供应商密钥。设计见 [docs/superpowers/specs/2026-11-27-iqlater-axonhub-design.md](docs/superpowers/specs/2026-11-27-iqlater-axonhub-design.md)，聊天履历见 [docs/superpowers/specs/2026-11-28-chat-history-design.md](docs/superpowers/specs/2026-11-28-chat-history-design.md)。

## 开发环境启动

完整环境有五部分：PostgreSQL（本机）、magpie 和 MinIO（Docker，常驻）、axonhub 后端（本机，端口 8090）、axonhub 前端（Vite，端口 5173）。MinIO 给聊天履历存附件和归档，连接方法见[开发环境连接 MinIO](#开发环境连接-minio聊天履历)。已完成下面的[首次搭建](#本地开发首次搭建)后，每次按以下顺序启动，命令都在仓库根目录执行。

**1. 数据库、magpie 和 MinIO**（后台常驻，执行一次即可）

```bash
brew services start postgresql@18                # Homebrew 安装的 PG 18；已在运行可跳过
docker compose -f dev/docker-compose.yml up -d   # magpie、MinIO 常驻；minio-init 建完 bucket 就退出
```

**2. axonhub 后端**（终端 A）

```bash
air
```

- air 监听 `.go`、`.yml` 改动，自动重新编译并重启（约 10 秒延迟，见 `.air.toml`），产物在 `tmp/axonhub`，日志在 `air.log`。
- 首次安装：`go install github.com/air-verse/air@latest`。提示找不到 `air` 时，把 Go 的 bin 目录加入 PATH：`echo 'export PATH="$PATH:$HOME/go/bin"' >> ~/.zshrc && source ~/.zshrc`。
- 不需要热重载时：`make build-backend && ./axonhub`。
- 启动时读取根目录 `config.yml`，数据库须已在运行。

**3. axonhub 前端**（终端 B）

```bash
cd frontend
pnpm install    # 首次或依赖变化时
pnpm dev
```

Vite 热更新；`/admin`、`/oauth` 等请求代理到 `http://localhost:8090`，后端在别处时用 `VITE_API_URL` 指定。开发时不需要 `make build-frontend`。

**4. 使用**

- 后台：<http://localhost:5173>
- 客户端调用：`http://localhost:8090`（`/v1/chat/completions`、`/v1/messages`、`/v1/responses`），使用后台 API Keys 页面创建的 key。
- magpie Web UI：`docker compose -f dev/docker-compose.yml logs magpie | grep -o 'http://127.0.0.1:3430/[^ ]*' | tail -1`

改了 Ent schema（`internal/ent/schema/`）或 GraphQL schema（`*.graphql`）后，先执行 `make generate`，air 会随后重新编译。

检查是否正常：

```bash
pg_isready -h localhost -p 5432                  # accepting connections
docker compose -f dev/docker-compose.yml ps      # magpie 为 healthy
curl -s http://localhost:8090/health             # "status":"healthy"
```

停止：在 axonhub、前端的终端按 Ctrl+C，magpie 和 MinIO 可以一直运行；确实要停时执行 `docker compose -f dev/docker-compose.yml down`（magpie 的登录和配置、MinIO 的数据都保存在卷里，不会丢）。

生产环境的启动见[生产部署](#生产部署)。

## 开发环境连接 MinIO（聊天履历）

聊天履历需要 PostgreSQL 和 MinIO。`config.yml` 里没有配 `chat_history.object_store` 时，履历功能自动关闭（启动日志有一条 WARN），其他功能照常使用。

1. MinIO 随上面的 `docker compose -f dev/docker-compose.yml up -d` 一起启动，`minio-init` 建好 bucket 就退出（可重复执行）。确认状态：

   ```bash
   docker compose -f dev/docker-compose.yml ps -a   # minio 为 healthy，minio-init 为 exited (0)
   ```

   S3 接口默认在 `127.0.0.1:9000`；控制台 <http://127.0.0.1:9001>，账号 `iqlater`，密码默认 `iqlater-dev-minio`（只监听本机，仅用于开发；要换密码在 `dev/.env` 设 `DEV_MINIO_ROOT_PASSWORD`）。本机 9000 / 9001 被占用时，在 `dev/.env` 设 `DEV_MINIO_PORT` / `DEV_MINIO_CONSOLE_PORT`，下一步的 `endpoint` 也要改成同一个端口。

2. 在根目录 `config.yml` 里加上（`dev/config.example.yml` 里有同样的片段）：

   ```yaml
   chat_history:
     spill_dir: "data/chat_history_spill"   # 相对仓库根目录，已被 .gitignore 忽略
     object_store:
       endpoint: "127.0.0.1:9000"            # 与 DEV_MINIO_PORT 一致
       bucket: "iqlater-chat-history"
       access_key: "iqlater"
       secret_key: "iqlater-dev-minio"      # 与 DEV_MINIO_ROOT_PASSWORD 一致
       use_tls: false
   ```

   其余配置项（队列大小、worker 数、附件上限等）的默认值和说明见根目录 [config.example.yml](config.example.yml) 的 `chat_history` 段。

3. 保存后 air 会自动重启 axonhub；没用 air 时手动重启。启动日志出现 `chat history service started` 即为已启用；`chat_*` 表由开发环境默认的 `auto` 迁移模式在启动时自动建好。

4. 验证：用后台创建的 API Key 发一个请求，看响应头和数据库。

   ```bash
   curl -si http://localhost:8090/v1/chat/completions \
     -H "Authorization: Bearer <API Key>" -H "Content-Type: application/json" \
     -d '{"model":"<模型名>","messages":[{"role":"user","content":"你好"}]}' | grep -i '^ah-chat'
   # 应看到 AH-Chat-Request-Id 和 AH-Chat-Message-Id

   psql -h localhost -U iqlater iqlater -c \
     "select status, requested_model, input_tokens, output_tokens from chat_llm_requests order by started_at desc limit 5"
   ```

   带图片的请求，附件在 MinIO 控制台 `iqlater-chat-history` bucket 的 `attachments/` 下；每批写库后的原始事件归档在 `archive/` 下。

- 写库失败的事件在 `data/chat_history_spill/w<N>/`，数据库恢复后自动补写；无法写入的在 `data/chat_history_spill/dead/`，每行带错误原因。
- 检查编程工具回传的历史能否匹配上，用 `go run ./cmd/chathistory-probe -dsn "postgres://iqlater:<密码>@localhost:5432/iqlater?sslmode=disable" -thread <thread_id>`（只读）。

## 本地开发首次搭建

axonhub 与 PostgreSQL 跑在本机，只有 magpie 跑在 Docker 里。需要 Go、Node.js + pnpm、PostgreSQL 18、Docker。

1. 建库：

   ```bash
   createuser -P iqlater          # 设置数据库密码
   createdb -O iqlater iqlater
   ```

2. 配置 axonhub：`cp dev/config.example.yml config.yml`，把 `CHANGE_ME` 换成上一步的密码。`config.yml` 不入库。

3. 启动 magpie：

   ```bash
   cp dev/.env.example dev/.env   # 填 MAGPIE_WEB_KEY，生成：openssl rand -hex 24
   docker compose -f dev/docker-compose.yml up -d
   # 带 key 的 Web UI 地址
   docker compose -f dev/docker-compose.yml logs magpie | grep -o 'http://127.0.0.1:3430/[^ ]*' | tail -1
   ```

4. 按[开发环境启动](#开发环境启动)启动 axonhub 前后端，打开 <http://localhost:5173>，首次访问时初始化管理员账号。

## 接入 magpie 渠道

1. 在 magpie Web UI 中登录订阅或添加按 key 计费的供应商。
2. 生成 gateway key：`docker compose -f dev/docker-compose.yml exec magpie magpie gateway-key add iqlater`。
3. 在 axonhub 后台 → 渠道 → 新建：
   - Base URL：开发填 `http://127.0.0.1:3425`，部署填 `http://magpie:3425`（不要带 `/v1`）。
   - API Key：上一步的 gateway key。
   - 类型：Claude 用 `anthropic`，GPT / Codex 用 `openai_responses` 或 `openai`。
4. 开启"自动同步支持的模型"时，用"模型过滤规则"限定供应商，如 `sub2api-claude/.*`。不设规则会把 magpie 上所有供应商的模型都同步进来。

模型名带 magpie 供应商前缀，如 `sub2api-openai/gpt-6.1-sol`。

## 生产部署

单台服务器，Docker Compose 运行 5 个常驻容器：Caddy（HTTPS 入口）、axonhub、magpie、PostgreSQL 18、MinIO（聊天履历的附件和归档）。另有两个一次性容器：`migrate` 执行数据库迁移，`minio-init` 建 bucket 和 axonhub 专用账号。只有 Caddy 对外开放 80/443。需要 Docker Compose v2.20+。

```bash
cd deploy/iqlater
cp .env.example .env   # 填 DOMAIN、IQLATER_VERSION、POSTGRES_PASSWORD、MAGPIE_WEB_KEY、
                       # MINIO_ROOT_PASSWORD、CHAT_HISTORY_S3_SECRET_KEY、BACKUP_PASSPHRASE
docker compose up -d
```

- 镜像为 `ghcr.io/luruxian/iqlater:<IQLATER_VERSION>`，用仓库根目录的 `Dockerfile` 构建。
- magpie Web UI 只监听服务器本机，经 SSH 隧道访问：`ssh -L 3430:127.0.0.1:3430 <服务器>`。
- MinIO 只在 Docker 内部网络里，axonhub 通过 `minio:9000` 访问，用的是只能读写履历 bucket 的专用账号 `axonhub`；root 账号只给 `minio-init` 用。MinIO 不可用时请求照常处理，附件记为失败，归档先落到本地溢出目录，之后自动重传。
- 聊天履历的溢出文件在 `chat_history_spill` 卷，MinIO 数据在 `minio_data` 卷，都必须保留。
- 备份：`./scripts/backup.sh` 加密备份数据库、magpie 配置、MinIO 数据和履历溢出文件，恢复方法见脚本头部。
- 本机验证部署编排：见 [docker-compose.local.yml](deploy/iqlater/docker-compose.local.yml) 头部说明（会开放 MinIO 控制台 `http://127.0.0.1:9001`）。

---

<div align="center">

# AxonHub - All-in-one AI 开发平台
### 任意 SDK、任意模型、零代码改动

<a href="https://trendshift.io/repositories/16225" target="_blank"><img src="https://trendshift.io/api/badge/repositories/16225" alt="looplj%2Faxonhub | Trendshift" style="width: 250px; height: 55px;" width="250" height="55"/></a>

</div>

<div align="center">

[![测试状态](https://github.com/looplj/axonhub/actions/workflows/test.yml/badge.svg)](https://github.com/looplj/axonhub/actions/workflows/test.yml)
[![Lint 状态](https://github.com/looplj/axonhub/actions/workflows/lint.yml/badge.svg)](https://github.com/looplj/axonhub/actions/workflows/lint.yml)
[![Go 版本](https://img.shields.io/github/go-mod/go-version/looplj/axonhub?logo=go&logoColor=white)](https://golang.org/)
[![Docker Ready](https://img.shields.io/badge/docker-ready-2496ED?logo=docker&logoColor=white)](https://hub.docker.com/r/looplj/axonhub)
[![Greptile: The War on Bugs](https://www.greptile.com/badge.svg)](https://www.greptile.com/?utm_source=oss_badge&utm_medium=readme&utm_campaign=greptile_for_open_source)

[English](README.en-US.md) | [中文](README.md) | [日本語](README.ja-JP.md)

</div>

---

> 🚀 **试试我的新项目 [Reveric（幻界）](https://lj.s.gy/LDfOjx)**：Agent Native 创作工作台，从小说、剧本到自动生成视频、自动剪辑成片，让智能体参与创作全流程。

## ❤️ 赞助

<div align="center">

<table width="100%">
  <tr>
    <td width="50%" align="center" valign="top">
      <a href="https://apikey.fun/register?aff=axonhub" target="_blank">
        <img src="docs/sponsors/apikey-fun.png" alt="APIKEY.FUN" height="50"/>
        <br/>
        <strong>APIKEY.FUN</strong>
      </a>
      <div align="center">
        <a href="https://apikey.fun/register?aff=axonhub" target="_blank">
          <img src="docs/sponsors/api-key.fun.banner.png" alt="APIKEY.FUN banner" width="100%"/>
        </a>
      </div>
      <div align="left">
        APIKEY.FUN 是一家专业的企业级 AI 中转站，致力于为企业和个人开发者提供稳定、高效、低成本的 AI 模型 API 接入服务。<br/>
        平台支持 Claude、OpenAI、Gemini 等主流热门模型，价格低至官方原价的 7%。<br/>
        AxonHub 用户通过<a href="https://apikey.fun/register?aff=axonhub" target="_blank">专属链接注册</a>，还可享受最高充值永久 95 折专属优惠。
      </div>
    </td>
    <td width="50%" align="center" valign="top">
      <a href="https://noonoo.ai/login?aff=Y3u6" target="_blank">
        <img src="docs/sponsors/noonoo-logo.png" alt="noonoo.ai" height="50"/>
        <br/>
        <strong>noonoo.ai</strong>
      </a>
      <div align="center">
        <a href="https://noonoo.ai/login?aff=Y3u6" target="_blank">
          <img src="docs/sponsors/noonoo-banner.png" alt="noonoo.ai" width="100%"/>
        </a>
      </div>
      <div align="left">
        noonoo.ai 提供高性价比、稳定可靠的 AI API 服务，一个账户即可接入 Claude、GPT、Gemini 等模型，覆盖文本、编程与图像生成场景。<br/>
        兼容 OpenAI、Anthropic 与 Gemini API，方便接入现有应用与开发工作流，无需为不同模型分别订阅。<br/>
        通过<a href="https://noonoo.ai/login?aff=Y3u6" target="_blank">专属链接注册</a>，开始使用一站式 AI API 服务。
      </div>
    </td>
  </tr>
</table>

</div>

<br/>

<table border="1" cellspacing="0" cellpadding="16">
  <thead>
    <tr>
      <th align="center" width="220">赞助</th>
      <th align="left">详情</th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <td align="center" valign="middle">
        <a href="https://lj.s.gy/8HNo22" target="_blank">
          <img src="https://www-static.qbox.me/_next/static/media/logo.0fc18feaa621d2068a7180631f742256.jpg" alt="七牛云 AI" height="90"/>
          <br/>
          <strong>七牛云 AI</strong>
        </a>
      </td>
      <td valign="middle">
        七牛云 AI 是七牛云（02567.HK）旗下企业级大模型 MaaS 平台，一站式调用全球 150+ 主流模型，兼容全球主流模型厂商协议，覆盖文本、图像、音频、视频、文件处理等全模态处理能力，服务超过 169 万企业及开发者用户。七牛云 AI 为 AxonHub 项目的用户提供了专属福利：通过<a href="https://lj.s.gy/8HNo22" target="_blank">此链接</a>注册，企业用户免费领 1200 万 Token，开发者免费领 300 万 Token。
      </td>
    </tr>
    <tr>
      <td align="center" valign="middle">
        <a href="https://lj.s.gy/Wo8IuN" target="_blank">
          <img src="https://api.fenno.ai/branding/standard/icon.webp" alt="FennoAI" height="90"/>
          <br/>
          <strong>FennoAI</strong>
        </a>
      </td>
      <td valign="middle">
        FennoAI 是一家面向企业研发团队和开发者的高稳定、高性能 API 中转服务商，兼容 OpenAI 与 Anthropic 协议，可无缝接入 Codex、Claude Code、OpenCode 等主流 AI 编程工具。平台具备企业级稳定性，可支撑千亿 Token/日的调用规模，并支持境内外主体公对公结算及开票，满足企业级研发与采购需求。作为 AxonHub 用户专属福利，通过<a href="https://lj.s.gy/Wo8IuN" target="_blank">专属链接</a>购买订阅，仅需 1.99 美元即可获得价值 50 美元的 Coding Plan 额度。同时支持邀请奖励，邀请好友购买最高可获得 20% 返佣，邀请越多，奖励越高。
      </td>
    </tr>
    <tr>
      <td align="center" valign="middle">
        <a href="https://bloome.im/app?ref=MjgMzmCY&utm_medium=github&utm_source=looplj-axonhub-ivor-202606" target="_blank">
          <img src="docs/sponsors/bloome.png" alt="Bloome" height="90"/>
          <br/>
          <strong>Bloome</strong>
        </a>
      </td>
      <td valign="middle">
        想试用 AxonHub，但不想在本地配置环境？可以在 Bloome 上运行：
        <a href="https://bloome.im/app?ref=MjgMzmCY&utm_medium=github&utm_source=looplj-axonhub-ivor-202606" target="_blank">快速使用</a>，
        通过浏览器或手机一键启动，也可以轻松分享给你的团队。
      </td>
    </tr>
  </tbody>
</table>

---

---

## 📖 项目介绍

### All-in-one AI 开发平台

**AxonHub 是 AI 网关，让你无需改动一行代码即可切换模型供应商。**

无论你使用的是 OpenAI SDK、Anthropic SDK 还是任何 AI SDK，AxonHub 都会透明地将你的请求转换为与任何支持的模型供应商兼容的格式。无需重构，无需更换 SDK——只需更改配置即可。

**它解决了什么问题：**
- 🔒 **供应商锁定** - 从 GPT-4 瞬间切换到 Claude 或 Gemini
- 🔧 **集成复杂性** - 一个 API 格式对接 10+ 供应商
- 📊 **可观测性缺口** - 开箱即用的完整请求追踪
- 💸 **成本控制** - 实时用量追踪和预算管理

<div align="center">
  <img src="docs/axonhub-architecture-light.svg" alt="AxonHub Architecture" width="700"/>
</div>

---

### 核心特性 Core Features

| 特性 | 你能获得什么 |
|------|-------------|
| 🔄 [**任意 SDK → 任意模型**](docs/zh/api-reference/openai-api.md) | 用 OpenAI SDK 调用 Claude，或用 Anthropic SDK 调用 GPT。零代码改动。 |
| 🔍 [**完整请求追踪**](docs/zh/guides/tracing.md) | 线程级可观测性的完整请求时间线。更快定位问题。 |
| 🔐 [**企业级 RBAC**](docs/zh/guides/permissions.md) | 细粒度访问控制、用量配额和数据隔离。 |
| ⚡ [**智能负载均衡**](docs/zh/guides/load-balance.md) | <100ms 自动故障转移。始终路由到最健康的渠道。 |
| 💰 [**实时成本追踪**](docs/zh/guides/cost-tracking.md) | 每次请求的成本明细。输入、输出、缓存 Token——全部追踪。 |

---

## 📚 文档 | Documentation

### 文档索引 | Documentation Index

- 📑 **[完整文档索引](docs/zh/index.md)** - 所有文档导航和快速查找

### DeepWiki
详细的技术文档、API 参考、架构设计等内容，可以访问
- [![DeepWiki](https://img.shields.io/badge/DeepWiki-looplj%2Faxonhub-blue.svg?logo=data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAACwAAAAyCAYAAAAnWDnqAAAAAXNSR0IArs4c6QAAA05JREFUaEPtmUtyEzEQhtWTQyQLHNak2AB7ZnyXZMEjXMGeK/AIi+QuHrMnbChYY7MIh8g01fJoopFb0uhhEqqcbWTp06/uv1saEDv4O3n3dV60RfP947Mm9/SQc0ICFQgzfc4CYZoTPAswgSJCCUJUnAAoRHOAUOcATwbmVLWdGoH//PB8mnKqScAhsD0kYP3j/Yt5LPQe2KvcXmGvRHcDnpxfL2zOYJ1mFwrryWTz0advv1Ut4CJgf5uhDuDj5eUcAUoahrdY/56ebRWeraTjMt/00Sh3UDtjgHtQNHwcRGOC98BJEAEymycmYcWwOprTgcB6VZ5JK5TAJ+fXGLBm3FDAmn6oPPjR4rKCAoJCal2eAiQp2x0vxTPB3ALO2CRkwmDy5WohzBDwSEFKRwPbknEggCPB/imwrycgxX2NzoMCHhPkDwqYMr9tRcP5qNrMZHkVnOjRMWwLCcr8ohBVb1OMjxLwGCvjTikrsBOiA6fNyCrm8V1rP93iVPpwaE+gO0SsWmPiXB+jikdf6SizrT5qKasx5j8ABbHpFTx+vFXp9EnYQmLx02h1QTTrl6eDqxLnGjporxl3NL3agEvXdT0WmEost648sQOYAeJS9Q7bfUVoMGnjo4AZdUMQku50McDcMWcBPvr0SzbTAFDfvJqwLzgxwATnCgnp4wDl6Aa+Ax283gghmj+vj7feE2KBBRMW3FzOpLOADl0Isb5587h/U4gGvkt5v60Z1VLG8BhYjbzRwyQZemwAd6cCR5/XFWLYZRIMpX39AR0tjaGGiGzLVyhse5C9RKC6ai42ppWPKiBagOvaYk8lO7DajerabOZP46Lby5wKjw1HCRx7p9sVMOWGzb/vA1hwiWc6jm3MvQDTogQkiqIhJV0nBQBTU+3okKCFDy9WwferkHjtxib7t3xIUQtHxnIwtx4mpg26/HfwVNVDb4oI9RHmx5WGelRVlrtiw43zboCLaxv46AZeB3IlTkwouebTr1y2NjSpHz68WNFjHvupy3q8TFn3Hos2IAk4Ju5dCo8B3wP7VPr/FGaKiG+T+v+TQqIrOqMTL1VdWV1DdmcbO8KXBz6esmYWYKPwDL5b5FA1a0hwapHiom0r/cKaoqr+27/XcrS5UwSMbQAAAABJRU5ErkJggg==)](https://deepwiki.com/looplj/axonhub)
- [![zread](https://img.shields.io/badge/Ask_Zread-_.svg?style=flat&color=00b0aa&labelColor=000000&logo=data%3Aimage%2Fsvg%2Bxml%3Bbase64%2CPHN2ZyB3aWR0aD0iMTYiIGhlaWdodD0iMTYiIHZpZXdCb3g9IjAgMCAxNiAxNiIgZmlsbD0ibm9uZSIgeG1sbnM9Imh0dHA6Ly93d3cudzMub3JnLzIwMDAvc3ZnIj4KPHBhdGggZD0iTTQuOTYxNTYgMS42MDAxSDIuMjQxNTZDMS44ODgxIDEuNjAwMSAxLjYwMTU2IDEuODg2NjQgMS42MDE1NiAyLjI0MDFWNC45NjAxQzEuNjAxNTYgNS4zMTM1NiAxLjg4ODEgNS42MDAxIDIuMjQxNTYgNS42MDAxSDQuOTYxNTZDNS4zMTUwMiA1LjYwMDEgNS42MDE1NiA1LjMxMzU2IDUuNjAxNTYgNC45NjAxVjIuMjQwMUM1LjYwMTU2IDEuODg2NjQgNS4zMTUwMiAxLjYwMDEgNC45NjE1NiAxLjYwMDFaIiBmaWxsPSIjZmZmIi8%2BCjxwYXRoIGQ9Ik00Ljk2MTU2IDEwLjM5OTlIMi4yNDE1NkMxLjg4ODEgMTAuMzk5OSAxLjYwMTU2IDEwLjY4NjQgMS42MDE1NiAxMS4wMzk5VjEzLjc1OTlDMS42MDE1NiAxNC4xMTM0IDEuODg4MSAxNC4zOTk5IDIuMjQxNTYgMTQuMzk5OUg0Ljk2MTU2QzUuMzE1MDIgMTQuMzk5OSA1LjYwMTU2IDE0LjExMzQgNS42MDE1NiAxMy43NTk5VjExLjAzOTlDNS42MDE1NiAxMC42ODY0IDUuMzE1MDIgMTAuMzk5OSA0Ljk2MTU2IDEwLjM5OTlaIiBmaWxsPSIjZmZmIi8%2BCjxwYXRoIGQ9Ik0xMy43NTg0IDEuNjAwMUgxMS4wMzg0QzEwLjY4NSAxLjYwMDEgMTAuMzk4NCAxLjg4NjY0IDEwLjM5ODQgMi4yNDAxVjQuOTYwMUMxMC4zOTg0IDUuMzEzNTYgMTAuNjg1IDUuNjAwMSAxMS4wMzg0IDUuNjAwMUgxMy43NTg0QzE0LjExMTkgNS42MDAxIDE0LjM5ODQgNS4zMTM1NiAxNC4zOTg0IDQuOTYwMVYyLjI0MDFDMTQuMzk4NCAxLjg4NjY0IDE0LjExMTkgMS42MDAxIDEzLjc1ODQgMS42MDAxWiIgZmlsbD0iI2ZmZiIvPgo8cGF0aCBkPSJNNCAxMkwxMiA0TDQgMTJaIiBmaWxsPSIjZmZmIi8%2BCjxwYXRoIGQ9Ik00IDEyTDEyIDQiIHN0cm9rZT0iI2ZmZiIgc3Ryb2tlLXdpZHRoPSIxLjUiIHN0cm9rZS1saW5lY2FwPSJyb3VuZCIvPgo8L3N2Zz4K&logoColor=ffffff)](https://zread.ai/looplj/axonhub)


---

## 🎯 演示 | Demo

在我们的 [演示实例](https://axonhub.reveric.app) 上体验 AxonHub！

**注意**：演示实例已配置 OpenRouter 免费模型。

### 演示账号 | Demo Account
- **邮箱 Email**: demo@example.com
- **密码 Password**: 12345678

---

## ⭐ 特性 | Features

### 📸 截图 | Screenshots

以下是 AxonHub 的实际运行截图：

<table>
  <tr>
    <td align="center">
      <a href="docs/screenshots/axonhub-dashboard.png">
        <img src="docs/screenshots/axonhub-dashboard.png" alt="系统仪表板" width="250"/>
      </a>
      <br/>
      系统仪表板
    </td>
    <td align="center">
      <a href="docs/screenshots/axonhub-channels.png">
        <img src="docs/screenshots/axonhub-channels.png" alt="渠道管理" width="250"/>
      </a>
      <br/>
      渠道管理
    </td>
    <td align="center">
      <a href="docs/screenshots/axonhub-model-price.png">
        <img src="docs/screenshots/axonhub-model-price.png" alt="模型价格" width="250"/>
      </a>
      <br/>
      模型价格
    </td>
  </tr>
  <tr>
   <td align="center">
      <a href="docs/screenshots/axonhub-models.png">
        <img src="docs/screenshots/axonhub-models.png" alt="模型" width="250"/>
      </a>
      <br/>
      模型
    </td>
    <td align="center">
      <a href="docs/screenshots/axonhub-trace.png">
        <img src="docs/screenshots/axonhub-trace.png" alt="追踪查看" width="250"/>
      </a>
      <br/>
      追踪查看
    </td>
    <td align="center">
      <a href="docs/screenshots/axonhub-requests.png">
        <img src="docs/screenshots/axonhub-requests.png" alt="请求监控" width="250"/>
      </a>
      <br/>
      请求监控
    </td>

  </tr>
</table>

---

### 🚀 API 类型 | API Types

| API 类型 | 状态 | 描述 | 文档 |
|---------|--------|-------------|--------|
| **文本生成（Text Generation）** | ✅ Done | 对话交互接口 | [OpenAI API](docs/zh/api-reference/openai-api.md)、[Anthropic API](docs/zh/api-reference/anthropic-api.md)、[Gemini API](docs/zh/api-reference/gemini-api.md) |
| **图片生成（Image Generation）** | ✅ Done | 图片生成 | [Image Generation](docs/zh/api-reference/image-generation.md) |
| **重排序（Rerank）** | ✅ Done | 结果排序 | [Rerank API](docs/zh/api-reference/rerank-api.md) |
| **嵌入（Embedding）** | ✅ Done | 向量嵌入生成 | [Embedding API](docs/zh/api-reference/embedding-api.md) |
| **实时对话（Realtime）** | 📝 Todo | 实时对话功能 | - |

---

### 🤖 支持的提供商 | Supported Providers

| 提供商 Provider        | 状态 Status | 支持模型 Models              | 兼容 API |
| ---------------------- | ---------- | ---------------------------- | --------------- |
| **OpenAI**             | ✅ 已完成   | GPT-4, GPT-4o, GPT-5 等      | OpenAI, Anthropic, Gemini, Embedding, Image Generation |
| **Anthropic**          | ✅ 已完成   | Claude 3.5, Claude 3.0 等    | OpenAI, Anthropic, Gemini |
| **智谱 AI (Zhipu)**    | ✅ 已完成   | GLM-4.5, GLM-4.5-air 等      | OpenAI, Anthropic, Gemini |
| **月之暗面 (Moonshot)** | ✅ 已完成   | kimi-k2 等                   | OpenAI, Anthropic, Gemini |
| **DeepSeek**           | ✅ 已完成   | DeepSeek-V3.1 等             | OpenAI, Anthropic, Gemini |
| **字节跳动豆包**        | ✅ 已完成   | doubao-1.6 等                | OpenAI, Anthropic, Gemini, Image Generation |
| **Gemini**             | ✅ 已完成   | Gemini 2.5 等                | OpenAI, Anthropic, Gemini, Image Generation |
| **Jina AI**            | ✅ 已完成   | Embeddings, Reranker 等      | Jina Embedding, Jina Rerank |
| **OpenRouter**         | ✅ 已完成   | 多种模型                     | OpenAI, Anthropic, Gemini, Image Generation |
| **ZAI**                | ✅ 已完成   | -                            | Image Generation |
| **AWS Bedrock**        | 🔄 测试中  | Claude on AWS                | OpenAI, Anthropic, Gemini |
| **Google Cloud**       | 🔄 测试中  | Claude on GCP                | OpenAI, Anthropic, Gemini |
| **NanoGPT**            | ✅ 已完成  | 多种模型、图像生成             | OpenAI, Anthropic, Gemini, Image Generation |

---


## 🚀 部署指南 | Deployment Guide

让你的 Agent 读取并遵循 [`deploy-axonhub`](https://github.com/looplj/axonhub-skills/blob/main/deploy-axonhub/SKILL.md) 来部署 AxonHub。

如需在子路径部署，请设置 `server.base_path: /axonhub`（或环境变量 `AXONHUB_SERVER_BASE_PATH=/axonhub`），重启后让反向代理保留完整请求路径。网页地址为 `/axonhub/`，OpenAI 兼容 API 地址为 `/axonhub/v1`，健康检查使用 `/axonhub/health`。

To serve AxonHub under a URL prefix, set `server.base_path: /axonhub` (or `AXONHUB_SERVER_BASE_PATH=/axonhub`) and restart. Configure your reverse proxy to forward the full request path. The dashboard is at `/axonhub/`, the OpenAI-compatible API base is `/axonhub/v1`, and health probes use `/axonhub/health`.

---

## ⚡ 快速开始 | Quick Start

部署完成后：

1. **初始化系统**
   - 打开 Agent 返回的 AxonHub 访问地址。
   - 按照初始化向导创建管理员账号。
2. **添加渠道**
   - 在 **Channels（渠道）** 中添加 AI 提供商及其 API Key。
   - 配置支持的模型，测试连接并启用渠道。
3. **创建 API Key**
   - 在 **API Keys（API 密钥）** 中创建供客户端使用的 AxonHub API Key。
4. **发起第一个请求**

```python
from openai import OpenAI

client = OpenAI(
    base_url="http://localhost:8090/v1",
    api_key="your-axonhub-api-key"
)

response = client.chat.completions.create(
    model="gpt-4o",
    messages=[{"role": "user", "content": "Hello, AxonHub!"}]
)

print(response.choices[0].message.content)
```

更多配置和 API 示例请查看[完整文档索引](docs/zh/index.md)。

---

## 🛠️ 开发指南

详细的开发说明、架构设计和贡献指南，请查看 [docs/zh/development/development.md](docs/zh/development/development.md)。

---

## 👥 团队 | Team

<table>
  <tr>
    <td align="center">
      <a href="https://github.com/looplj">
        <img src="https://github.com/looplj.png?size=100" width="100" alt="looplj"/><br/>
        <sub><b>looplj</b></sub>
      </a>
    </td>
    <td align="center">
      <a href="https://github.com/llc1123">
        <img src="https://github.com/llc1123.png?size=100" width="100" alt="llc1123"/><br/>
        <sub><b>llc1123</b></sub>
      </a>
    </td>
    <td align="center">
      <a href="https://github.com/djdembeck">
        <img src="https://github.com/djdembeck.png?size=100" width="100" alt="djdembeck"/><br/>
        <sub><b>djdembeck</b></sub>
      </a>
    </td>
  </tr>
</table>

---

## 🤝 致谢 | Acknowledgments

- 🙏 [musistudio/llms](https://github.com/musistudio/llms) - LLM 转换框架，灵感来源
- 🎨 [satnaing/shadcn-admin](https://github.com/satnaing/shadcn-admin) - 管理界面模板
- 🔧 [99designs/gqlgen](https://github.com/99designs/gqlgen) - GraphQL 代码生成
- 🌐 [gin-gonic/gin](https://github.com/gin-gonic/gin) - HTTP 框架
- 🗄️ [ent/ent](https://github.com/ent/ent) - ORM 框架
- 🔧 [air-verse/air](https://github.com/air-verse/air) - 自动重载 Go 服务

---

## 📄 许可证 | License

本项目采用多种许可证授权（Apache-2.0 和 LGPL-3.0）。授权范围详见 [NOTICE](NOTICE)，协议全文见 [LICENSE](LICENSE) 和 [llm/LICENSE](llm/LICENSE)。

---

<div align="center">

**AxonHub** - All-in-one AI 开发平台，让 AI 开发更简单

[🏠 官网](https://github.com/looplj/axonhub) • [📚 文档](https://deepwiki.com/looplj/axonhub) • [🐛 问题反馈](https://github.com/looplj/axonhub/issues)

Built with ❤️ by the AxonHub team

</div>
