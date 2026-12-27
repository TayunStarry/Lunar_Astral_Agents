package userconfig

// store_test.go 统一用户配置的分段读写契约：
// 用户信息、头像映射、悬浮窗参数互不覆盖，且三段共用同一份文件。

import (
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// useTempLocalData 把 local_data 指到临时目录。
func useTempLocalData(t *testing.T) {
	t.Helper()
	old := config.LocalDir
	config.LocalDir = t.TempDir()
	t.Cleanup(func() { config.LocalDir = old })
}

func TestSetProfileNameRejectsInvalidUserName(t *testing.T) {
	useTempLocalData(t)
	for _, bad := range []string{"", "   ", "a]b", "a:b", "a/b", "a\nb", ".."} {
		if err := SetProfileName(bad); err == nil {
			t.Fatalf("非法用户名 %q 不应保存成功", bad)
		}
	}
	if err := SetProfileName("合法称呼"); err != nil {
		t.Fatalf("合法用户名保存失败: %v", err)
	}
}

func TestSectionsAreIndependent(t *testing.T) {
	useTempLocalData(t)

	if err := SetProfileName("钛宇星光阁"); err != nil {
		t.Fatalf("写称呼失败: %v", err)
	}
	if err := SetAvatar("月华", "/file/read/avatars/lunar.jpg"); err != nil {
		t.Fatalf("写头像失败: %v", err)
	}
	if err := SetPetSize(248); err != nil {
		t.Fatalf("写悬浮窗尺寸失败: %v", err)
	}

	// 修改称呼不应丢掉头像映射与悬浮窗尺寸。
	if err := SetProfileName("新称呼"); err != nil {
		t.Fatalf("再次写称呼失败: %v", err)
	}
	doc, err := Load()
	if err != nil {
		t.Fatalf("读取配置失败: %v", err)
	}
	if doc.Profile.Name != "新称呼" {
		t.Fatalf("称呼不符: %q", doc.Profile.Name)
	}
	if doc.Avatars.Entries["月华"] != "/file/read/avatars/lunar.jpg" {
		t.Fatalf("头像映射丢失: %+v", doc.Avatars.Entries)
	}
	if doc.Desktoppet.Size != 248 {
		t.Fatalf("悬浮窗尺寸丢失: %d", doc.Desktoppet.Size)
	}

	// 修改悬浮窗尺寸同样不应影响其余两段。
	if err := SetPetSize(120); err != nil {
		t.Fatalf("再次写尺寸失败: %v", err)
	}
	if name := ProfileName(); name != "新称呼" {
		t.Fatalf("改尺寸后称呼丢失: %q", name)
	}
	if avatars, err := Avatars(); err != nil || avatars["月华"] == "" {
		t.Fatalf("改尺寸后头像丢失: %+v, %v", avatars, err)
	}
	if size := PetSize(); size != 120 {
		t.Fatalf("尺寸不符: %d", size)
	}
}
