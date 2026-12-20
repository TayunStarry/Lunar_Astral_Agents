# Issue tracker: Local Markdown

本项目的需求、规格与任务清单都以 markdown 形式放在 `environment/test/specs/`，不接入 GitHub Issues。`environment/test/` 是项目所有非正式流程、非 Python 的各类脚本的统一存放目录，整体不纳入版本追踪。

## 目录约定

- 一个主题一个目录：`environment/test/specs/<YYYYMMDD>-<slug>/`
- 规格：`environment/test/specs/<YYYYMMDD>-<slug>/spec.md`，从「目标」写起，必须包含「已确认的用户决策」与「已核实的引用关系（改动面）」两节
- 任务：`environment/test/specs/<YYYYMMDD>-<slug>/tasks.md`，按 `01-<slug>` 编号，可勾选
- 状态：每个 `spec.md` 顶部写一行 `Status: <标签>`，标签取值见 [triage-labels.md](triage-labels.md)
- 讨论：追加到文件末尾 `## 讨论` 下，按时间倒序，保留结论而不是过程流水

## 一次性产物

项目所有非正式流程、非 Python 的各类脚本（测试探针、调试与批处理脚本、临时开发脚本、截图、日志与临时跑批数据）统一放 `environment/test/`，具体探针放 `environment/test/probes/<probe>/`，不需要写成 issue，也不要提交进仓库文档。脚本语言遵守项目约定：Go / PowerShell / JavaScript / C++；`environment/test/` 禁止 Python，Python 仅允许存在于 `environment/training/`。

## 当技能说「发布到 issue tracker」

新建 `environment/test/specs/<YYYYMMDD>-<slug>/spec.md`（目录不存在就创建），首行写 `Status:`，正文补齐目标、用户决策、改动面三节。任务拆分写同目录 `tasks.md`。

## 当技能说「取回相关工单」

按引用路径直接读该文件；用户通常会给出路径或主题名。主题名对应 `specs/` 下的目录名。
