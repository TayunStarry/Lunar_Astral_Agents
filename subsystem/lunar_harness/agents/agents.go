// Package agents 收纳全部智能体：通常一个智能体一个子包，模型推理只允许从这里发起。
//
// 子包一般按 type.go（导出类型）、variable.go（AgentID / 角色 / 超时 / 轮次上限）、
// agent.go（唯一的模型入口）、catalog.go（工具注册与工具目录）组织。新增智能体还须
// 把 AgentID 与显示名登记到 protocol/agentinfo，并在 app/tui_hooks.go 的
// buildToolCatalog 挂上，否则推理实况里看不到它、控制台也看不到它的工具目录。
//
// 有三个子包不是智能体，只提供原子能力：FileSupport（文件版本存储）、
// ArchiveOps（归档写操作）、FileEditor（文档库读写与项目运行）。
// 工具型智能体共用的工具推理循环在 agents/file 族根（package file 的 loop.go），
// 由各智能体包声明自己的 AgentID、角色、提示词与工具后调用。
//
// 硬边界：全仓只有 protocol/agentbase 能发起推理，请求组装、流式解析、tool_calls
// 分片聚合、重试、超时与推理实况都在那里。chain/、engine/、server/、
// executors/ 不得自行拼模型请求、解析流式输出或持有 StreamRequest；链只做编排，
// 需要模型能力时调用本目录的智能体，引擎侧只能声明函数钩子由装配层注入。
//
// 逐条目录的权威来源：
//   - 智能体分层与职责：local_data/references/dev/09-调度与智能体分层.md
//   - 智能体 ID 与显示名：protocol/agentinfo
//   - 边界自查命令与新增智能体清单：.trae/rules/agent-chain-boundary.md
//
// 跨多个智能体的流程编排不在本目录：调度只有 chain/persona 一条链（Tick、批次、
// 人格回合、统一输出），chain/life 只做固定维护、空闲唤醒与 B 站消息投递。
// 观影、检索、演绎、桌面、论坛的编排分别在各智能体包内（Watch、Search、Storyboard、
// desktop、MutualForum），由人格工具或既有编排调用。页面注入型智能体脚本
// （Mini-LTP / Self-LTP / SharedInput）由 server/ltpxhost 经 go:embed 内嵌在
// scripts/*.js 中单独下发，源码与下发方同包，随二进制一起发布。
package agents
