# AgentGate

**AgentGate 是一个用 Go 编写的 LLM 与 MCP 统一网关。** 它为多轮 Agent 请求选择推理节点，在模型调用前检查租户和会话预算，并在工具调用前执行权限校验。

[快速开始](#快速开始) · [架构与目录](#架构与目录) · [运行实验](#运行实验) · [评测记录](BENCHMARK.md) · [MIT 许可](LICENSE)

采购助手连续比较三家供应商时，每次请求都要携带相同的系统提示和工具定义。AgentGate 尽量把这些请求送往已有相同前缀的节点。用户改为要求创建订单时，网关会再次核对工具权限。业务应用仍负责向用户展示订单并收集审批决定。

## 快速开始

安装 Docker 和 Docker Compose v2。默认演示使用四个模拟推理节点、一个模拟 MCP 服务、Redis 7 和 PostgreSQL 16。无需 GPU 或模型 API Key。示例命令使用 Bash。

```bash
git clone https://github.com/wodrake/AgentGate.git
cd AgentGate
docker compose build gateway
docker compose up -d --wait --pull missing
curl -fsS http://127.0.0.1:18080/health
```

健康检查应返回 `{"ok":true}`。下面发起一次流式对话。

```bash
base=http://127.0.0.1:18080
curl -iN "$base/v1/chat/completions" \
  -H 'Authorization: Bearer demo-reader' \
  -H 'Content-Type: application/json' \
  -H 'X-Session-Id: purchase-01' \
  -d '{"model":"chat","temperature":0,"stream":true,"messages":[{"role":"user","content":"比较交期"}]}'
```

首次请求会收到模拟文本和 `[DONE]`。重复同一请求时，响应头 `X-Cache-Status: HIT-EXACT` 表示网关直接回放。添加 `X-Cache-Control: bypass` 可跳过回答缓存，查看 `X-Upstream` 和 `X-Prefix-Cache`，观察上游节点选择和前缀复用。

### 验证工具权限

```bash
rpc() {
  curl -i "$base/mcp" -H "Authorization: Bearer $1" \
    -H 'Content-Type: application/json' -d "$2"
}
rpc demo-reader '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
order='{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create_purchase_order","arguments":{}}}'
rpc demo-reader "$order"
rpc demo-writer "$order"
```

读租户只会看到 `get_part_price`。直接调用写工具会返回 HTTP 403 和 JSON-RPC 错误码 `-32003`。写租户可以调用模拟工具。查询审计记录可看到权限决策和脱敏参数。

```bash
docker compose exec pg psql -U gate -c 'SELECT * FROM mcp_audit_logs ORDER BY created_at DESC LIMIT 5'
```

## 架构与目录

```mermaid
flowchart LR
  A[Agent / OpenAI SDK] --> G[虚拟 Key 鉴权与配置快照]
  B[MCP 客户端] --> G
  G --> C[回答缓存与配额准入]
  C --> R[前缀路由与故障切换]
  R --> L[OpenAI 兼容上游]
  G --> M[工具发现与调用鉴权]
  M --> S[MCP HTTP / SSE 上游]
  C <--> D[(Redis)]
  C -. 可选 .-> E[本地向量服务]
  R --> Q[异步审计队列]
  M --> Q
  Q --> P[(PostgreSQL)]
  H[管理 API] --> G
  H --> P
```

| 入口或目录 | 从这里读什么 |
| --- | --- |
| [cmd/agentgate](cmd/agentgate) | HTTP 服务、OTLP 导出、优雅退出 |
| [internal/gate/gateway.go](internal/gate/gateway.go) | 租户鉴权、路由注册、配置校验和原子替换 |
| [llm.go](internal/gate/llm.go) · [stream.go](internal/gate/stream.go) | 请求编排、SSE 转发、首块前重试、取消对账、缓存回放 |
| [router.go](internal/gate/router.go) | 前缀指纹、一致性哈希环、负载上限和三态熔断 |
| [quota.lua](internal/gate/quota.lua) · [batch.go](internal/gate/batch.go) · [bulk.lua](internal/gate/bulk.lua) | 滑动窗口 RPM、令牌桶 TPM、会话预算、并发租约与批量准入 |
| [semantic.go](internal/gate/semantic.go) · [deploy/embed](deploy/embed) | FAQ 准入、多语种向量计算、余弦相似度与过期淘汰 |
| [mcp.go](internal/gate/mcp.go) · [cmd/erp-bridge](cmd/erp-bridge) | 两种 MCP 传输、工具命名空间、RBAC、脱敏和旧客户端适配 |
| [telemetry.go](internal/gate/telemetry.go) · [deploy/grafana](deploy/grafana) | Prometheus 指标、PostgreSQL 批量审计和 Grafana 面板 |
| [internal/mock](internal/mock) · [cmd/bench](cmd/bench) | 模拟推理与 MCP 服务、故障注入、路由对照和并发实验 |
| [config.yaml](config.yaml) · [compose.yaml](compose.yaml) | 演示租户、模型路由、工具策略和容器拓扑 |

### 关键设计取舍

- **前缀亲和与负载均衡**。优先采用 `X-Session-Id`。缺省时对模型、工具定义、系统消息及首条用户消息的前 256 字节计算指纹。每节点 150 个虚拟点，优先选择同一节点，遇到过载或熔断则顺延。支持 `prefix_hash`、`round_robin` 和 `least_conn`。
- **流式故障边界**。首个有效数据块之前允许换源，最多尝试三个节点。开始输出后发生中断会发送错误帧，避免拼接两份回答。缓存只回填已完整结束的普通文本流。
- **用量结算**。准入时预扣估算输入和最多 2048 个输出 token。结束后按上游 usage 多退少补。缺少 usage 时按可见内容估算。会话预算依赖调用方传递稳定的会话 ID，实际输出超过预留时可能超出余额。SSE 租约有效期 60 秒，每 20 秒续租。
- **工具治理**。发现阶段裁剪列表，执行阶段再次鉴权，拒绝规则优先。单上游可用 `flat: true` 保留原名，多上游用 `flat: false` 和 `erp__part_search` 形式的完整名称。审计数据递归脱敏，租户可用 `inline: true` 同时遮盖返回内容。正则规则无法覆盖所有敏感信息。
- **故障时的取舍**。Redis 默认故障关闭，开启 `failopen` 会放行无法检查配额的请求。审计队列满或写入失败会递增 `agentgate_audit_dropped_total`，需要独立的财务对账机制。

## 接口与配置

| 接口 | 用途 |
| --- | --- |
| `POST /v1/chat/completions` | OpenAI 风格的 JSON 与 SSE 对话，演示模型为 chat |
| `POST /v1/embeddings` | 向量接口代理，演示模型 embed 返回固定测试向量 |
| `POST /mcp` | Streamable HTTP 的 JSON 请求响应模式 |
| `GET /mcp/sse` · `POST /mcp/messages` | 旧版 SSE 连接与消息提交 |
| `GET /admin/config` · `PUT /admin/config` | 管理令牌鉴权，读取或全量替换配置 |
| `GET /health` · `GET /metrics` | 进程健康与 Prometheus 指标 |

首次启动从 YAML 初始化，随后优先使用 PostgreSQL 中的配置。管理员可 GET 当前 JSON，编辑后 PUT 回原地址。服务先校验并持久化新配置，再原子替换进程内快照。多副本部署需要额外的配置变更广播。

演示凭据 `demo-reader`、`demo-writer`、`local-admin` 和数据库口令均为公开测试值。Compose 端口绑定本机。接入付费模型前请更换全部演示凭据，限制管理端点和监控端点的访问范围。

1. 由部署环境向网关注入 `AG_ADMIN` 和以 `AG_UPSTREAM_` 开头的供应商密钥变量。Docker Compose 用户需要在私有覆盖配置中显式传入变量。
2. 在节点上填写 API 基址和 `keyenv` 环境变量名称，可用 `model` 重写上游模型名。将逻辑模型映射到有序节点池，例如 `[[primary1, primary2], [backup]]`。示例价格为每 token 的微美元数。
3. 给调用方单独生成虚拟密钥，在租户 `hash` 里仅保存 SHA-256 小写十六进制摘要。用 `models`、`allow`、`deny` 收紧访问范围。真实密钥、个人配置和运行日志请保存在仓库之外。

## 可选组件

### L2 语义缓存

```bash
export AG_EMBEDDING_URL=http://embedding:8091/v1/embeddings
docker compose --profile semantic build embedding
docker compose --profile semantic up -d --wait
```

首次构建下载带校验和的多语种 MiniLM 量化模型。给上面的对话请求加上 `X-Cache-Policy: semantic`，依次询问“什么是安全库存？”和“请问什么是安全库存？”。第二次响应可见 `HIT-SEMANTIC`。

L1 优先。L2 仅处理显式启用、温度为 0 且符合规则的单轮公共 FAQ，可带一条系统消息。默认余弦阈值为 0.95，每个租户和生成配置范围最多缓存 64 条，默认 TTL 为 300 秒。向量服务不可用时直接请求推理节点。涉及个人、实时数据或写操作时应显式设置 `X-Cache-Control: bypass`。

### 监控

```bash
docker compose --profile monitor up -d
```

访问 [Grafana](http://127.0.0.1:13000/d/agentgate) 和 [Prometheus](http://127.0.0.1:19090/targets)。Grafana 首次登录使用本地默认 admin / admin。设置 `OTEL_EXPORTER_OTLP_ENDPOINT` 可向 OTLP HTTP 收集器导出链路。

## 运行实验

```bash
docker compose exec gateway bench -mode ab -sessions 60 -turns 8 -c 20
docker compose exec gateway bench -mode fault
docker compose exec gateway bench -mode steady -c 1000
docker compose exec gateway bench -mode load -c 1000
docker compose exec gateway bench -mode json -c 20
```

bench 在独立进程中创建临时网关和四个 HTTP 模拟节点，共用 Compose 的 Redis 并使用独立租户。该进程的指标不会出现在常驻网关的 Grafana 面板上。模拟节点通过 LRU 与延迟函数模拟前缀复用，实验无需 GPU。

| 实验 | 一次本地测试或三轮 P99 中位数 |
| --- | --- |
| 60 个会话，每个 8 轮 | 轮询命中率 54.58%，前缀路由 86.25% |
| 同次实验的平均首块延迟 | 235.22 ms 降至 91.13 ms |
| 分批建立 1000 条 SSE 连接 | 网关首块前开销 P99 为 1.053 ms |
| 突发建立 1000 条 SSE 连接 | 网关首块前开销 P99 为 117.679 ms |

计时从进入 LLM 处理器开始，扣除上游尝试耗时，截止到准备写首块。突发场景尾延迟仍较高。[完整口径、原始数据和已知限制](BENCHMARK.md)

### 可选的 ERP 联调

[deploy/live_eval.py](deploy/live_eval.py) 使用外部 ERP 项目的业务用例和判定器。[deploy/live_tool.py](deploy/live_tool.py) 验证真实模型生成参数、网关调用 FastMCP、模型复述模拟 ERP 的查询结果。脚本依赖兼容的 ERP 源码、Python 环境和 DeepSeek 账户，运行产生 API 费用。独立网关、单元测试及仿真压测均可在本仓库完成。

完整业务评测首轮通过 35/36，未观察到审批前写入。该评测使用真实模型与模拟 ERP。独立的 MCP 联调覆盖只读查询。[逐项判定结果](reports/deepseek-first.json)

## 本地开发

使用 Go 1.25.5 或兼容版本。竞态检测需要可用的 C 编译器。

```bash
go test -race ./...
go vet ./...
go run ./cmd/bench -mode ab
```

未配置 `REDIS_ADDR` 时使用进程内 miniredis。未配置 `DATABASE_URL` 时配置驻内存，审计写入 debug 日志。直接运行 `go run ./cmd/agentgate` 时请用 `-config` 指定上游地址可达的本地 YAML，默认配置中的主机名依赖 Compose 网络。

可用以下命令停止演示并保留 PostgreSQL 数据卷。

```bash
docker compose --profile semantic --profile monitor down
```

## 许可证

[MIT](LICENSE) · 模型文件由可选镜像构建步骤从 [Hugging Face 模型仓库](https://huggingface.co/Xenova/paraphrase-multilingual-MiniLM-L12-v2) 获取，适用其各自许可。
