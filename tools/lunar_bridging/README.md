# Lunar Bridging（远程桥接器）

手机端远程连接本地服务器所需的桥接器。它在公网中转两端之间的加密消息，
让手机（Lunar Android）在不在同一局域网时，仍能访问运行在本地电脑上的
Lunar Harness 服务。

## 定位

- **桥接器，不是服务器本体**：这里只负责转发 WebSocket 消息，不运行模型、
  不执行业务逻辑，也不替代 `subsystem/lunar_harness` 的本地服务。
- **端到端加密中转**：中转只按密钥派生出的房间号路由消息，不持有密钥、
  看不到明文；消息体由两端自行加解密。
- **手机 ↔ 本地服务器**：本地 Harness 以 `server` 角色加入房间，手机端以
  `client` 角色加入同一房间，双方通过中转交换加密信封。

## 功能边界

| 做 | 不做 |
| --- | --- |
| 按房间转发加密信封 | 解析或存储业务明文 |
| 维护在线状态、断线重连补发 | 提供账号体系或权限管理 |
| 保活、房间过期回收 | 充当通用 VPN / 任意 TCP 隧道 |
| 提供桥接设置、状态查询与握手自测页 | 替代局域网直连或内网穿透工具 |

房间号由 `remote_bridge_key` 派生，中转地址由 `remote_bridge_url` 指定，
两者写在统一配置目录的 `local_data/config/remote.yaml` 中，本机与手机端
必须填写同一组值。

## 使用场景

1. 本地电脑运行 Lunar Harness（`Lunar_Harness.exe`）。
2. 在可公网访问的主机部署本桥接器（Node.js ≥ 20）。
3. 手机端填写桥接器地址与密钥后，即可通过房间与本地服务通信。
4. 同一局域网内可直连本地服务，无需经过桥接器。

## 运行

```sh
# 开发运行（默认监听 0.0.0.0:8000）
node server.js

# 指定端口
PORT=9000 node server.js
```

`http://<host>:<port>/` 提供桥接控制台，可查询服务状态、房间在线情况与最新密文序号，并进行一次性 WebSocket 握手测试。完整能力介绍跳转至项目 Gitee 页面。

## 打包

```sh
./build.sh   # 产物输出到 dist/，包含 server.js、run.sh、package.json 与 public/
```

`run.sh` 从环境变量读取 `PORT`（缺省 8000）后启动中转服务。

## 目录

| 路径 | 说明 |
| --- | --- |
| `server.js` | HTTP 静态页 + WebSocket 加密信封中转 |
| `public/index.html` | 桥接设置、房间查询与握手测试控制台 |
| `build.sh` | 生成可部署的 `dist/` 目录 |
| `run.sh` | 生产启动入口（读取 `PORT`） |
