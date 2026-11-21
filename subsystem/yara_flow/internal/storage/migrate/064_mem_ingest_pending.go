package migrate

// 064 新建异步抽取积压表 mem_ingest_pending。
// 入队前先落盘，队列满/进程重启后从这里重投；漏了多少条可直接计数审计。
func init() {
	Register(Migration{
		Version:     64,
		Description: "新建 mem_ingest_pending 异步抽取积压表，队列满/重启后可恢复",
		Up:          applyMemIngestPendingSchema,
	})
}
