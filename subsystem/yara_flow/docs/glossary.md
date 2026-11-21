# 术语表

| 术语 | 说明 |
|------|------|
| VLM | Vision Language Model，视觉语言模型，用于图片内容识别 |
| vision_cache | 图片识别结果缓存表，存储图片哈希与 VLM 描述文本的映射 |
| vision_image_ref | 图片 URL→本地文件映射表，记录图片 URL 对应的已落盘文件，供插件复用缓存图片，程序重启后映射不丢失；文件被定时清理时同步清除对应记录 |
| 图片预处理 | 将原始图片归一化处理，包括 EXIF 方向修正、最小尺寸补齐、格式统一等 |
| 图片存储 | 下载的图片文件持久化到 `data/images/` 目录，以 SHA256 哈希命名 |
| 定时清理 | 定期清理过期图片文件和数据库记录，默认保留 7 天 |
| GIF 抽帧 | 从 GIF 动图中抽取不相似的关键帧，水平拼接成一张静态图供 VLM 识别 |
| EXIF 方向 | 图片文件头中记录的拍摄方向信息，手机拍摄的照片常需要旋转修正 |
| 最小尺寸补齐 | 当图片尺寸小于模型最小识别尺寸时，等比放大并使用白色背景 padding 到最小尺寸 |
| TimingGate | 门控/时序门，基于纯规则（关键词匹配/@提及/图片检测/冷却期/频率控制）评估是否适合插话回复 |
| 瞳影 (TongShadow) | 自画像管理功能：保存机器人自己的形象图与外貌描述，供识图工具判断图片中是不是自己（不做向量匹配） |
| Goja | Go 语言实现的 ECMAScript 5.1 引擎，YaraFlow 插件系统的 JS 运行时 |
| RRF | Reciprocal Rank Fusion，倒数排名融合算法，用于合并语义、FTS、原文三路记忆检索结果 |
| 多轮推理 | Planner 模型在决策超时预算内进行多轮 Function Calling（代码上限 16 轮，见 [plan_fc.go](../internal/processor/decision/plan_fc.go#L21)），决定直接回复、调用工具还是等待更多消息 |
| 熔断 | 三态机（Closed/Open/HalfOpen）保护机制，滑动窗口计数失败后自动切断对故障模型的调用 |
| 黑话学习 | 自动识别群聊中的未知词汇，通过 LLM 推断词义并记录到词典 |
| 群级串行 | 每个群独立串行处理消息，群间完全并行，消息不串不丢，2 小时无消息自动淘汰 |
| GroupProcessor | 群级消息调度器，每群独立 goroutine + 消息缓存，等待 2 秒安静期后批量处理 |
| PlanFC | Plan Function Calling，Planner 模型的决策模式，支持调用工具/等待/直接回复三种决策 |
| TSM | Topic Snapshot Memory，话题快照记忆；已下线，当前使用启发式印象召回（默认关闭） |
| singleflight | 并发去重模式；当前查询已不依赖它，旧 `QueryDeduplicator` 已下线 |
| SSE | Server-Sent Events，服务端推送技术，用于实时推送日志流、消息流、处理阶段状态到 Web 仪表盘 |
| FTS5 | SQLite 全文检索扩展，用于消息内容和知识库的全文搜索 |
| DLC | Downloadable Content，扩展模块，以独立子进程形式运行的可选功能模块 |
| LTP | Lunar Tool Package，月华智能体的工具包/前端页面标准，通过 metadata.json + tags 分类管理；当前插件引擎统一采用 **LTP9** 标准 |
| LTP9 | 当前 YaraFlow 使用的插件引擎标准：单层包结构（metadata.json 含 LTP9 标签 + execute.js 主脚本 + permissions.key 权限密钥 + config.yaml 配置 + data/ 数据目录），通过 `engine.*` API 与主程序交互 |
| execute.js | LTP9 插件主入口脚本，顶层代码在加载时执行，定义 onLoad/onUnload/onConfigUpdate 生命周期与组件注册 |
| permissions.key | LTP9 插件权限密钥文件，以 execute.js 代码哈希为密钥加密 allow-* 权限清单，权限变更后需重新生成 |
| engine.* | LTP9 引擎注入插件沙箱的全局 API 对象（config/file/image/llm/send/http/network/encoding/crypto/platform/time/sleep 等） |
| reconcile | LTP9 引擎的插件目录对账机制，周期扫描包目录指纹变化实现插件热加载/卸载 |