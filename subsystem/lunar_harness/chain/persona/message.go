package persona

import (
	"encoding/json"
	"io"
	"net/http"

	"LunarSubsystem/LunarHarness/engine/runmode"
)

// MessageBatchHandler 消息批量写入（POST /write/message）。
// 统一时序队列的唯一写入口：content 为文本/多模态内容数组，
// 视频/音频 URL 以 MediaUrlContent 内容项直接放入 messages。
func MessageBatchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "MessageBatch请求[ERROR] -> 不允许的请求方法", http.StatusMethodNotAllowed)
		return
	}
	if runmode.PureServerMode() {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(BatchResponse{
			Success: false,
			Error:   "纯服务器模式已开启，人格消息入口已暂停；请在控制台总览关闭纯服务器模式后重试",
		})
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "MessageBatch请求[ERROR] -> 读取请求体失败", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	var req MessageBatchRequest
	if err = json.Unmarshal(body, &req); err != nil {
		http.Error(w, "MessageBatch请求[ERROR] -> 解析请求体失败", http.StatusBadRequest)
		return
	}

	// 接收侧逐信封校验、落盘与清洗：无效信封单独丢弃并计数，不影响同条消息的其余内容
	prepared := prepareInboundMessages(req.Messages)
	EnqueueMessage(prepared.Messages...)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(BatchResponse{
		Success: true,
		Length:  UnreadCount(),
		Handles: prepared.Handles,
		Invalid: prepared.Invalid,
	})
}
