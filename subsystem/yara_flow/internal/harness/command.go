package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// CheckCommand 是终端命令的启发式提示层（不是安全边界）：
//  1. 明显会破坏系统的命令直接拒绝；
//  2. 命令里出现明显越界路径（..、家目录、办公根目录外的绝对路径）直接拒绝。
//
// M11 真实边界说明：文本规则只能挡住"明显写错/明显想搞破坏"的命令，
// 挡不住读盘与联网（Get-Content、curl 查询、编码混淆都能绕过），
// 真正的边界由执行层承担——低完整性令牌（只能写办公根）+ Job Object（进程树随任务回收）。
// 这里宁可给早提示，也不要让模型误以为文本规则等于安全边界。
func CheckCommand(command, root string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return fmt.Errorf("没给要执行的命令")
	}
	if len([]rune(command)) > 4000 {
		return fmt.Errorf("命令太长（超过 4000 字），拆成几步再执行")
	}
	lower := strings.ToLower(command)
	for _, line := range strings.Split(lower, "\n") {
		for _, p := range dangerousCommandPatterns {
			if p.re.MatchString(line) {
				return fmt.Errorf("这条命令可能破坏系统，已拦下：%s", p.reason)
			}
		}
	}
	if err := checkCommandPaths(command, root); err != nil {
		return err
	}
	return nil
}

type commandPattern struct {
	re     *regexp.Regexp
	reason string
}

var dangerousCommandPatterns = []commandPattern{
	{regexp.MustCompile(`\brm\s+(-[a-z]*[rf][a-z]*\s+)+([/\\~]|[a-z]:\\|\.\.)`), "rm -rf 指向系统/家目录/上级目录"},
	{regexp.MustCompile(`\bremove-item\s+.*(-recurse|-r).*(-force|-f).*([a-z]:\\|/|~|\.\.)`), "PowerShell 递归强删系统路径"},
	{regexp.MustCompile(`\b(del|erase)\s+/[a-z]*[fs][a-z]*\s+([a-z]:\\|/)`), "del/erase 指向磁盘根目录"},
	{regexp.MustCompile(`\b(rd|rmdir)\s+/s\s+/q\s+([a-z]:\\|/)`), "rd/rmdir 递归删除磁盘根目录"},
	{regexp.MustCompile(`\bformat\s+[a-z]:`), "格式化磁盘"},
	{regexp.MustCompile(`\bdiskpart\b`), "磁盘分区工具"},
	{regexp.MustCompile(`\bmkfs(\.|[\s])`), "格式化文件系统"},
	{regexp.MustCompile(`\bdd\s+if=`), "dd 直接写设备"},
	{regexp.MustCompile(`\bbcdedit\b`), "修改启动配置"},
	{regexp.MustCompile(`\b(shutdown|reboot|poweroff|halt)\b`), "关机/重启"},
	{regexp.MustCompile(`\bshutdown\s+/[rs]`), "Windows 关机/重启"},
	{regexp.MustCompile(`\breg\s+delete\s+(hklm|hkcu|hkey_)`), "删除注册表项"},
	{regexp.MustCompile(`\bsc\s+(delete|config)\b`), "修改系统服务"},
	{regexp.MustCompile(`\bnet\s+user\s+.*(/add|/delete)`), "增删系统账户"},
	{regexp.MustCompile(`\bnet\s+(localgroup|share|config)\b`), "修改系统组/共享/配置"},
	{regexp.MustCompile(`\bschtasks\s+/create`), "创建计划任务"},
	{regexp.MustCompile(`\btakeown\s+/f\s+([a-z]:\\|/)`), "夺取系统目录所有权"},
	{regexp.MustCompile(`\bicacls\s+([a-z]:\\|/)\s*`), "修改系统目录权限"},
	{regexp.MustCompile(`\bcipher\s+/w`), "擦除磁盘空闲空间"},
	{regexp.MustCompile(`\bwmic\s+.*\bdelete\b`), "WMIC 删除系统对象"},
	{regexp.MustCompile(`\b(sudo|runas)\b`), "提权执行"},
	{regexp.MustCompile(`\b(iex|invoke-expression)\b`), "执行动态字符串"},
	{regexp.MustCompile(`\bpowershell(\.exe)?\s+(-enc|-encodedcommand)`), "执行混淆过的 PowerShell"},
	{regexp.MustCompile(`\b(curl|wget|iwr|invoke-webrequest)\b.*\|\s*(sh|bash|powershell|pwsh|iex|cmd)`), "下载后直接执行"},
	{regexp.MustCompile(`\bchmod\s+([0-7]+\s+)?\+?[rwxXsSt-]*\s*(/|~)`), "给系统目录改权限"},
	{regexp.MustCompile(`\b(certutil|bitsadmin|mshta|rundll32|regsvr32|wsl|taskkill|vssadmin|wbadmin|netsh|pnputil|sfc|mountvol|subst)\b`), "系统级工具（下载/执行/服务/驱动/防火墙/挂载）"},
	{regexp.MustCompile(`\b(start-process|start-job|register-scheduled-job)\b`), "启动外部进程/计划任务"},
	{regexp.MustCompile(`\bnet\s+(use|session)\b`), "映射网络共享"},
	{regexp.MustCompile(`\breg\s+(add|import|delete)\b`), "修改注册表"},
	{regexp.MustCompile(`\bsc\s+(create|start|stop|delete|config)\b`), "修改系统服务"},
	// M11：UNC 与 \\?\ 前缀都拦（前者可能连别的机器，后者绕过路径规范化）。
	{regexp.MustCompile(`\\\\[?.a-z0-9]`), "UNC / \\\\?\\ 路径（可能指向其它机器或绕过路径规范化）"},
}

var (
	drivePathRe = regexp.MustCompile(`(^|[\s"'` + "`" + `=;|&()<>])([a-zA-Z]:[\\/][^\s"'<>|;&)]*)`)
	posixPathRe = regexp.MustCompile(`(^|[\s"'` + "`" + `=;|&()<>])/([^\s"'<>|;&)]+)`)
	urlRe       = regexp.MustCompile(`(?i)(https?|ftp|file)://[^\s"']+`)
	dotdotRe    = regexp.MustCompile(`(^|[\s/\\;&|"'()+])\.\.($|[\s/\\;&|"'()+])`)
	homeRe      = regexp.MustCompile(`(^|[\s"'` + "`" + `])(~|\$home|%userprofile%|$env:userprofile|%temp%|$env:temp|%appdata%|$env:appdata)(\s|/|\\|$|"|')`)
	cdRootRe    = regexp.MustCompile(`\b(cd|chdir|set-location|pushd|popd|sl)\s+([a-z]:\\|/|~|\$home|%userprofile%)`)
	// M11：命令分隔符（& | ; ( ) < >）与相对路径点号后面的 downloads 也算执行入口，
	// 例如 "& .\downloads\x.exe"、"foo; downloads\x.exe"、".\downloads\x.exe"。
	downloadRe = regexp.MustCompile(`(?i)(^|[\s/\\"'=;&|()<>.])(downloads[/\\])`)
)

func checkCommandPaths(command, root string) error {
	// URL 里的斜杠不是本地路径；先抹掉再扫。
	scan := urlRe.ReplaceAllString(command, "URL")
	lower := strings.ToLower(scan)
	if dotdotRe.MatchString(lower) {
		return fmt.Errorf("命令里不能出现 ..：不能离开办公根目录")
	}
	if homeRe.MatchString(lower) || cdRootRe.MatchString(lower) {
		return fmt.Errorf("命令不能切到用户家目录或磁盘根目录；工作目录已经固定在办公根目录")
	}
	// 下载目录里的文件可能是恶意程序：可以读、可以解压，但不在终端里执行。
	if downloadRe.MatchString(scan) {
		return fmt.Errorf("不能直接执行 downloads/ 里的文件；先 read_file 看内容，或把需要的代码写进自己的脚本再跑")
	}
	root = filepath.Clean(root)
	for _, m := range drivePathRe.FindAllStringSubmatch(scan, -1) {
		p := m[2]
		if !withinRoot(root, p) {
			return fmt.Errorf("命令里的绝对路径越界：%s（只能使用办公根目录内的相对路径）", p)
		}
	}
	for _, m := range posixPathRe.FindAllStringSubmatch(scan, -1) {
		p := "/" + m[2]
		// ./... 这类 Go 通配符不是绝对路径；/dev/null 是常见的安全重定向。
		if strings.HasPrefix(p, "/...") || strings.EqualFold(strings.TrimRight(p, "/"), "/dev/null") {
			continue
		}
		if !withinRoot(root, p) {
			return fmt.Errorf("命令里的绝对路径越界：%s（只能使用办公根目录内的相对路径）", p)
		}
	}
	return nil
}

func withinRoot(root, p string) bool {
	if root == "" || p == "" {
		return false
	}
	root = filepath.Clean(root)
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		root, p = strings.ToLower(root), strings.ToLower(p)
	}
	if p == root {
		return true
	}
	sep := string(os.PathSeparator)
	return strings.HasPrefix(p, root+sep) || strings.HasPrefix(p, root+"/")
}
