package app

import (
	"context"
	"net/http"
	"time"

	"LunarSubsystem/LunarHarness/agents/Crystal"
	"LunarSubsystem/LunarHarness/clients"
	"LunarSubsystem/LunarHarness/engine/avatar"
	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/console/logger"
	"LunarSubsystem/LunarHarness/engine/knowledge"
	"LunarSubsystem/LunarHarness/engine/memory"
	"LunarSubsystem/LunarHarness/engine/resource"
	"LunarSubsystem/LunarHarness/protocol/ltpx"
	"LunarSubsystem/LunarHarness/server/ltpxhost"
)

// assembleCrystal 装配琉璃人格格：知识库/记忆库、LTPX 协调与前端总线消费。
func assembleCrystal() error {
	// ==== 头像映射与头像图（config/user.yaml 的 avatars 段 + avatars/ 专用目录） ====
	// 必须先于句柄库 GC：把映射里遗留的内容仓库头像图迁出可回收范围，
	// 否则启动结算可能把它们当成无引用媒体清退。
	if err := avatar.EnsureReady(); err != nil {
		logger.Warn("LunarHarness", "头像映射初始化失败: %v (不影响服务启动)", err)
	}

	// ==== 统一句柄库（SQLite handles.db：URL 主表 / 六类句柄 / 段落 / 缓存） ====
	// 必须先于月华智能体运行时启动：入库层在人格回合里即被调用。
	if err := resource.Init(config.ArchiveDBPath); err != nil {
		logger.Warn("LunarHarness", "统一句柄库初始化失败: %v (不影响服务启动)", err)
	}

	// ==== 知识库（SQLite，仅用户/插件自建表） ====
	if err := knowledge.InitKnowledge(config.KnowledgeDBPath); err != nil {
		logger.Warn("LunarHarness", "知识库初始化失败: %v (不影响服务启动)", err)
	}

	// ==== 领域数据库（text / character） ====
	// 句柄相关数据全部落在 handles.db；这里只建剩余领域库并提前暴露打开失败。
	if err := knowledge.Init(); err != nil {
		logger.Warn("LunarHarness", "领域数据库初始化存在失败项: %v", err)
	}

	// ==== 记忆库存储目录（仅准备本地存储结构，不产生网络请求） ====
	memory.Init(config.MemoryDBDir)

	// ==== 记忆库实例与默认分组（与月华 JS agent 行为对齐） ====
	initMemoryDatabase()

	// ==== LTPX 协调：注入进程内实现，月华侧直接调用 ====
	ltpx.SetBroker(ltpxhost.NewBroker())
	// 扩展应用清单在启动时一次固定：工具声明与 type 枚举之后不再随包增删变化，
	// 保证琉璃的提示词与工具 Schema 稳定、引擎 KV 前缀快照可持续命中。
	Crystal.FreezePrograms()

	return nil
}

// initMemoryDatabase 初始化记忆库实例并执行一次启动布局迁移。
// 模型配置与月华共用 config/general.yaml 的 agent 分组；失败仅告警，不阻断服务启动。
func initMemoryDatabase() {
	if err := memory.EnsureReady(); err != nil {
		logger.Warn("LunarHarness", "记忆库初始化失败: %v", err)
		return
	}

	// 启动时自动全量重建旧数据：store-all / c-* 一次性迁移到用户名目录。
	// 幂等：标记文件存在时直接返回 AlreadyDone；失败只告警，不影响服务启动。
	report, err := memory.MigrateLegacy()
	if err != nil {
		logger.Warn("LunarHarness", "记忆库自动升级失败（旧数据保持原样）: %v", err)
		return
	}
	if report.AlreadyDone {
		logger.Info("LunarHarness", "记忆库已是新版布局（v%d，%d 条记录）", report.Version, report.RecordCount)
	} else {
		logger.Info("LunarHarness", "记忆库全量重建完成：v%d，迁移 %d 条，分区 %v",
			report.Version, report.RecordCount, report.Partitions)
	}

	// 向量校验放到后台：个别记录缺向量时只补那几条，且嵌入服务慢/不可用也不会卡住启动。
	go refreshMemoryEmbeddings()
}

// refreshMemoryEmbeddings 后台校验记忆库向量，失败只告警，下次启动重试。
func refreshMemoryEmbeddings() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	rebuilt, err := memory.EnsureEmbeddingFresh(ctx)
	if err != nil {
		logger.Warn("LunarHarness", "记忆库向量校验未完成（下次启动重试）: %v", err)
		return
	}
	if rebuilt {
		logger.Info("LunarHarness", "记忆库向量校验完成")
	}
}

// crystalStaticRoot 琉璃桌面的静态资源根（clients/crystal 子树，含 file-runner 编辑运行等内置子页）
func crystalStaticRoot() http.FileSystem {
	return clients.CrystalFS()
}
