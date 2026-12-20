# Domain Docs

本文件说明：在本仓库里探索代码前该读什么领域文档，以及写输出时该用哪套术语。

## 探索前先读

| 想知道什么 | 读哪里 |
|------------|--------|
| 系统能做什么、一次输入怎么走完 | [系统阅读指南](../../local_data/references/README.md) 的能力地图 |
| 单链与人格回合、智能体分层、工具注册 | [09 调度与智能体分层](../../local_data/references/dev/09-调度与智能体分层.md) |
| 扩展包、扩展包标签、外部工具边界 | [07 外部工具与扩展包](../../local_data/references/dev/07-外部工具与扩展包.md) |
| 端口、模型配置、安全边界 | [11 运行配置与构建部署](../../local_data/references/dev/11-运行配置与构建部署.md) |
| 智能体、链、模型调用与推理端点边界 | [agent-chain-boundary.md](../../.trae/rules/agent-chain-boundary.md) |
| Go 文件组织、HTTP 端点、日志与测试 | [backend-development-guide.md](../../.trae/rules/backend-development-guide.md) |
| 前端技术栈、页面结构、设计系统与通信 | [frontend-development-guide.md](../../.trae/rules/frontend-development-guide.md) |
| 提示词命名、占位符与内容边界 | [prompt-authoring.md](../../.trae/rules/prompt-authoring.md) |
| 截断、记忆存储、版本迁移、语言与依赖 | [development-constraints.md](../../.trae/rules/development-constraints.md) |
| 记忆写入、窗口轮转与运行时消息 | [life-chain-memory.md](../../.trae/rules/life-chain-memory.md) |
| 生活事件触发、概率、话题延续与饭点槽位 | [life-events.md](../../.trae/rules/life-events.md) |
| 提交信息风格、分组提交与推送边界 | [git-commit-message.md](../../.trae/rules/git-commit-message.md) |

本仓库**没有** `CONTEXT.md` / `CONTEXT-MAP.md` / `docs/adr/`，不要为了「补全结构」而新建它们。要看设计依据，去 [系统阅读指南](../../local_data/references/README.md) 的对应篇章。

## 架构决策记在哪里

- 已确认的方案与改动面：`environment/test/specs/<日期>-<主题>/spec.md`（含「已确认的用户决策」段）
- 代码级硬约束：`.trae/rules/`，与提案冲突时以规则为准，并在提案里显式写出冲突点

## 术语约定

输出（issue 标题、重构提案、假设、测试名）必须使用项目既有词汇，不要换同义词：

- **智能体 / 链 / 执行体**：分别对应 `agents/`、`chain/`、`executors/`，不要混用「模块」「任务」泛指
- **月华 / 琉璃**：两个共用实现的人格智能体（`dialogue` / `crystal`），共用同一份历史与远期记忆，系统提示词、工具清单、心情、发言前缀与音色按人格切换；不要把琉璃写成月华的下位、工具或附属面板
- **资源句柄**：形如 `@I.003`、`@D.012|§4` 的引用文法（类型码 + 三位序号，可带章节或行区间锚点），不要写成「资源 ID」
- **扩展包标签**：`Zero-LTP` / `Node-LTP` / `Mini-LTP` / `Self-LTP` / `LTP9` / `DeepSeek` / `DeepDemos`，顺序与 [07 外部工具与扩展包](../../local_data/references/dev/07-外部工具与扩展包.md) 的标签表一致

术语表入口在 [开发文档 术语表](../../local_data/references/dev/README.md#术语表)；用户向名词解释在 [配置参考 术语表](../../local_data/references/附录-配置参考.md#术语表)。要用的概念不在表里时：先确认它是否真是项目语言；确实缺失就记在 `environment/test/specs/` 对应主题的讨论里，再补进术语表。
