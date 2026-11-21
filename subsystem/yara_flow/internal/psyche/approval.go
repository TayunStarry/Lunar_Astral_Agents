package psyche

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"YaraFlow/internal/logger"
)

// sendFileApproval "发文件到群"待确认操作的载荷。
type sendFileApproval struct {
	GroupID  string `json:"group_id"`
	FilePath string `json:"file_path"`
	FileName string `json:"file_name"`
}

// RequestApproval 把一个不可逆操作放进待确认队列，返回待办 id。
// 她会在念头里记一句"得先问一声"，WebUI 心灵页会亮出这条待办。
func (w *Watcher) RequestApproval(op, detail, payload string) (int64, error) {
	detail = cleanText(detail, 200)
	id, err := w.store.AddPendingOp(op, detail, payload)
	if err != nil {
		return 0, err
	}
	w.addThought("intent", "有件不能反悔的事，先问问你："+cleanText(detail, 60))
	logger.Sugar.Infow("[心灵] 有操作等你确认", "op", op, "id", id, "detail", detail)
	return id, nil
}

// PendingOps 返回待确认操作；status 为空时返回全部。
func (w *Watcher) PendingOps(status string, limit int) ([]PendingOp, error) {
	return w.store.PendingOps(status, limit)
}

// ApprovePendingOp 批准或拒绝一条待办。批准后先执行，成功才把状态改成 approved。
func (w *Watcher) ApprovePendingOp(id int64, approve bool) error {
	op, err := w.store.PendingOpByID(id)
	if err != nil {
		return fmt.Errorf("找不到这条待办")
	}
	if op.Status != "pending" {
		return fmt.Errorf("这条待办已经处理过了")
	}

	if !approve {
		if err := w.store.ResolvePendingOp(id, "rejected"); err != nil {
			return err
		}
		w.addThought("reflection", "这件事你不太想让我做，那就算了："+cleanText(op.Detail, 50))
		return nil
	}

	if err := w.execApprovedOp(*op); err != nil {
		return err
	}
	if err := w.store.ResolvePendingOp(id, "approved"); err != nil {
		return err
	}
	w.addThought("reflection", "你点头了，我把这件事办了："+cleanText(op.Detail, 50))
	return nil
}

// execApprovedOp 执行批准后的操作。文件仍然只能从她自己家目录里发出去。
func (w *Watcher) execApprovedOp(op PendingOp) error {
	switch op.Op {
	case "send_file":
		var p sendFileApproval
		if err := json.Unmarshal([]byte(op.Payload), &p); err != nil {
			return fmt.Errorf("待办内容不完整")
		}
		groupID := strings.TrimSpace(p.GroupID)
		if groupID == "" || strings.HasPrefix(groupID, "private_") {
			return fmt.Errorf("这个会话不适合发文件")
		}

		w.stateMu.Lock()
		send := w.fileSendFn
		box := w.lifeSandbox
		w.stateMu.Unlock()
		if send == nil {
			return fmt.Errorf("现在没法发文件")
		}

		path := strings.TrimSpace(p.FilePath)
		if box != nil {
			// 只允许家目录里的文件：审批不等于绕过隐私边界。
			resolved, err := box.Resolve(path)
			if err != nil {
				return fmt.Errorf("这个文件不在她自己家里，不能发")
			}
			path = resolved
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			return fmt.Errorf("这个文件已经不在了")
		}
		name := strings.TrimSpace(p.FileName)
		if name == "" {
			name = info.Name()
		}
		if err := send(groupID, path, name); err != nil {
			return err
		}
		_, _ = w.insertAct(Act{
			Activity: "send_file", Target: groupID, Title: name, OK: true,
		})
		logger.Sugar.Infow("[心灵] 审批通过，文件已发群", "group", groupID, "file", name)
		return nil
	case "bilibili_comment":
		var p biliCommentApproval
		if err := json.Unmarshal([]byte(op.Payload), &p); err != nil {
			return fmt.Errorf("待办内容不完整")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		return w.postBiliCommentNow(ctx, p.AID, p.BVID, p.Title, 0, 0, p.Content, p.AtNameToMid, p.Test, 0)
	case "permanent_delete":
		// 这些能力还没落地，先只记录批准结果；等对应工具接上再执行。
		return nil
	default:
		return fmt.Errorf("不认识这种待办")
	}
}
