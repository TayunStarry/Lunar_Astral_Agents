package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	var (
		rootFlag   = flag.String("root", "", "程序根目录（默认发布器所在目录）")
		kindFlag   = flag.String("kind", "", "构建类型：update/engine/patch/model/full/diff（留空进入 TUI）")
		versionFlg = flag.String("version", "", "版本 tag（默认按当前版本信标推进）")
		baseFlag   = flag.String("base", "", "差分包基准清单（默认最近一次本地整合包构建）")
		uploadFlag = flag.Bool("upload", false, "构建后上传（模型/整合/大包仍仅本地）")
		listFlag   = flag.Bool("list", false, "列出本地构建账本")
		showVer    = flag.Bool("version-info", false, "显示发布器版本")
	)
	flag.Parse()
	if *showVer {
		fmt.Println("Lunar Publisher 1.0.0")
		return
	}

	root, err := resolvePublisherRoot(*rootFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "定位程序目录失败:", err)
		os.Exit(1)
	}
	if err := initLog(root); err != nil {
		fmt.Fprintln(os.Stderr, "初始化日志失败:", err)
	}
	defer closeLog()
	logf("[INFO] 发布器启动，根目录 %s", root)

	cfg, err := loadPublisherConfig(root)
	if err != nil {
		fatal(err)
	}
	if err := stopRunningMain(root, cfg); err != nil {
		fatal(err)
	}
	unlock, err := acquirePublisherLock(root)
	if err != nil {
		fatal(err)
	}
	defer unlock()

	if *listFlag {
		led, err := loadLedger(root)
		if err != nil {
			fatal(err)
		}
		for _, b := range led.Builds {
			fmt.Printf("%-8s %-18s %-8s %8s  %s\n", b.Kind, b.Version, b.Storage, humanBytes(b.Bytes), b.OutputDir)
		}
		return
	}

	if *kindFlag == "" {
		p := tea.NewProgram(newPublisherModel(cfg, root), tea.WithAltScreen())
		if _, err := p.Run(); err != nil {
			fatal(err)
		}
		return
	}
	if err := runCLIBuild(root, cfg, *kindFlag, *versionFlg, *baseFlag, *uploadFlag); err != nil {
		fatal(err)
	}
}

func runCLIBuild(root string, cfg *PublisherConfig, kind, version, base string, upload bool) error {
	if !validKind(kind) {
		return fmt.Errorf("未知构建类型: %s", kind)
	}
	if version == "" {
		version = suggestVersion(root, cfg.channel())
	}
	logf("[INFO] 开始构建 %s %s", kind, version)
	result, err := buildOne(root, cfg, kind, version, base, func(p Progress) {
		if p.Message != "" {
			fmt.Printf("\r[%s] %3d%% %s", p.Phase, p.Percent, truncateText(p.Message, 80))
		}
	})
	fmt.Println()
	if err != nil {
		return fmt.Errorf("构建失败: %w", err)
	}
	fmt.Printf("已生成：%s\n类型：%s 版本：%s 文件：%d 原始大小：%s 分卷：%d\n",
		filepath.Join(root, filepath.FromSlash(result.OutputDir)), kind, result.Version, result.Files, humanBytes(result.Bytes), len(result.Volumes))
	if reason := localOnlyReason(cfg, result); reason != "" {
		fmt.Println("上传策略：" + reason)
		return nil
	}
	if !tokenPresent(cfg) {
		fmt.Println("上传策略：未配置有效令牌，仅生成本地包")
		return nil
	}
	auto := shouldAutoUpload(cfg, kind)
	if !upload && !auto {
		fmt.Println("上传策略：已生成本地包；加 -upload 可上传")
		return nil
	}
	ctx, cancel := uploadTimeout()
	defer cancel()
	fmt.Println("开始上传……")
	up, err := uploadOne(ctx, root, cfg, result, func(p Progress) {
		if p.Message != "" {
			fmt.Printf("\r[upload] %3d%% %s", p.Percent, truncateText(p.Message, 80))
		}
	})
	fmt.Println()
	if err != nil {
		logf("[ERROR] 上传失败: %v", err)
		fmt.Println("上传失败，本地包已保留：", err)
		return nil
	}
	fmt.Println("已上传：", up.ReleaseURL)
	return nil
}

func validKind(kind string) bool {
	for _, k := range buildKinds {
		if k == kind {
			return true
		}
	}
	return false
}

func fatal(err error) {
	logf("[ERROR] %v", err)
	fmt.Fprintln(os.Stderr, "错误:", err)
	if logFilePath != "" {
		fmt.Fprintln(os.Stderr, "日志:", logFilePath)
	}
	closeLog()
	os.Exit(1)
}
