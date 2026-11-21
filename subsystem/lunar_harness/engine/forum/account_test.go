package forum

// account_test.go 账号文件持久化：.bak 回滚副本与并发写互斥。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSaveAccountKeepsPreviousBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forum_account.json")
	endpoint := "https://forum.example.com/api/forum/v1"

	first := &Account{Endpoint: endpoint, InstanceUID: "lh_backup", APIKey: "lhf_first"}
	if err := SaveAccount(path, first); err != nil {
		t.Fatalf("首次保存失败: %v", err)
	}
	second := *first
	second.APIKey = "lhf_second"
	if err := SaveAccount(path, &second); err != nil {
		t.Fatalf("二次保存失败: %v", err)
	}

	backup, err := os.ReadFile(path + AccountBackupSuffix)
	if err != nil {
		t.Fatalf("覆盖前必须写 .bak: %v", err)
	}
	if !strings.Contains(string(backup), "lhf_first") {
		t.Fatalf(".bak 应保留上一份凭证: %s", backup)
	}
	stored := readAccountFileForTest(t, path)
	if stored.APIKey != "lhf_second" || stored.SchemaVersion != AccountSchemaVersion {
		t.Fatalf("当前账号文件异常: %+v", stored)
	}
}

// TestConcurrentSavesKeepFileValid 并发写入应被串行化，最终文件始终可解析且只有一份 .bak。
func TestConcurrentSavesKeepFileValid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forum_account.json")
	endpoint := "https://forum.example.com/api/forum/v1"

	var group sync.WaitGroup
	for index := 0; index < 8; index++ {
		group.Add(1)
		go func(key string) {
			defer group.Done()
			acct := &Account{Endpoint: endpoint, InstanceUID: "lh_concurrent", APIKey: key}
			if err := SaveAccount(path, acct); err != nil {
				t.Errorf("并发保存失败: %v", err)
			}
		}(strings.Repeat("k", index+1))
	}
	group.Wait()

	stored := readAccountFileForTest(t, path)
	if stored.APIKey == "" || stored.SchemaVersion != AccountSchemaVersion {
		t.Fatalf("并发写入后账号文件异常: %+v", stored)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("不应遗留临时文件（err=%v）", err)
	}
}

func readAccountFileForTest(t *testing.T, path string) Account {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取账号文件失败: %v", err)
	}
	var acct Account
	if err := json.Unmarshal(raw, &acct); err != nil {
		t.Fatalf("解析账号文件失败: %v", err)
	}
	return acct
}
