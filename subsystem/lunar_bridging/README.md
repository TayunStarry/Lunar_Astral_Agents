# Lunar Bridging（远端中继数据面）

手机端远程访问本地 Lunar Harness 所需的端到端加密中继。它只按密钥派生出的
房间号转发加密信封，不持有密钥、不读取正文；控制台、监管、监控与统计由
YaraFlowServer 统一承载（`/relay` 与后台中继面板）。

## 职责边界

| 做 | 不做 |
| --- | --- |
| WebSocket / 长轮询双通道转发加密信封 | 解析或存储业务明文 |
| 房间在线态、消息序号、有限回放补发 | 账号体系、权限系统 |
| 全量指标、时序桶、事件环形缓冲 | 页面渲染（由 YaraFlowServer 提供） |
| 进程级限流、背压保护、慢客户端剔除 | 通用 TCP 隧道 / 内网穿透 |
| 受控内部接口 `/internal/*` 供监管采样 | 公网暴露管理接口 |

## 运行

```sh
node server.js                              # 默认 0.0.0.0:8000
PORT=9000 RELAY_ADMIN_TOKEN=xxx node server.js
npm test                                    # 协议 / 限流 / 稳定性测试（node --test）
```

`http://<host>:<port>/` 在配置 `RELAY_CONSOLE_URL` 时 302 跳转到
YaraFlowServer 中继控制台；未配置时输出一屏式运行状态页（无滚动条）。
`GET /healthz` 为轻量存活探针。

## 环境变量

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `HOST` / `PORT` | `0.0.0.0` / `8000` | 监听地址与端口 |
| `RELAY_ADMIN_TOKEN` | 空 | `/internal/*` 访问令牌；留空时内部接口返回 503（监管不可用） |
| `RELAY_INSTANCE_NAME` | 主机名 | 实例显示名 |
| `RELAY_CONSOLE_URL` | 空 | 根路径 302 跳转地址，如 `https://example.com/relay` |
| `RELAY_PUBLIC_URL` | 空 | 对外基地址（仅配置回显） |
| `RELAY_STATE_FILE` | 空 | 指标快照文件（临时文件 + rename 原子写入），重启后延续累计计数 |
| `RELAY_STATE_SAVE_MS` | `30000` | 状态快照间隔 |
| `RELAY_MAX_ROOMS` | `500` | 房间总数上限 |
| `RELAY_MAX_PEERS` | `2000` | 全局在线对端上限 |
| `RELAY_MAX_PEERS_PER_ROOM` | `8` | 单房间对端上限 |
| `RELAY_MAX_WS_CONNECTIONS` | `2000` | WebSocket 连接上限 |
| `RELAY_BUFFER_LIMIT` | `200` | 每房间回放缓冲条数 |
| `RELAY_ROOM_TTL_MS` | `600000` | 空房间闲置回收时间 |
| `RELAY_JOIN_TIMEOUT_MS` | `10000` | 建连后必须完成 join 的时限 |
| `RELAY_MAX_ENVELOPE_CHARS` | `409600` | 信封 `env` 字段最大长度 |
| `RELAY_MAX_FRAME_BYTES` | `614400` | 单帧 / 重组消息上限（超出 1009） |
| `RELAY_HTTP_RATE_LIMIT` | `1800` | 每 IP 每分钟 HTTP 请求上限 |
| `RELAY_SEND_RATE_LIMIT` | `900` | 每 IP 每分钟 `/relay/send` 上限 |
| `RELAY_WS_RATE_LIMIT` | `900` | 每连接每分钟 WS 消息上限（join 不计） |
| `RELAY_WS_JOIN_RATE_LIMIT` | `180` | 每 IP 每分钟 WS 加入尝试上限 |
| `RELAY_RATE_WINDOW_MS` | `60000` | 限流窗口 |
| `RELAY_SLOW_CLIENT_BYTES` | `4194304` | 写缓冲阈值，超过以 1013 关闭慢客户端 |
| `RELAY_KEEPALIVE_MS` / `RELAY_PONG_TIMEOUT_MS` | `25000` / `75000` | 心跳与超时 |
| `RELAY_SWEEP_MS` | `60000` | 回收器周期 |
| `RELAY_EVENT_LIMIT` | `240` | 事件环形缓冲上限 |
| `RELAY_MAX_POLL_WAIT_MS` | `25000` | 长轮询最大挂起时间 |

## 公开数据面（兼容既有协议）

| 端点 | 说明 |
| --- | --- |
| `GET /api/ping` | 存活与概要：版本、实例、房间 / 在线数、累计消息 / 错误 / 加入数 |
| `POST /relay/send` | `{room, envelope}` → `{ok, seq}`；校验失败返回 400 与具体错误码 |
| `GET /relay/poll?room=&since=&wait=` | 长轮询拉取 `seq > since` 的消息；超时返回 `messages: []` |
| `GET /relay/status?room=` | 房间在线态 `{server, client}`、当前序号、缓冲与等待者数量（不创建空房间） |
| `GET /relay/ws` | WebSocket 升级入口 |

WebSocket 文本帧（JSON）：

- `join {room, role: server|client}` → `joined {room, seq, online}`；对端收到 `peer {role, online}`
- `msg {envelope}` → 转发 `msg {seq, envelope}` 给同房间其他对端与长轮询等待者
- `resume {since}` → `replay {seq, messages}`
- `ping` → `pong {ts}`；错误 → `error {error}`

信封校验：`v=1`、`room` 一致、`from` 与角色一致、`id`（8–64）、`ts`（数字）、
`iv`（8–32）、`env`（16–`RELAY_MAX_ENVELOPE_CHARS`）。客户端帧必须掩码；
支持分片重组；关闭码：1000 正常 / 1001 心跳超时或关停 / 1002 协议错误 /
1003 非文本 / 1007 非法 JSON / 1008 加入或限流 / 1009 过大 / 1013 容量或慢客户端 / 4001 被监管清退。

## 内部监管接口（`/internal/*`）

需要 `x-relay-token: <RELAY_ADMIN_TOKEN>`（或 `Authorization: Bearer`）。
未配置令牌返回 503，令牌错误返回 401。

| 端点 | 说明 |
| --- | --- |
| `GET /internal/health` | 进程心跳：版本、pid、内存、运行时长、房间 / 对端 / 等待者 |
| `GET /internal/overview` | 全量 totals、拒绝原因分布、60 秒吞吐桶、60 分钟桶、在线态、内存、限制配置 |
| `GET /internal/rooms?limit=&offset=` | 房间明细：在线角色、序号、消息数、字节、缓冲、等待者、活跃时间 |
| `GET /internal/events?since=&limit=` | 增量事件（加入 / 离开 / 拒绝 / 限流 / 房间回收 / 慢客户端等） |
| `GET /internal/config` | 限制参数与版本 |
| `POST /internal/rooms/kick` | `{room}` → 清退房间并返回数量 |

## 打包与测试

```sh
./build.sh          # dist/：server.js、run.sh、package.json、README.md
npm test            # tests/relay.test.mjs
```

## 目录

| 路径 | 说明 |
| --- | --- |
| `server.js` | 中继数据面（HTTP、WebSocket、长轮询、指标、内部接口） |
| `tests/relay.test.mjs` | 协议、限流、内部接口、持久化与并发压测 |
| `build.sh` / `run.sh` | 生成可部署目录 / 生产启动入口 |