package avatar

// images_test.go 头像图片专用目录的契约：本地头像图一律归入 avatars/，
// 写入映射时复制并改写地址，源文件保持原位。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeLocalImage 在 LocalDir 下写入一张最小 PNG，返回 /file/read/ 地址。
func writeLocalImage(t *testing.T, base, rel string) string {
	t.Helper()
	png := []byte{
		0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
		0x00, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x04,
		0x08, 0x02, 0x00, 0x00, 0x00,
	}
	abs := filepath.Join(base, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(abs, png, 0644); err != nil {
		t.Fatalf("写入图片失败: %v", err)
	}
	return fileReadPrefix + rel
}

func TestSetLocalizesAvatarImage(t *testing.T) {
	base := useTempLocalData(t)
	srcRel := "multimedia/hash-avatar.png"
	srcURL := writeLocalImage(t, base, srcRel)

	if err := Set("月华", srcURL); err != nil {
		t.Fatalf("写入映射失败: %v", err)
	}
	avatars, err := List()
	if err != nil {
		t.Fatalf("读取映射失败: %v", err)
	}
	got := avatars["月华"]
	if !strings.HasPrefix(got, fileReadPrefix+ImagePrefix) {
		t.Fatalf("头像地址应指向专用目录，实际: %s", got)
	}
	target := filepath.Join(base, filepath.FromSlash(strings.TrimPrefix(got, fileReadPrefix)))
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("专用目录内应存在头像图: %v", err)
	}
	// 源文件必须保留：同内容可能被聊天记录等其它位置引用
	if _, err := os.Stat(filepath.Join(base, filepath.FromSlash(srcRel))); err != nil {
		t.Fatalf("迁移不应移动或删除源文件: %v", err)
	}
	// 重复写入同一地址应复用同一份实体，不产生第二份
	if err := Set("琉璃", srcURL); err != nil {
		t.Fatalf("第二次写入失败: %v", err)
	}
	avatars, err = List()
	if err != nil {
		t.Fatalf("第二次读取失败: %v", err)
	}
	if avatars["琉璃"] != got {
		t.Fatalf("同内容应复用同一地址: %s vs %s", avatars["琉璃"], got)
	}
}

func TestMissingLocalImageKeepsAddress(t *testing.T) {
	useTempLocalData(t)
	missing := fileReadPrefix + "multimedia/gone.png"
	if err := Set("月华", missing); err != nil {
		t.Fatalf("写入映射失败: %v", err)
	}
	avatars, err := List()
	if err != nil {
		t.Fatalf("读取映射失败: %v", err)
	}
	if avatars["月华"] != missing {
		t.Fatalf("源文件缺失时应保留原地址，实际: %s", avatars["月华"])
	}
}
