package storyboard

// persist_test.go 校验重启恢复：遗留的未完成任务导出分镜文案后放弃，其余保持原状态。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/internal/testenv"
)

// resetTasksForTest 清空包级任务表，避免用例之间互相影响。
func resetTasksForTest() {
	taskMu.Lock()
	tasks = make(map[string]*taskState)
	taskOrder = nil
	taskMu.Unlock()
}

// writePersistedTasks 把落盘记录写到隔离目录。
func writePersistedTasks(t *testing.T, dir string, version int, records ...json.RawMessage) {
	t.Helper()
	raw, err := json.Marshal(persistedTasks{Version: version, Tasks: records})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, filepath.FromSlash(storyboardTasksFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustRaw(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestRecoverAbandonsUnfinishedTask 绘制阶段重启后不再续跑：导出分镜文案并标记放弃。
func TestRecoverAbandonsUnfinishedTask(t *testing.T) {
	dir := testenv.Isolate(t)
	resetTasksForTest()
	t.Cleanup(resetTasksForTest)

	plan := persistedPlan{Title: "雨夜", Shots: []persistedShot{
		{Index: 1, Scene: "门口", Narration: "a", Prompt: "p1"},
		{Index: 2, Scene: "灯下", Narration: "b", Prompt: "p2"},
		{Index: 3, Scene: "街头", Narration: "c", Prompt: "p3"},
	}}
	// 前两镜画面与配音都已完成，第三镜尚未合成。
	shots := []ShotView{
		{Index: 1, Scene: "门口", Status: shotPainted, Handle: "@I.001", VoiceStatus: voiceReady, VoiceDurationMs: 2400},
		{Index: 2, Scene: "灯下", Status: shotPainted, Handle: "@I.002", VoiceStatus: voiceReady, VoiceDurationMs: 2600},
		{Index: 3, Scene: "街头", Status: shotPlanned},
	}
	record := persistedTask{
		View: TaskView{
			TaskID:    "sb-1",
			Status:    statusPainting,
			Stage:     "正在绘制第 3 / 3 镜",
			Progress:  50,
			CreatedAt: time.Now().Format(time.RFC3339),
		},
		Request:      SubmitRequest{Text: "故事"},
		Stage:        stagePainting,
		Story:        "故事",
		Plan:         plan,
		Shots:        shots,
		NextShot:     1,
		OutputFolder: "雨夜",
	}
	writePersistedTasks(t, dir, 2, mustRaw(t, record))

	RecoverInterrupted()

	taskMu.Lock()
	state, ok := tasks["sb-1"]
	taskMu.Unlock()
	if !ok {
		t.Fatal("任务应被恢复并标记放弃")
	}
	if state.stage != stageDone || !state.canceled {
		t.Fatalf("任务应标记放弃，实际阶段 %s / canceled=%v", state.stage, state.canceled)
	}
	if state.view.Status != statusCanceled {
		t.Fatalf("对外状态应为 canceled，实际 %s", state.view.Status)
	}
	if HasWork() {
		t.Fatal("放弃的任务不应参与调度")
	}

	exported := filepath.Join(dir, "documents", safeFileName("雨夜"), "sb-1"+abandonDocSuffix)
	raw, err := os.ReadFile(exported)
	if err != nil {
		t.Fatalf("分镜文案应已导出: %v", err)
	}
	text := string(raw)
	for _, want := range []string{"雨夜", "门口", "街头", "画面：p3"} {
		if !strings.Contains(text, want) {
			t.Fatalf("导出内容缺少 %q：\n%s", want, text)
		}
	}

	// 放弃写在落盘的 Canceled 字段上：再次启动应走「已取消」分支，不被再次拉起。
	resetTasksForTest()
	RecoverInterrupted()
	taskMu.Lock()
	state, ok = tasks["sb-1"]
	taskMu.Unlock()
	if !ok || !state.canceled || HasWork() {
		t.Fatal("再次启动不应把放弃的任务重新拉起")
	}
}

// TestRecoverKeepsCompletedTask 已完成任务原样恢复，不重新执行。
func TestRecoverKeepsCompletedTask(t *testing.T) {
	dir := testenv.Isolate(t)
	resetTasksForTest()
	t.Cleanup(resetTasksForTest)

	record := persistedTask{
		View:  TaskView{TaskID: "sb-done", Status: statusCompleted, Progress: 100},
		Stage: stageDone,
	}
	writePersistedTasks(t, dir, 2, mustRaw(t, record))

	RecoverInterrupted()

	taskMu.Lock()
	state, ok := tasks["sb-done"]
	taskMu.Unlock()
	if !ok || state.stage != stageDone || state.view.Status != statusCompleted {
		t.Fatalf("已完成任务应原样恢复，实际 %+v", state)
	}
	if HasWork() {
		t.Fatal("已完成任务不应参与调度")
	}
}

// TestRecoverKeepsPausedTask 暂停任务恢复后仍保持暂停，不自动推进。
func TestRecoverKeepsPausedTask(t *testing.T) {
	dir := testenv.Isolate(t)
	resetTasksForTest()
	t.Cleanup(resetTasksForTest)

	record := persistedTask{
		View:    TaskView{TaskID: "sb-paused", Status: statusPaused},
		Stage:   stageResearching,
		Story:   "故事",
		Paused:  true,
		Request: SubmitRequest{Text: "故事"},
	}
	writePersistedTasks(t, dir, 2, mustRaw(t, record))

	RecoverInterrupted()

	taskMu.Lock()
	state, ok := tasks["sb-paused"]
	taskMu.Unlock()
	if !ok || !state.paused || state.view.Status != statusPaused {
		t.Fatalf("暂停任务应保持暂停，实际 %+v", state)
	}
	if HasWork() {
		t.Fatal("暂停任务不应自动推进")
	}
}
