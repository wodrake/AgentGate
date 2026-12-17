# Changelog · 更新日志

本文件按时间倒序记录 **AgentGate** 的重要功能演进、工程修复、评测口径与验证结果。  
格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)。

---

## [2026-12-18] 并发与生命周期加固、GitHub Actions CI 与常驻网关真实依赖基准测试

### 修复
- **半开熔断器状态安全（`internal/gate/router.go`、`internal/gate/llm.go`）**：
  - 新增 `node.release()` 仅释放半开占位标记 `testing`，不修改 `failures`/`probes`；在 `ctx.Err() != nil` 提前退出、客户端中途取消或健康探针构造失败时统一释放占位，彻底消除节点永久锁死在半开状态或被取消请求误判恢复的并发隐患。
- **MCP 共享长连接隔离与热更新清理（`internal/gate/mcp.go`、`internal/gate/gateway.go`）**：
  - 新增 `remote.drop(bad)` 仅按指针比对关闭故障连接，且仅在非调用方超时/取消（`ctx.Err() == nil`）时触发重连，避免单次工具调用超时打断同租户并发请求；`PUT /admin/config` 热更新后主动关闭并裁剪已移除的旧 `g.remotes` 会话。
- **优雅退出与批量准入排空（`internal/gate/batch.go`、`internal/gate/quota.go`、`internal/gate/gateway.go`、`cmd/agentgate/main.go`）**：
  - `admitLoop` 退出前通过 `drainPending()` 主动回复队列中尚未执行的准入请求，`reservation.run` 同步监听退出与排空完成信号，消除关闭时的阻塞挂死；将 `NOSCRIPT` 回退从 `quota.Eval` 改为 `quota.Run` 以自动重载脚本 SHA；`cmd/agentgate/main.go` 改为单次带 15s 超时的 `srv.Shutdown` 并等待排空后再关闭资源。

### 新增
- **GitHub Actions CI（`.github/workflows/ci.yml`）**：每次 `push` / `pull_request` 自动运行 `go vet ./...`、`go test -race -count=2 ./...` 及 `docker build -t agentgate:ci .`，并在 `README.md` 顶部挂载 CI 状态徽章。
- **并发回归测试**：新增 `TestHalfOpenCancelDoesNotLockOrRecover`、`TestMCPTimeoutPreservesSharedSessionAndReloadPrunes` 与 `TestAdmitLoopDrainsOnShutdown`。
- **第三轮验收（常驻 Docker 网关 + 真实依赖端到端实测）**：新增 4 组面向常驻守护进程与真实外部依赖的实测报告（`reports/real-*.json`）并同步更新 `BENCHMARK.md` 与内置控制台「评测报告」页。

### 验证
- 静态检查与竞态测试：`go vet ./...` 与 `go test -race -count=2 ./...` 全部通过（2.26 s）。
- **真实 DeepSeek 多轮前缀缓存（6 会话 × 5 轮，常驻网关）**：30/30 HTTP 200，第 2–5 轮平均 `cached_tokens` 命中率 **95.85%**（最高 **97.03%**），端到端平均首块延迟由 **251.95 ms 降至 140.60 ms**（-44.2%），常驻网关自身开销 **P50 0.540 ms / P95 1.096 ms / P99 2.465 ms**。
- **真实 L1/L2 缓存与误命中率（`deepseek-chat` + 本地 ONNX MiniLM）**：`MISS` 均值为 **170.07 ms**，L1 `HIT-EXACT` 降至 **1.46 ms**（-99.1%），L2 `HIT-SEMANTIC` 降至 **8.09 ms**（-95.2%）；50 条实测集（阈值 0.95）正样本召回 **14/20（70.0%）**，30 条高危/异义/否定负样本 **0/30 误命中（0.0% FPR）**。
- **真实 ERP FastMCP 代理开销（`part_search` / `supplier_page` / `inventory_warning` 各 20 轮）**：直连 FastMCP P50 **61.51 ms** vs AgentGate 代理 **65.04 ms**（+3.53 ms），开启内联脱敏 **65.66 ms**（20/20 供应商返回成功遮盖手机号），`reader` 越权调用写工具被 403 快速拦截 **P50 0.80 ms / P99 2.17 ms**。
- **外部独立客户端压测常驻 Docker 网关（Redis 7 + PG 16 批量审计）**：`steady` 1000 SSE 网关 P99 **1.038 ms**、`burst` 1000 突发 SSE 网关 P99 **27.876 ms**（较同进程仿真 117.679 ms 下降 76.3%）、`json` 20 并发 480 次网关 P99 **2.793 ms**（较同进程 26.427 ms 下降 89.4%）；2,481 条审计事件 **100% 写入 PostgreSQL**，`agentgate_audit_dropped_total = 0`，容器内存约 **93.9 MiB**。
- 详见 [BENCHMARK.md](BENCHMARK.md)。

---

## [2026-12-17] 内置可视化控制台与真实 ERP Agent 端到端集成

### 新增
- **零依赖单二进制 Web 控制台（`web/`，挂载于 `/ui/`）**：
  - 使用 `go:embed` 内嵌 HTML/CSS/JS，随网关一起启动（可通过 `AG_UI=off` 禁用），新增 `TestConsole` 单测。
  - 提供 7 个交互面板：**总览**（动态 SVG 链路图 + 实时 Prometheus KPI/速率曲线/缓存甜甜圈/节点分布）、**对话调试**（流式/非流式调试 + 首字节阶段耗时拆分 + 链路高亮 + 等价 cURL）、**路由实验**（浏览器内对比 `round_robin`/`least_conn`/`prefix_hash` 与会话×轮次热力图）、**工具治理**（动态发现全部上游 MCP 工具、租户 RBAC 矩阵、脱敏高亮与按工具维度审计统计）、**配额限流**（Redis Lua 突发 429 演示）、**配置中心**（对接 `GET/PUT /admin/config` 热更新）与 **评测报告**。
- **真实业务系统接入模板与文档**：
  - 新增不含密钥的 [deploy/compose.erp-live.yaml](deploy/compose.erp-live.yaml) 覆盖编排，支持注入真实模型密钥与访问宿主机 FastMCP。
  - 在 [README.md](README.md) 补齐可视化控制台实机截图与「接入真实业务系统」三步指南（以接入 [ERP-AGENT-open-source](https://github.com/wodrake/ERP-AGENT-open-source) 为例，覆盖零代码环境变量切换与 `cmd/erp-bridge` 旧版 SSE 鉴权桥接）。

### 验证
- 与真实 ERP 智能采购助手（FastMCP 23 工具 + LangGraph 后端 + DeepSeek `deepseek-flash`）完成端到端联通：`reader` 发现 15 个只读工具且越权调用 `order_create` 返回 `403 / -32003`，`writer` 发现全部 23 个工具；真实采购查询通过 AgentGate 完成 6 次模型调用（199,267 token）与 4 类 ERP 工具调用，均在控制台实时可见。
- 浏览器（1440×900）全页面交互验证零控制台错误，`go vet ./...` 与 `go test -race ./...` 全部通过。

---

## [2026-12-17] 初始版本发布（LLM & MCP 统一网关、仿真集群与前两轮验收）

### 新增
- **核心网关（`internal/gate/`）**：虚拟 Key 鉴权与原子配置热替换、有界负载一致性哈希前缀路由与三态熔断、首块前重试与首块后错误帧熔断、Redis Lua 原子配额与批量准入、L1 精确 / L2 ONNX 语义缓存、MCP Streamable HTTP/SSE 双传输治理（RBAC + 递归脱敏）、Prometheus/OTel/PostgreSQL `CopyFrom` 异步批量审计。
- **仿真与工具链（`cmd/`、`internal/mock/`、`deploy/`）**：内置 `mock-llm`、`mock-mcp`、`bench`、`erp-bridge`、本地量化多语种 MiniLM 向量服务镜像以及 Grafana/Prometheus 预置面板。
- **前两轮验收**：完成 4 节点仿真基线（轮询 54.58% → 前缀路由 86.25%，首块延迟 -61.3%）、批量准入 P99 优化及真实 DeepSeek 36 条 ERP 业务用例评测（首轮 35/36、专项复测 3/3、审批前写入 0 次）。
