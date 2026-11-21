## 框架定位：Lunar Harness Flash

`Lunar Harness` 是本项目当前的组织框架名；`Flash` 是框架的设计取向——简单、快速、轻量。

Flash 的核心是在有限的显存与上下文预算下做取舍：优先保证记忆质量与功能覆盖，**允许牺牲前缀缓存命中率**。为了让记忆、人格状态、工具结果、路径快照这类高价值内容进入有限空间，前缀会频繁变化，缓存复用被打断；代价是重复 prefill 与首 token 变慢，收益是上下文里放的是当下最有用的信息，而不是为了缓存常驻的无关内容。

它对设计取舍的约束：

- **上下文预算**：按需注入，不把整库记忆、全部历史或完整大文件一次性塞进上下文。
- **避免冗余注入**：同一资料只保留一个句柄；检索结果先去重再交给模型。
- **按需加载**：大文档先给目录与摘要，需要时定向读取；工具结果有长度上限。
- **缓存口径**：不以缓存命中率高低判断设计优劣；只写「以缓存命中率换取上下文有效密度」。

## 硬性架构约定

### 智能体与链边界

只有 `protocol/agentbase` 能发起模型推理；`chain/`、`engine/`、`server/`、`executors/` 一律不得自行构造模型请求、解析流式输出或持有 `StreamRequest`。链只负责编排与调用智能体。完整约束、自查命令、新增链/智能体清单与豁免清单见 `.trae/rules/agent-chain-boundary.md`。

### 截断、记忆与版本迁移

以下四条为强制约束，完整判据与自查提示见 `.trae/rules/development-constraints.md`：

1. **文本截断**：默认禁止未经授权的截断；承担信息传递功能的文本必须完整整条传输，不得自行决定截断长度。仅平台/协议硬限制可在对外发布出口处限制并注明依据。
2. **生活系统记忆**：跨轮次记忆优先写统一记忆库（`engine/memory`），按链路分组，条目用 `ContextRecord` 记录时间/来源/对象/动作/正文/结果/链接，运行时消息用 `engine/activity` 出标题；禁止链内自建消息历史、摘要缓存或记忆 JSON。仅文件路径、句柄、任务断点、队列游标等操作性状态可自定义存储。细则见 `.trae/rules/life-chain-memory.md`。
3. **旧数据迁移**：默认只允许一次性外部脚本执行，脚本不入仓库、不进启动流程；主代码严禁旧版兼容分支、补列、字段别名与迁移开关。用户未明确要求前，宁可丢失旧版数据，也不保留旧版兼容。
4. **升级方向**：必须「旧版代码适配新版逻辑」，严禁新代码迁就旧版实现；不保留历史包袱、废弃分支、双写双读与版本嗅探。

## Agent skills

### Issue tracker

Issues tracked as local markdown files under `.scratch/`. See `local_data/references/issue-tracker.md`.

### Triage labels

Default label vocabulary (needs-triage / needs-info / ready-for-agent / ready-for-human / wontfix). See `local_data/references/triage-labels.md`.

### Domain docs

领域术语与架构决策的约定见 `local_data/references/domain.md`。
