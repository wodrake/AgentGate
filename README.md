<div align="center">

# AgentGate

**面向多轮 Agent 的 LLM 与 MCP 统一网关（Go）**  
前缀亲和路由与流式容错 · Redis Lua 原子配额 · MCP 双阶段 RBAC 与脱敏 · L1/L2 缓存 · 内置单二进制可视化控制台

<p>
  <a href="https://github.com/wodrake/AgentGate/actions/workflows/ci.yml"><img src="https://github.com/wodrake/AgentGate/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <img src="https://img.shields.io/badge/Go-1.25-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.25" />
  <img src="https://img.shields.io/badge/Quota-Redis%207%20Lua-DC382D?style=flat-square&logo=redis&logoColor=white" alt="Redis Lua" />
  <img src="https://img.shields.io/badge/Audit-PostgreSQL%2016-4169E1?style=flat-square&logo=postgresql&logoColor=white" alt="PostgreSQL 16" />
  <img src="https://img.shields.io/badge/MCP-Streamable%20HTTP%20%2B%20SSE-0EA5E9?style=flat-square" alt="MCP" />
  <img src="https://img.shields.io/badge/L2%20Cache-ONNX%20MiniLM-8B5CF6?style=flat-square" alt="ONNX" />
  <img src="https://img.shields.io/badge/Docker-Compose%20v2-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-10B981?style=flat-square" alt="MIT License" /></a>
</p>

[控制台预览](#-控制台预览) · [近期更新](#-近期更新迭代记录) · [系统架构](#-系统架构) · [快速开始](#-快速开始) · [接入真实业务系统](#-接入真实业务系统) · [评测与验证](#-评测与验证) · [工程细节](#-工程细节按需展开) · [完整更新日志](CHANGELOG.md)

</div>

---

AgentGate 位于业务 Agent 应用（如 [ERP 智能采购助手](https://github.com/wodrake/ERP-AGENT-open-source)）与大模型、MCP 工具服务之间：将多轮对话请求尽量路由到已有相同 KV-Cache 前缀的节点，在调用模型前以 Redis Lua 原子校验租户与会话预算，在调用工具前执行双阶段 RBAC 与敏感信息脱敏，并将全部决策异步批量落盘审计。

---

## ✨ 控制台预览

内置零依赖单页 Web 控制台（`go:embed` 随网关单二进制分发，挂载于 `/ui/`，设置 `AG_UI=off` 可关闭），开箱即可观测实时指标、运行路由对照实验、验证 MCP 权限与脱敏并在线热更新配置。

<p align="center">
  <img src="docs/screenshots/overview.png" alt="AgentGate 控制台总览" width="100%" />
  <br />
  <sub><b>控制台总览</b> · 动态请求链路图、四大核心能力入口与实时健康状态</sub>
</p>

<table>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/routing-lab.png" alt="路由对照实验" />
      <br />
      <sub><b>路由对照实验</b> · 浏览器内对比 <code>round_robin</code> 与 <code>prefix_hash</code>，可视化会话 × 轮次前缀命中热力图</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/mcp-governance.png" alt="MCP 工具治理" />
      <br />
      <sub><b>MCP 工具治理</b> · 租户工具发现裁剪、RBAC 403 拦截矩阵与内联 PII 脱敏高亮</sub>
    </td>
  </tr>
  <tr>
    <td width="50%" align="center">
      <img src="docs/screenshots/playground.png" alt="对话调试" />
      <br />
      <sub><b>对话调试</b> · SSE 流式调试、首字节阶段耗时拆分（读入 / Redis / 路由 / 上游）与请求路径高亮</sub>
    </td>
    <td width="50%" align="center">
      <img src="docs/screenshots/metrics.png" alt="实时指标" />
      <br />
      <sub><b>实时指标</b> · 每 3 秒同步 <code>/metrics</code>，展示请求速率曲线、缓存状态分布与上游节点负载</sub>
    </td>
  </tr>
</table>

---

## 📢 近期更新（迭代记录）

| 日期 | 里程碑 | 核心更新 | 详情 |
| :--- | :--- | :--- | :--- |
| **2026-12-19** | **Redis 动态鉴权与跨实例撤权** | 96 并发下网关身份查询 P99 降低 34.4%，真实 ERP 联调验证撤权与吊销后的首个请求 | [压测与联调](#动态鉴权性能与联调) |
| **2026-12-19** | **可视化身份管理** | 在控制台管理用户、角色、MCP 工具权限与个人凭证。已验证同一会话动态授权、撤权和凭证轮换 | [配置与实测](#可视化身份管理) |
| **2026-12-19** | **跨实例配置同步与会话预算对账** | 两个网关实例共享 PostgreSQL 配置版本和 Redis 会话预算。真实 ERP 查询中，3 次 DeepSeek 调用的用量与 Redis 记录一致 | [联调报告](reports/erp-gateway-verification.md) |
| **2026-12-18** | **常驻网关真实依赖基准 & 更新日志** | 完成 4 组独立客户端 → 常驻 Docker 网关实测（DeepSeek 多轮 95.85% 真实缓存命中、L1/L2 缓存 0% FPR、ERP FastMCP +3.53 ms 代理 / 0.80 ms 403 拦截、1000 路突发 P99 降至 27.9 ms 且 2,481 条 PG 审计 0 丢失），新增 `CHANGELOG.md` 并同步控制台评测页 | [第三轮验收](BENCHMARK.md#第三轮验收--常驻网关与真实依赖端到端实测) |
| **2026-12-18** | **P0 并发加固 & GitHub Actions CI** | 修复半开熔断取消占位泄漏、MCP 共享会话误断与热更新清理、`admitLoop` 关闭排空及优雅退出超时；补齐 3 项 `-race` 并发回归测试，接入 GitHub Actions CI（`go vet` + `go test -race -count=2` + `docker build`） | [CHANGELOG](CHANGELOG.md#2026-12-18-并发与生命周期加固github-actions-ci-与常驻网关真实依赖基准测试) |
| **2026-12-17** | **内置可视化控制台 & 真实 ERP 集成** | 交付 `go:embed` 7 面板单页控制台（`/ui/`），支持动态发现上游模型与全部 MCP 工具；新增 `deploy/compose.erp-live.yaml` 与真实接入文档，跑通 ERP 23 工具 + DeepSeek 端到端流量 | [接入指南](#-接入真实业务系统) |
| **2026-12-17** | **初始版本发布（v0.1）** | 交付 LLM & MCP 统一网关核心：有界负载前缀路由、三态熔断、Redis Lua 批量准入、L1/L2 语义缓存、MCP 双传输 RBAC/脱敏、PG 异步审计、仿真压测与 ERP 36 条业务用例验收（35/36 通过、0 审批前写入） | [CHANGELOG](CHANGELOG.md#2026-12-17-初始版本发布llm--mcp-统一网关仿真集群与前两轮验收) |

> 📜 **查看完整变更细节、并发修复说明与历次实测指标？** 请跳转 👉 **[CHANGELOG.md](CHANGELOG.md)**

---

## 🏗️ 系统架构

```mermaid
flowchart LR
  A[Agent / OpenAI SDK] --> G[虚拟 Key 鉴权与配置快照]
  B[MCP 客户端] --> G
  G --> C[L1/L2 回答缓存与配额准入]
  C --> R[前缀路由与三态熔断]
  R --> L[OpenAI 兼容上游]
  G --> M[MCP 工具发现与二次鉴权]
  M --> S[MCP HTTP / SSE 上游]
  C <--> D[(Redis 7 · Lua)]
  C -. 可选 .-> E[本地 ONNX 向量服务]
  R --> Q[异步审计队列]
  M --> Q
  Q --> P[(PostgreSQL 16)]
  H[管理 API / 控制台] --> G
  H --> P
```

### 核心能力

| 模块 | 解决的问题 | 关键实现 |
| :--- | :--- | :--- |
| **前缀亲和路由与流式容错** | 多轮长系统提示重复计算、上游节点故障 | xxHash + 150 虚拟节点有界负载一致性哈希、三态熔断；首块前最多换源 3 次，首块后禁止拼接并发送 `stream_interrupted` 错误帧 |
| **分布式配额与会话预算** | Agent 死循环刷爆账单、多租户互相挤占 | Redis Lua 原子执行 RPM 滑动窗口、TPM 令牌桶、单会话 Token/成本预算与 SSE 60s 租约（20s 续租）；断连按实耗对账，无会话请求零等待批量准入 |
| **MCP 工具治理与脱敏** | 模型越权调用写工具、返回体泄露敏感信息 | 兼容 Streamable HTTP / 旧版 SSE 及 `erp-bridge` 边车；发现阶段裁剪 + 调用阶段二次 RBAC（deny 优先）、工具级限流与递归 PII 脱敏 |
| **L1 精确 + L2 语义缓存** | 高频采购制度 FAQ 重复计费 | L1 精确回放跨流式/非流式；L2 接入本地量化多语种 MiniLM（阈值 0.95），规则守卫过滤个人/实时/写操作并跳过含 `tool_calls` 或 `reasoning_content` 的响应 |
| **可观测性与在线热更新** | 线上黑盒排障、改策略重启中断长连接 | Prometheus 指标、Grafana 预置面板、OTel 链路导出、PostgreSQL `CopyFrom` 异步批量审计；`GET/PUT /admin/config` 校验落盘后原子替换快照 |

---

## ⚡ 快速开始

环境要求：Docker 与 Docker Compose v2。默认演示内置 4 个模拟推理节点、1 个模拟 MCP 服务、Redis 7 与 PostgreSQL 16，**无需 GPU 或模型 API Key**。

```bash
git clone https://github.com/wodrake/AgentGate.git
cd AgentGate
docker compose build gateway
docker compose up -d --wait --pull missing
curl -fsS http://127.0.0.1:18080/health
```

返回 `{"ok":true}` 后，打开浏览器访问 **http://127.0.0.1:18080/ui/** 即可体验全部功能（停止演示并保留数据库卷：`docker compose --profile semantic --profile monitor down`）。

<details>
<summary>💻 展开：使用 cURL 验证流式对话、缓存命中、MCP 权限拦截与审计查询</summary>

#### 1. 流式对话与缓存回放

```bash
base=http://127.0.0.1:18080
curl -iN "$base/v1/chat/completions" \
  -H 'Authorization: Bearer demo-reader' \
  -H 'Content-Type: application/json' \
  -H 'X-Session-Id: purchase-01' \
  -d '{"model":"chat","temperature":0,"stream":true,"messages":[{"role":"user","content":"比较交期"}]}'
```

重复请求可见响应头 `X-Cache-Status: HIT-EXACT`；添加 `-H 'X-Cache-Control: bypass'` 可跳过回答缓存，观察 `X-Upstream` 与 `X-Prefix-Cache`。

#### 2. MCP 工具发现裁剪、403 越权拦截与 PG 审计

```bash
rpc() {
  curl -i "$base/mcp" -H "Authorization: Bearer $1" \
    -H 'Content-Type: application/json' -d "$2"
}
rpc demo-reader '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
order='{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create_purchase_order","arguments":{}}}'
rpc demo-reader "$order"   # HTTP 403 / JSON-RPC -32003
rpc demo-writer "$order"   # HTTP 200（写租户放行）

# 查询 PostgreSQL 审计记录（含权限决策与脱敏参数）
docker compose exec pg psql -U gate -c 'SELECT * FROM mcp_audit_logs ORDER BY created_at DESC LIMIT 5'
```

</details>

---

## 🔌 接入真实业务系统

### 可视化身份管理

接入 [ERP 智能采购助手](https://github.com/wodrake/ERP-AGENT-open-source#agentgate-托管登录) 时，管理员可以直接在控制台维护用户和角色。YAML 仍负责租户、上游、配额和工具访问边界。多个角色可以共享租户，每个用户绑定一个角色。

1. 通过环境变量提供 PostgreSQL 连接串 `DATABASE_URL` 和独立的随机管理令牌 `AG_ADMIN`。首次启动需要建表权限。在 `/ui/#identity` 右上角打开「凭据」，填入管理令牌。
2. 从实际 MCP 工具目录为角色勾选权限，创建用户并分配角色。网关在工具发现和调用时都检查权限，角色只能使用租户允许的工具。
3. 签发有效期 1 至 365 天的个人凭证。明文仅在签发响应中返回，数据库只保存摘要。追加签发保留旧凭证，轮换会撤销该用户全部旧凭证，单独吊销只影响选中的凭证及其会话。
4. 在用户页查看当日 Token 用量或停用账号。管理变更与审计记录在同一个 PostgreSQL 事务中提交。共享管理令牌的操作统一记为 `admin`。

**真实联调结果**

| 验证路径 | 实测结果 |
|---|---|
| Chrome 控制台创建用户、签发凭证，ERP 登录 | 登录返回 200，服务重启后体验账号仍可登录 |
| 保留同一登录会话，在控制台先授予再撤销库存预警权限 | 直接调用 MCP 的 `inventory_warning` 依次返回 403 → 200 → 403 |
| 轮换后检查旧会话、旧凭证登录、新凭证登录 | 依次返回 401、401、200 |
| 吊销新凭证 | ERP 自动退出，使用该凭证再次登录返回 401 |
| 独立的 ERP 聊天测试，经 DeepSeek 调用 FastMCP 的 `part_search` | 返回 3 条记录，首条物料名称和编码与 ERP 只读接口一致 |

本次未执行采购写入，也未等待凭证自然到期。撤权作用于后续请求，已经发往上游的调用不会被中途取消。详见[联调记录与 PostgreSQL 回归测试](IDENTITY.md)。

### 通用代理接入

以下示例演示如何接通模型与 MCP 流量。启用会话预算还需在每次模型调用中携带稳定的 `X-Session-Id`。

### 1. 注入上游密钥并开启宿主机 MCP 通信

使用仓库自带的无密钥覆盖编排 [deploy/compose.erp-live.yaml](deploy/compose.erp-live.yaml) 注入供应商密钥（如 `AG_UPSTREAM_DEEPSEEK`）并暴露 `host.docker.internal`：

```bash
export AG_UPSTREAM_DEEPSEEK="sk-你的真实密钥"
docker compose -f compose.yaml -f deploy/compose.erp-live.yaml up -d
```

### 2. 热更新路由节点、MCP 上游与双租户 RBAC

在控制台「配置中心」或通过 `PUT /admin/config` 原子生效（无需重启）：
- **模型节点**：新增 `deepseek: {url: "https://api.deepseek.com/v1", keyenv: "AG_UPSTREAM_DEEPSEEK"}`，路由逻辑模型（如 `deepseek-flash` / `deepseek-chat`），同时保留本地 `chat` 供压测对照；开启思考模式建议将 `firstms` 设为 `90000`。
- **MCP 上游**：将 `servers.erp` 指向宿主机业务 FastMCP（如 `url: "http://host.docker.internal:9000/sse", sse: true`）。
- **权限分层**：只读租户（`reader`）拒绝 `*create*`、`*update*`、`*delete*`、`*inbound*`、`*outbound*` 并开启 `inline: true` 自动脱敏；写租户（`writer`）开放全量工具，配合业务侧 HITL 人工审批执行写操作，并对高危工具配置独立 RPM 与超时。

### 3. 切换业务 Agent 环境变量（零代码侵入）

业务侧仅持有 AgentGate 签发的虚拟密钥，不再接触真实模型 API Key：

```bash
# LLM 流量切入 AgentGate（兼容 OpenAI SDK / LangChain / LangGraph）
export LLM_BASE_URL="http://127.0.0.1:18080/v1"
export DEEPSEEK_API_KEY="demo-writer"   # 替换为你的虚拟 Key
export LLM_MODEL="deepseek-flash"

# MCP 方式 A：支持自定义 Header 的客户端直连 POST http://127.0.0.1:18080/mcp
# MCP 方式 B：不带鉴权头的旧版 SSE 客户端（如 langchain-mcp-adapters），启动轻量边车自动注入 Bearer 头
AG_URL="http://127.0.0.1:18080" AG_ERP_KEY="demo-writer" go run ./cmd/erp-bridge &
export MCP_SERVER_URL="http://127.0.0.1:19001/mcp"
```

<p align="center">
  <img src="docs/screenshots/erp-live-mcp.png" alt="接入真实 ERP FastMCP 后的工具治理视图" width="96%" />
  <br />
  <sub>接入真实 ERP FastMCP（23 个工具）后的工具治理视图：<code>reader</code> 仅见 15 个只读工具且写操作 403 拦截，<code>writer</code> 见全部 23 个工具</sub>
</p>

---

## 🧪 评测与验证

### 动态鉴权性能与联调

所有实例使用相同的 PostgreSQL 和可信 Redis 主库，并统一启用 `AG_IAM_CACHE=1`。Lua 一次读取核对用户、角色和凭证版本。变更提交前先使目标缓存失效，提交后发布新版本。旧查询回填时须通过版本检查。发布中断由 PostgreSQL outbox 恢复。Redis 读取失败时回源数据库，无法预先失效时拒绝提交改权。详见[部署与恢复边界](IDENTITY.md)。

| 网关接口 | 并发 | P99 优化前 → 优化后 | P99 降幅 | 每秒请求数优化前 → 优化后 |
|---|---:|---:|---:|---:|
| `/identity/me` | 16 | 2.010 → 1.715 ms | 14.7% | 12,385 → 15,921 |
| `/identity/me` | 96 | 9.398 → 6.168 ms | 34.4% | 16,235 → 28,478 |
| `/mcp` ping | 16 | 2.113 → 1.741 ms | 17.6% | 11,871 → 15,850 |
| `/mcp` ping | 96 | 8.632 → 6.216 ms | 28.0% | 16,531 → 27,214 |

同机热缓存测试使用 64 个登录会话，每组预热 2,048 次后测 20,000 次，表中为三轮中位数。共计时 48 万次，错误数为 0。MCP ping 只经过鉴权与协议处理，数据不含模型生成和下游业务耗时。

**即时撤权验证**。同一会话调用库存预警工具，初始返回 403，授权后第一次调用返回 200，移除权限后第一次调用返回 403。单张凭证吊销后，MCP 调用、ERP 身份查询、继续聊天和旧凭证登录均返回 401。未等待或重试，已发往上游的请求不会被强制终止。两个网关实例交替读写测试中，20 轮改权后的 640 次并发检查全部符合预期。

**真实只读查询**。ERP 聊天通过 DeepSeek 调用 `part_search`，返回 3 条记录，回答中的首条名称和编号与工具返回一致。未执行采购写入。

[网关测试报告](reports/iam-cache.md) · [24 组原始数据](reports/iam-cache.jsonl) · [ERP 联调](https://github.com/wodrake/ERP-AGENT-open-source/blob/main/reports/identity-cache.md)


### 一次真实 ERP 查询如何计费和授权

ERP 助手通过网关调用 DeepSeek，并通过 FastMCP 查询真实 ERP 后端。只读账户调用一次 `part_search`，得到 3 条记录。助手回答中的首条零件名称和编号与工具结果一致，核对时忽略空白和大小写。测试没有创建订单或修改库存。

| 检查项 | 本次结果 |
| --- | --- |
| 会话预算 | 同一会话的 3 次模型调用分别消耗 674、9,830、10,522 Token，合计 **21,026 Token**，与 Redis 一致。费用使用测试单价 |
| 工具权限 | 只读账户只能发现 `part_search`，直接调用未授权的 `inventory_warning` 返回 403 |
| 配置同步 | 实例 A 更新负载系数，2 秒后在 B 读到新值。A 下调预算后，在 B 追加同会话请求得到 429 和 `session_budget_exceeded` |

**异常对账**另用真实 Redis 模拟结算丢失。网关自动返还确认未发出的过期预留，可能已发往模型的请求保留扣款等待复核。管理员重复提交同一笔确认用量，余额只修正一次。请在 24 小时流水保留期内处理。

**多实例同步**采用 PostgreSQL 版本检查，各副本每秒轮询并校验新配置，成功后原子切换快照。副本之间存在短暂延迟。详见[运维步骤](OPERATIONS.md)和[完整测试范围](reports/erp-gateway-verification.md)。

### 早期基准与业务评测

此前三轮验收包括四节点仿真、常驻网关压测，以及使用真实模型和模拟 ERP 工具的 36 条业务用例。详见 [基准报告](BENCHMARK.md) 和 [结果文件](reports/)。

| 评测维度 | 场景与样本 | 核心实测结果 | 原始数据 |
| :--- | :--- | :--- | :--- |
| **真实 DeepSeek 多轮前缀缓存** | 独立客户端 → 常驻网关，6 会话 × 5 轮（~4,565 token 系统提示） | 30/30 成功；第 2–5 轮平均 `cached_tokens` **95.85%**（最高 **97.03%**）；TTFT **251.95 → 140.60 ms（-44.2%）**；网关自身开销 **P50 0.54 ms / P99 2.47 ms** | [real-deepseek-prefix.json](reports/real-deepseek-prefix.json) |
| **真实 L1 / L2 ONNX 缓存与误命中** | `deepseek-chat` + 本地量化 MiniLM（阈值 0.95），10 FAQ + 50 正负样本 | TTFT：`MISS` **170.1 ms** → L1 **1.46 ms（-99.1%）** / L2 **8.09 ms（-95.2%）**；正样本召回 **14/20（70%）**，30 条高危/异义/否定负样本 **0/30 误命中（0% FPR）** | [real-cache-eval.json](reports/real-cache-eval.json) |
| **真实 ERP FastMCP 代理与拦截** | 直连 `:9000/sse` vs AgentGate `:18080/mcp` 各 60 次读 + 60 次越权写 | 直连 P50 **61.51 ms** → 代理 **65.04 ms（+3.53 ms）** → 内联脱敏 **65.66 ms（20/20 脱敏手机号）**；403 越权拦截 **P50 0.80 ms / P99 2.17 ms** | [real-erp-mcp-bench.json](reports/real-erp-mcp-bench.json) |
| **独立客户端压测常驻 Docker 网关** | 宿主机独立 Go 客户端 → 常驻容器 + Redis 7 + PG 16 批量审计 | `steady` 1000 SSE P99 **1.038 ms** · `burst` 1000 SSE P99 **27.88 ms** · `json` 20 并发 P99 **2.793 ms**；2,481 条 PG 审计 **0 丢失**，容器内存 **93.9 MiB** | [real-daemon-concurrency.json](reports/real-daemon-concurrency.json) |
| **4 节点仿真路由对照 & 故障演练** | 60 会话 × 8 轮；两节点注入 503 / 429 | 前缀命中率 **54.58% → 86.25%**，平均首块 **235.22 → 91.13 ms（-61.3%）**；故障演练 **480/480** 全成功 | [BENCHMARK.md](BENCHMARK.md#前缀路由) |
| **ERP 业务闭环评测（真实 DeepSeek）** | 12 类场景 × 3 变体 = 36 条冻结用例（模拟 ERP + 真实模型） | 首轮 **35/36** 通过、专项复测 **3/3**、审批通过/拒绝各 **3/3**、**0 次审批前写入** | [deepseek-first.json](reports/deepseek-first.json) |

<details>
<summary>⚙️ 展开：复现仿真压测与 ERP 联调命令</summary>

```bash
# 仿真路由对照、故障演练与并发压测（独立临时进程，无需 GPU/API Key）
docker compose exec gateway bench -mode ab -sessions 60 -turns 8 -c 20
docker compose exec gateway bench -mode fault
docker compose exec gateway bench -mode steady -c 1000
docker compose exec gateway bench -mode load -c 1000
docker compose exec gateway bench -mode json -c 20
```

- [deploy/live_eval.py](deploy/live_eval.py)：通过临时 AgentGate 实例运行外部 ERP 项目的 36 条业务用例与判定器。
- [deploy/live_tool.py](deploy/live_tool.py)：验证真实 DeepSeek 生成参数 → AgentGate → ERP FastMCP → 模拟 ERP 查询并核验复述结果。

</details>

---

## 🔍 工程细节（按需展开）

<details>
<summary>📂 代码目录索引</summary>

| 入口或目录 | 职责 |
| :--- | :--- |
| [cmd/agentgate](cmd/agentgate) | HTTP 服务入口、OTLP 链路导出、15s 有界优雅退出 |
| [web](web) | 内置单页可视化控制台（`go:embed` 静态资源，挂载 `/ui/`） |
| [internal/gate/gateway.go](internal/gate/gateway.go) | 租户鉴权、路由注册、配置校验、原子替换与旧 MCP 连接回收 |
| [llm.go](internal/gate/llm.go) · [stream.go](internal/gate/stream.go) | 请求编排、SSE 转发、首块前重试、取消对账、跨协议缓存回放 |
| [router.go](internal/gate/router.go) | 前缀指纹、一致性哈希环、负载上限、三态熔断与安全占位释放 |
| [quota.lua](internal/gate/quota.lua) · [batch.go](internal/gate/batch.go) · [bulk.lua](internal/gate/bulk.lua) | 滑动窗口 RPM、令牌桶 TPM、会话预算、SSE 租约与批量准入排空 |
| [semantic.go](internal/gate/semantic.go) · [deploy/embed](deploy/embed) | FAQ 准入守卫、本地多语种 ONNX 向量服务、余弦检索与过期淘汰 |
| [mcp.go](internal/gate/mcp.go) · [cmd/erp-bridge](cmd/erp-bridge) | Streamable HTTP/SSE 双传输、命名空间、RBAC、递归脱敏与边车适配 |
| [telemetry.go](internal/gate/telemetry.go) · [deploy/grafana](deploy/grafana) | Prometheus 指标、PostgreSQL `CopyFrom` 批量审计与 Grafana 面板 |
| [internal/mock](internal/mock) · [cmd/bench](cmd/bench) | 模拟推理/MCP 服务、故障注入与基准测试工具 |
| [config.yaml](config.yaml) · [compose.yaml](compose.yaml) | 默认零密钥演示配置与容器拓扑 |

</details>

<details>
<summary>⚖️ 关键设计取舍与已知边界</summary>

- **前缀亲和与负载均衡**：优先使用 `X-Session-Id`，缺省时对模型、工具定义、系统消息及首条用户消息前 256 字节计算指纹；每节点 150 个虚拟点，过载或熔断时顺延，支持 `prefix_hash`、`round_robin`、`least_conn`。
- **流式故障边界**：首块到达前允许最多尝试 3 个节点；开始向客户端输出后如上游中断，直接发送 `stream_interrupted` 错误帧而绝不拼接两份回答；仅完整结束（`finish_reason: stop`）的纯文本流写入缓存。
- **用量结算**：准入预扣估算输入 + 最多 2048 输出 token，结束后按上游 `usage` 多退少补（缺少 `usage` 按可见内容估算）；单次响应超预留可能短暂越过会话余额，用于约束后续准入。
- **工具治理**：发现裁剪 + 执行二次鉴权，deny 优先；单上游 `flat: true` 保留原名，多上游 `flat: false` 使用 `server__tool`；正则脱敏无法覆盖任意自然语言敏感信息。
- **故障与多副本边界**：Redis 默认 fail-closed（开启 `failopen` 可降级放行）；审计队列满时丢弃并递增 `agentgate_audit_dropped_total`，不能替代财务账本；多副本部署需额外补齐配置变更广播。

</details>

<details>
<summary>🔗 HTTP / MCP 接口与生产安全配置要点</summary>

| 接口 | 用途 |
| :--- | :--- |
| `POST /v1/chat/completions` | OpenAI 兼容 JSON / SSE 对话 |
| `POST /v1/embeddings` | 向量接口代理 |
| `POST /mcp` | MCP Streamable HTTP JSON-RPC |
| `GET /mcp/sse` · `POST /mcp/messages` | MCP 旧版 SSE 传输 |
| `GET /admin/config` · `PUT /admin/config` | 管理令牌鉴权，读取或全量校验并热替换配置 |
| `GET /health` · `GET /metrics` | 健康检查与 Prometheus 指标 |
| `GET /ui/` | 内置可视化控制台（`/` 自动跳转，`AG_UI=off` 可禁用） |

**生产安全提醒**：演示凭据 `demo-reader`、`demo-writer`、`local-admin` 及数据库口令均为公开测试值。接入付费模型前请：
1. 由部署环境注入 `AG_ADMIN` 与 `AG_UPSTREAM_*` 上游密钥，真实密钥和私有覆盖配置保存在仓库之外；
2. 租户 `hash` 仅保存虚拟密钥的 SHA-256 小写十六进制摘要，收紧 `models` / `allow` / `deny`；
3. 限制 `/admin/config`、`/metrics` 及监控端口的网络访问范围。

</details>

<details>
<summary>🧩 可选组件（L2 语义缓存 / Grafana 监控）与本地 Go 开发</summary>

#### 开启 L2 语义缓存
```bash
export AG_EMBEDDING_URL=http://embedding:8091/v1/embeddings
docker compose --profile semantic build embedding
docker compose --profile semantic up -d --wait
```
首次构建下载带 SHA-256 校验和的多语种 MiniLM 量化模型。请求带 `temperature: 0` 与 `X-Cache-Policy: semantic` 即可触发 L2；涉及个人、实时数据或写操作应显式设置 `X-Cache-Control: bypass`。

#### 开启 Prometheus + Grafana 监控
```bash
docker compose --profile monitor up -d
```
访问 [Grafana](http://127.0.0.1:13000/d/agentgate)（默认 `admin / admin`）与 [Prometheus](http://127.0.0.1:19090/targets)；设置 `OTEL_EXPORTER_OTLP_ENDPOINT` 可导出 OTLP HTTP 链路。

#### 本地 Go 开发（Go 1.25.5+）
```bash
go vet ./...
go test -race -count=2 ./...
go run ./cmd/bench -mode ab
```
未配置 `REDIS_ADDR` 时自动回退进程内 `miniredis`；未配置 `DATABASE_URL` 时配置驻内存、审计输出至 debug 日志。

</details>

---

## 📚 文档索引与许可证

| 文档 | 说明 |
| :--- | :--- |
| [OPERATIONS.md](OPERATIONS.md) | 配置同步、409 冲突处理与异常预算复核 |
| [ERP 联调报告](reports/erp-gateway-verification.md) | 真实查询、Token 对账、拒绝路径与重启测试 |
| [CHANGELOG.md](CHANGELOG.md) | 完整版本迭代记录、并发修复与历次验证指标 |
| [BENCHMARK.md](BENCHMARK.md) | 三轮验收完整口径、原始数据与已知边界 |
| [deploy/compose.erp-live.yaml](deploy/compose.erp-live.yaml) | 接入真实上游模型与宿主机 MCP 的 Compose 覆盖模板 |
| [reports/](reports) | 真实 DeepSeek、ONNX L1/L2、ERP FastMCP 与常驻容器压测原始 JSON |
| [LICENSE](LICENSE) | MIT 许可证（可选 ONNX 模型源自 [Hugging Face](https://huggingface.co/Xenova/paraphrase-multilingual-MiniLM-L12-v2)，适用其各自许可） |
