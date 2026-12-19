# AgentGate vs LiteLLM Proxy 同条件基准对比

2026-12-19 · WSL Linux amd64 (20 vCPU / 7.7 GB RAM) · Go 1.25.5 · Python 3.12.3 · PostgreSQL 16.16 · Redis 7.4.12

对比对象：**AgentGate**（`ad5238e`，启用 `AG_IAM_CACHE=1`）与 **LiteLLM Proxy**（`1.114.2`，启用 PostgreSQL 虚拟密钥与 Redis）。原始 16 组测量见 [litellm-benchmark.jsonl](litellm-benchmark.jsonl)。

## 测试条件与公平性约束

- **计算资源对齐**：两者均运行在同一台主机，并限制为相同的 4 核/4 Worker 并发预算——AgentGate 设置 `GOMAXPROCS=4`；LiteLLM Proxy 以生产多进程模式启动（`--num_workers 4`），并关闭 `spend_logs`（`disable_spend_logs: true`）以避免数据库写日志拖慢 LiteLLM。
- **相同上游与存储**：两者均指向同一个本地 Mock OpenAI 兼容上游（0 ms 人工延迟，隔离公网与模型推理波动），均连接同一实例的 PostgreSQL 16（各自独立空库）和 Redis 7.4。
- **100% 真实转发校验**：每条请求携带唯一递增内容（`bench req <seq>`），Mock 上游原子统计收到的请求总数。全部 16 组、合计 **24,000 次**有效计时请求均满足 `upstream_hits == n` 且错误数为 0，不存在回答缓存捷径。
- **交替轮次**：按 `AgentGate (R1) → LiteLLM (R1) → LiteLLM (R2) → AgentGate (R2)` 交替执行，消除系统热态偏差。非流式每组预热 200 次、计时 2,000 次；SSE 流式（8 个分块 + usage + `[DONE]`）每组预热 100 次、计时 1,000 次。

## 转发性能与资源占用

下表为两轮实测结果的均值（单轮明细见 JSONL）。延迟单位为毫秒（ms），内存为压测稳态下整个进程树的 `VmRSS` 汇总（AgentGate 为单进程；LiteLLM 为主进程 + 4 个 Python Worker 汇总）。

### 1. 非流式转发（`POST /v1/chat/completions`）

| 并发 | 指标 | AgentGate (`GOMAXPROCS=4`) | LiteLLM Proxy (`4 workers`) | 对比 |
|---:|---|---:|---:|---|
| 16 | P50 延迟 | 2.75 ms | 53.55 ms | AgentGate 低 **19.5×** |
| 16 | P99 延迟 | 4.05 ms | 105.57 ms | AgentGate 低 **26.0×** |
| 16 | 吞吐 (req/s) | 5,664 | 214 | AgentGate 高 **26.4×** |
| 64 | P50 延迟 | 6.19 ms | 204.26 ms | AgentGate 低 **33.0×** |
| 64 | P99 延迟 | 10.03 ms | 257.13 ms | AgentGate 低 **25.6×** |
| 64 | 吞吐 (req/s) | 9,712 | 285 | AgentGate 高 **34.1×** |

### 2. SSE 流式转发（`stream: true`，8 分块 + `[DONE]`）

| 并发 | 指标 | AgentGate (`GOMAXPROCS=4`) | LiteLLM Proxy (`4 workers`) | 对比 |
|---:|---|---:|---:|---|
| 16 | 首包延迟 TTFT P50 | 2.50 ms | 180.74 ms | AgentGate 低 **72.3×** |
| 16 | 首包延迟 TTFT P99 | 4.06 ms | 223.39 ms | AgentGate 低 **55.0×** |
| 16 | 完整流 P99 | 4.89 ms | 309.74 ms | AgentGate 低 **63.4×** |
| 16 | 吞吐 (req/s) | 4,647 | 61.3 | AgentGate 高 **75.8×** |
| 64 | 首包延迟 TTFT P50 | 6.85 ms | 205.08 ms | AgentGate 低 **29.9×** |
| 64 | 首包延迟 TTFT P99 | 11.86 ms | 279.24 ms | AgentGate 低 **23.5×** |
| 64 | 完整流 P99 | 14.06 ms | 380.84 ms | AgentGate 低 **27.1×** |
| 64 | 吞吐 (req/s) | 7,087 | 193.4 | AgentGate 高 **36.6×** |

### 3. 稳态内存占用（进程树 `VmRSS` 汇总）

| 压测阶段 | AgentGate | LiteLLM Proxy (`4 workers`) |
|---|---:|---:|
| 非流式 16 并发 | 30.1 – 31.1 MB | 4,191 – 4,199 MB |
| 非流式 64 并发 | 35.6 – 36.1 MB | 4,212 – 4,224 MB |
| SSE 流式 64 并发 | 35.6 – 36.4 MB | 4,380 – 4,395 MB |

> 注：`VmRSS` 汇总包含多进程间共享只读页，但即便扣除共享页，单二进制 Go 网关（~36 MB）与 4 Worker Python 代理的内存差距依然在两个数量级左右。

## 控制面能力与在线撤权对比

在 4 Worker 实测中，我们同样验证了 LiteLLM Proxy 自身的虚拟密钥吊销行为：对已预热的虚拟密钥调用 `/key/delete` 和 `/key/block` 后，立即发起的 8 次请求均返回 `401`（`stale_200s = 0`）。也就是说，**LiteLLM Proxy 已经具备基础的虚拟密钥在线吊销能力**，我们在对比中不做夸大。

两者的核心差异在于**面向 Agent 场景的控制面深度与一致性保证**：

| 维度 | AgentGate | LiteLLM Proxy (`1.114.2`) |
|---|---|---|
| **角色级 MCP 工具动态鉴权** | 原生内置：用户 → 角色 → MCP 工具白名单与租户 `allow/deny` 取交集，登录、工具发现和每次 `POST /mcp` 调用实时强制校验 | 以模型路由和虚拟密钥为中心，不提供开箱即用的“两级个人凭证 + 角色级 MCP 工具实时交集鉴权”模型 |
| **在线改权 / 撤权即时生效** | **强一致零窗口**：修改角色工具权限、轮换或吊销单张个人凭证（`agp_*` → `ags_*` 会话）后，下一条 LLM/MCP 请求立即 `403`/`401`（双实例 20 轮 640 次并发交叉验证 0 误放行，见 [iam-cache.md](iam-cache.md)） | 支持虚拟密钥删除/拉黑（实测即时 `401`）；更细粒度的工具级动态授权需依赖外部业务层或额外配置 |
| **缓存一致性与故障降级** | Fencing Token（栅栏令牌）防并发读脏回填 + 写前阻断（Redis 异常时 Fail-Closed 返回 `503` 不提交事务）+ Outbox 2 秒自动自愈 | 依赖标准缓存与数据库读写路径 |
| **会话级预算与异常对账** | 原生支持按 `X-Session-Id` 原子 Lua 预扣/结算，区分 `pending`（自动退回）与 `sent`（人工核销队列）进行崩溃对账 | 支持按 Key/Team/User 预算与异步扣费，无针对 `pending/sent` 中断态的会话级人工核销队列 |
| **多模型生态与后台体系** | 专注 OpenAI 兼容协议与 MCP 网关，内置轻量嵌入式 Web 控制台 | **绝对优势**：100+ 模型厂商协议适配、完整模型价格表、企业 SSO、成熟社区生态 |

## 结论与适用边界

1. **纯网关开销差距显著**：在同等 4 核/4 Worker 条件下，AgentGate 的非流式与 SSE 流式 P99 延迟比 LiteLLM Proxy 低 **23× – 63×**，吞吐高 **26× – 75×**，内存占用约 **36 MB**（vs 4 Worker Python 进程树汇总约 4.2–4.4 GB）。
2. **核心业务差异化**：AgentGate 并非为了替代 LiteLLM 的 100+ 模型适配生态，而是面向 **“多轮 Agent + 高频 MCP 工具调用”** 场景，提供**极低控制面延迟 + 角色级 MCP 动态鉴权 + 强一致在线撤权 + 会话预算异常对账**。
3. **实测边界说明**：本次使用 0 ms Mock 上游衡量的是**纯网关代理开销**。在真实云端大模型场景下（单次推理 500 ms – 5 s），模型生成时间仍占端到端主导；但在高并发代理、高频 MCP 工具扇出和内存成本敏感的私有化部署中，网关自身的 P99 延迟、吞吐和内存优势会直接体现。
