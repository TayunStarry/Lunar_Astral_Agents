package avatar

// store_test.go 头像映射的读写契约：缺失文件按空表、损坏文件备份后继续、
// 并发写入不丢条目。

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// useTempLocalData 把 local_data 指到临时目录，并清空目录覆盖，返回根目录。
func useTempLocalData(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	oldLocalDir, oldOverride := config.LocalDir, dirOverride
	config.LocalDir, dirOverride = base, ""
	t.Cleanup(func() {
		config.LocalDir, dirOverride = oldLocalDir, oldOverride
	})
	return base
}

func TestMissingFileIsEmpty(t *testing.T) {
	useTempLocalData(t)
	avatars, err := List()
	if err != nil {
		t.Fatalf("读取缺失文件应返回空表，实际错误: %v", err)
	}
	if len(avatars) != 0 {
		t.Fatalf("缺失文件应返回空表，实际 %d 条", len(avatars))
	}
	if _, err := os.Stat(Path()); !os.IsNotExist(err) {
		t.Fatalf("只读操作不应创建映射文件")
	}
}

func TestRoundTrip(t *testing.T) {
	useTempLocalData(t)
	if err := EnsureReady(); err != nil {
		t.Fatalf("初始化配置目录失败: %v", err)
	}
	if err := Set("月华", "/file/read/multimedia/avatar-lunar.jpg"); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := Set("琉璃", "https://example.com/crystal.png"); err != nil {
		t.Fatalf("写入失败: %v", err)
	}

	raw, err := os.ReadFile(Path())
	if err != nil {
		t.Fatalf("映射文件未落盘: %v", err)
	}
	jsonData, err := config.YAMLToJSON(raw)
	if err != nil {
		t.Fatalf("映射文件不是合法 YAML: %v", err)
	}
	var book Book
	if err := json.Unmarshal(jsonData, &book); err != nil {
		t.Fatalf("映射文件结构不正确: %v", err)
	}
	if book.Version != BookVersion || book.UpdatedAt <= 0 {
		t.Fatalf("映射文件缺少版本或时间戳: %+v", book)
	}
	if book.Avatars["月华"] != "/file/read/multimedia/avatar-lunar.jpg" {
		t.Fatalf("映射内容不符: %+v", book.Avatars)
	}

	avatars, err := List()
	if err != nil || len(avatars) != 2 {
		t.Fatalf("读取不符: %+v, %v", avatars, err)
	}
	if err := Remove("月华"); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	avatars, err = List()
	if err != nil {
		t.Fatalf("删除后读取失败: %v", err)
	}
	if _, ok := avatars["月华"]; ok || len(avatars) != 1 {
		t.Fatalf("删除后映射不符: %+v", avatars)
	}
}

func TestCorruptFileQuarantined(t *testing.T) {
	useTempLocalData(t)
	if err := EnsureReady(); err != nil {
		t.Fatalf("初始化配置目录失败: %v", err)
	}
	if err := os.WriteFile(Path(), []byte("{ 这不是 JSON"), 0644); err != nil {
		t.Fatalf("写入损坏文件失败: %v", err)
	}
	avatars, err := List()
	if err != nil {
		t.Fatalf("损坏文件应按空表继续，实际错误: %v", err)
	}
	if len(avatars) != 0 {
		t.Fatalf("损坏文件应按空表返回，实际 %d 条", len(avatars))
	}
	entries, err := os.ReadDir(Dir())
	if err != nil {
		t.Fatalf("读取配置目录失败: %v", err)
	}
	backedUp := false
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), FileName+corruptMarker) {
			backedUp = true
		}
	}
	if !backedUp {
		t.Fatalf("损坏文件必须改名备份，实际目录: %v", entries)
	}
	if err := Set("月华", "/file/read/multimedia/avatar-lunar.jpg"); err != nil {
		t.Fatalf("损坏文件备份后应能继续写入: %v", err)
	}
}

func TestRejectsInvalidInput(t *testing.T) {
	useTempLocalData(t)
	if err := Set("  ", "https://example.com/a.png"); err == nil {
		t.Fatalf("空用户名应被拒绝")
	}
	if err := Set(strings.Repeat("名", NameMaxRunes+1), "https://example.com/a.png"); err == nil {
		t.Fatalf("超长用户名应被拒绝")
	}
	if err := Set("月华", strings.Repeat("a", URLMaxRunes+1)); err == nil {
		t.Fatalf("超长地址应被拒绝")
	}
	if avatars, err := List(); err != nil || len(avatars) != 0 {
		t.Fatalf("被拒绝的写入不应落盘: %+v, %v", avatars, err)
	}
}

func TestConcurrentWrites(t *testing.T) {
	useTempLocalData(t)
	const total = 40
	var wg sync.WaitGroup
	errs := make(chan error, total)
	for index := 0; index < total; index++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "user-" + strconv.Itoa(i)
			if err := Set(name, "https://example.com/"+strconv.Itoa(i)+".png"); err != nil {
				errs <- err
			}
		}(index)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("并发写入失败: %v", err)
	}
	avatars, err := List()
	if err != nil {
		t.Fatalf("并发写入后读取失败: %v", err)
	}
	if len(avatars) != total {
		t.Fatalf("并发写入丢条目：期望 %d，实际 %d", total, len(avatars))
	}
	raw, err := os.ReadFile(Path())
	if err != nil {
		t.Fatalf("并发写入后文件缺失: %v", err)
	}
	jsonData, err := config.YAMLToJSON(raw)
	if err != nil {
		t.Fatalf("并发写入后文件损坏: %v", err)
	}
	var book Book
	if err := json.Unmarshal(jsonData, &book); err != nil {
		t.Fatalf("并发写入后文件损坏: %v", err)
	}
}

func TestValidate(t *testing.T) {
	if err := Validate([]byte(`{"version":1,"avatars":{"月华":"/a.jpg"}}`)); err != nil {
		t.Fatalf("合法映射应通过校验: %v", err)
	}
	cases := []string{
		`不是 JSON`,
		`{"version":1}`,
		`{"version":1,"avatars":{" ":"/a.jpg"}}`,
		`{"version":1,"avatars":{"月华":"  "}}`,
	}
	for _, raw := range cases {
		if err := Validate([]byte(raw)); err == nil {
			t.Fatalf("非法映射应被拒绝: %s", raw)
		}
	}
}
