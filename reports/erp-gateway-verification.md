# AgentGate × ERP 智能采购助手联调记录

2026-12-19，本地隔离验证。基于 wodrake/AgentGate 的 b3cea78 和 wodrake/ERP-AGENT-open-source 的 eca9d14，在两个 codex/gateway-integration 工作分支上执行。仅做 ERP 查询。产生了真实模型调用、测试聊天记录和网关审计记录，没有执行采购或库存写入。以下为最后一次完整联调，未将不同轮次拼接。原始回答、供应商字段、凭证、完整会话标识均不入库到 Git。

## 实际链路与观察值

使用独立 Python 客户端向真实 ERP FastAPI 的 /api/chat/stream 发起请求。DeepAgents 主 Agent 由原工厂构建，使用 state 沙箱和 MongoDB。模型请求经过本地 Go 网关进入 DeepSeek deepseek-flash。工具请求通过同一网关的 /mcp/sse 进入真实 ERP FastMCP，再由后端执行只读查询。两个独立网关进程共享 Redis 7、PostgreSQL 16。未调用 mock 工具或 mock 模型。

| 步骤 | 结果 |
|---|---|
| 身份验证 | 缺少 ERP 凭证返回 401，冒用其他 user_id 返回 403，跨用户读取会话历史返回 403 |
| ERP 对话 | 请求按名称搜索刹车片，HTTP 200，收到 done，无 error 和人工审批中断 |
| 工具审计 | part_search 调用一次，决策 ALLOWED，返回 3 条记录 |
| 回答核对 | 读取 SSE 中的真实工具结果，首条 name、partCode 均出现在最终回答中，忽略大小写和空白。没有以固定答案代替检查 |
| 模型审计 | 同一会话的三条模型记录均为 HTTP 200，用量分别为 674、9830、10522 Token，均未标记估算 |
| 预算核对 | 合计 21026 Token，与 Redis 会话记录完全一致。费用计数为 21026，使用测试单价 1，不代表 DeepSeek 实际账单 |
| 工具可见性 | reader 只看到 part_search，buyer 另可见 inventory_warning。reader 直接请求后者收到 403 |
| 配置同步 | A 提交 factor=1.7 返回 200，2 秒后从 B 读回 1.7。A 将 reader 会话预算下调至 1，2 秒后 B 对同一会话的追加请求返回 429 session_budget_exceeded |

联调过程中修复了 MCP 文本中嵌套 JSON 脱敏后变成非法 JSON 的问题。此前的失败样本中，数字时间戳被替换成了没有引号的星号。最终回复校验已在 ERP 仓库 tests/live/gateway_readonly.py 中保留。

## 故障与回归

- 启用 AG_TEST_REDIS 指向一次性 Redis，执行 go test -race ./... -count=1 通过。首次运行发现 go-redis 预热连接时自动协商维护通知存在竞态，关闭该可选协商后通过。
- TestRedisRecoveryAfterRestart 用真实 Redis 保留已发送、未结算的 120 Token、240 费用单位。第一个网关关闭后启动第二个，手动提前到期时间模拟失联超时。把确认值 21、42 提交两次，分别得到 corrected 和 closed，最终余额只修正一次。该测试模拟丢失结算，未进行机器断电实验。
- TestCrashReconciliation 验证未发送返还、已发送保留以及重复或迟到结算。TestEmbeddedJSONMask 验证脱敏后 JSON 仍可解析。
- ERP 定向测试 python -m unittest src.test.test_gateway_link src.test.test_chat_interrupts src.test.test_mcp_session_recovery 共 9 项通过。前端源码使用已有依赖运行 tsc --noEmit 通过，未进行浏览器交互测试。
- ERP 全量 python -m unittest discover -s src/test -p 'test_*.py' 运行 149 项，3 项失败、1 项报错。用 git archive 导出的未修改 eca9d14 在同一环境运行 147 项，出现完全相同的 4 项。涉及 test_hybrid_review 中两项 grader 测试、test_seccomp_profile 的配置兼容性，以及 test_write_approval 的 edit 审计断言。此次没有改动这些业务逻辑或放宽断言。

## 复测与边界

见 ERP 仓库 AGENTGATE.md 及本仓库 OPERATIONS.md。两台网关可用不同端口启动，指向同一个专用数据库和 Redis，提供一致的上游环境配置。通过 A 的 GET /admin/config 取得完整配置并更改非敏感参数，PUT 至 A，轮询 B 的 GET 验证。仅在隔离环境调低预算。查 llm_audit_logs 中同一 session_id 的 total_tokens 合计并与 Redis 的 ag:{租户}:session:摘要 字段 tokens 比对。审计为异步写入，需要等待刷新。本轮测试为功能验证，不推导生产吞吐或长期可用性。
