package main

import (
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"
)

// main 入口：Lunar_Launcher [-config <配置文件>] [-dry-run]
func main() {
	initConsole()
	configPath := flag.String("config", "", "配置文件路径（缺省为统一配置目录 "+ConfigRelDir+"/"+ConfigFileName+"）")
	dryRun := flag.Bool("dry-run", false, "只打印启动计划与等待时长，不真正启动")
	flag.Parse()

	path := *configPath
	if path == "" {
		var err error
		path, err = defaultConfigPath()
		if err != nil {
			fail("%v", err)
		}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		fail("配置路径解析失败: %v", err)
	}

	cfg, items, err := loadSequence(path)
	if err != nil {
		fail("%v", err)
	}

	fmt.Printf("%s\n配置: %s\n共 %d 项，相邻启动间隔随机 %d-%d 秒\n----\n",
		AppName, path, len(items), cfg.MinDelaySeconds, cfg.MaxDelaySeconds)
	if *dryRun {
		fmt.Println("模式: DRY-RUN（不启动任何程序）")
	}

	failures := runSequentially(items, cfg.MinDelaySeconds, cfg.MaxDelaySeconds, *dryRun)
	fmt.Println("----")
	if failures > 0 {
		fmt.Fprintf(os.Stderr, "完成：%d/%d 项启动失败\n", failures, len(items))
		os.Exit(1)
	}
	if *dryRun {
		fmt.Printf("完成：DRY-RUN 共 %d 项（未真正启动）\n", len(items))
		return
	}
	fmt.Printf("完成：全部 %d 项已按顺序启动\n", len(items))
}

// runSequentially 依次启动各项；除最后一项外，每次启动后等待 [minSeconds, maxSeconds] 的随机秒数
// 返回启动失败的数量（单项失败不中断后续项）
func runSequentially(items []string, minSeconds, maxSeconds int, dryRun bool) int {
	failures := 0
	for i, item := range items {
		switch {
		case dryRun:
			fmt.Printf("[DRY-RUN] %d/%d %s\n", i+1, len(items), item)
		default:
			if err := launch(item); err != nil {
				failures++
				fmt.Fprintf(os.Stderr, "[%s] %d/%d 启动失败: %s（%v）\n",
					time.Now().Format(LogTimeLayout), i+1, len(items), item, err)
			} else {
				fmt.Printf("[%s] %d/%d 已启动: %s\n",
					time.Now().Format(LogTimeLayout), i+1, len(items), item)
			}
		}

		if i == len(items)-1 {
			break
		}

		delay := randomDelaySeconds(minSeconds, maxSeconds)
		if dryRun {
			fmt.Printf("        （等待 %d 秒后启动下一项）\n", delay)
			continue
		}
		fmt.Printf("        等待 %d 秒...\n", delay)
		time.Sleep(time.Duration(delay) * time.Second)
	}
	return failures
}

// randomDelaySeconds 返回 [minSeconds, maxSeconds] 区间内的随机整数秒
func randomDelaySeconds(minSeconds, maxSeconds int) int {
	if maxSeconds <= minSeconds {
		return minSeconds
	}
	return minSeconds + rand.IntN(maxSeconds-minSeconds+1)
}

// fail 输出错误并以非零码退出
func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "[FAIL] "+format+"\n", args...)
	os.Exit(1)
}
