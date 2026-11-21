//go:build windows

package psyche

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 终端沙箱用两层 OS 级边界：
//  1. 低完整性令牌：进程只能写低完整性对象，办公根目录被标成 Low，根外写入/删除会被系统拒绝；
//  2. Job Object：整棵子进程树跟着任务走，超时/结束时一起杀掉，不留后台进程。
const (
	cmdTokenAllAccess      = 0xF01FF
	cmdDisableMaxPrivilege = 0x1
	cmdLuaToken            = 0x4
)

var (
	advapi32                  = windows.NewLazySystemDLL("advapi32.dll")
	procCreateRestrictedToken = advapi32.NewProc("CreateRestrictedToken")
	procSetTokenInformation   = advapi32.NewProc("SetTokenInformation")
)

var (
	labelMu      sync.Mutex
	labeledRoots = map[string]bool{}
)

// prepareShellSandbox 准备一次终端执行的边界；任何一步失败都拒绝执行，不做静默降级。
func prepareShellSandbox(root string) (*shellSandbox, error) {
	if err := ensureLowIntegrityRoot(root); err != nil {
		return nil, err
	}
	token, err := lowIntegrityToken()
	if err != nil {
		return nil, err
	}
	job, err := newCommandJob()
	if err != nil {
		windows.CloseHandle(windows.Handle(token))
		return nil, err
	}
	sb := &shellSandbox{
		env: sandboxEnvWith(map[string]string{
			"TEMP": filepath.Join(root, ".sandbox", "tmp"), "TMP": filepath.Join(root, ".sandbox", "tmp"),
			"TMPDIR":                      filepath.Join(root, ".sandbox", "tmp"),
			"GOCACHE":                     filepath.Join(root, ".sandbox", "go", "cache"),
			"GOMODCACHE":                  filepath.Join(root, ".sandbox", "go", "mod"),
			"GOPATH":                      filepath.Join(root, ".sandbox", "go", "path"),
			"npm_config_cache":            filepath.Join(root, ".sandbox", "npm"),
			"XDG_CACHE_HOME":              filepath.Join(root, ".sandbox", "xdg", "cache"),
			"XDG_CONFIG_HOME":             filepath.Join(root, ".sandbox", "xdg", "config"),
			"POWERSHELL_TELEMETRY_OPTOUT": "1",
		}),
		sys: &syscall.SysProcAttr{Token: syscall.Token(token)},
		kill: func(pid int) {
			_ = windows.TerminateJobObject(job, 1)
		},
		cleanup: func() {
			if job != 0 {
				_ = windows.CloseHandle(job)
			}
			if token != 0 {
				_ = windows.CloseHandle(windows.Handle(token))
			}
		},
	}
	sb.attach = func(pid int) error {
		proc, oerr := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
		if oerr != nil {
			return fmt.Errorf("命令没能关进沙箱进程组：%v", oerr)
		}
		defer windows.CloseHandle(proc)
		if aerr := windows.AssignProcessToJobObject(job, proc); aerr != nil {
			return fmt.Errorf("命令没能关进沙箱进程组：%v", aerr)
		}
		return nil
	}
	return sb, nil
}

// ensureLowIntegrityRoot 给办公根目录打低完整性标签（继承给之后新建的文件）。
// 只需要做一次；同一进程内按根缓存。
func ensureLowIntegrityRoot(root string) error {
	if _, err := ensureShellRuntimeDirs(root); err != nil {
		return err
	}
	labelMu.Lock()
	defer labelMu.Unlock()
	key := strings.ToLower(filepath.Clean(root))
	if labeledRoots[key] {
		return nil
	}
	tool, err := exec.LookPath("icacls")
	if err != nil {
		return fmt.Errorf("机器上找不到 icacls，没法建立写入边界，终端命令已拒绝执行")
	}
	// 低完整性标签写在对象的安全描述符里，需要当前用户对根目录有改权限（WRITE_DAC）。
	// 继承下来的 Modify 权限不含这一项，必须先显式授一条 FullControl，否则 icacls 会报拒绝访问。
	userSID, err := currentUserSID()
	if err != nil {
		return fmt.Errorf("读不到当前用户身份，终端命令已拒绝执行：%v", err)
	}
	// S3：先看根下有没有重解析点。有就自己遍历、跳过 junction，
	// 避免 icacls /T 顺着链接把根外目录也改了（降完整的范围策略保持不变）。
	reparse, werr := hasReparsePoint(root)
	if werr != nil {
		return fmt.Errorf("扫描办公根目录失败，终端命令已拒绝执行：%v", werr)
	}
	if reparse {
		if err := applyRootWithoutFollow(root, tool, userSID); err != nil {
			return err
		}
	} else {
		out, err := runIcacls(tool, root, "/grant", "*"+userSID+":(OI)(CI)F", "/T", "/Q")
		if err != nil {
			return fmt.Errorf("办公根目录没法授权给当前用户，终端命令已拒绝执行：%s", firstLine(string(out)))
		}
		out, err = runIcacls(tool, root, "/setintegritylevel", "(OI)(CI)Low", "/T", "/Q")
		if err != nil {
			return fmt.Errorf("办公根目录没法标成低完整性，终端命令已拒绝执行：%s", firstLine(string(out)))
		}
	}
	labeledRoots[key] = true
	return nil
}

// icaclsTimeout 单次 icacls 的上限；/T 递归整棵用户目录时可能很久，不能无限等。
const icaclsTimeout = 60 * time.Second

func runIcacls(tool string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), icaclsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("icacls 超时（%s）", icaclsTimeout)
	}
	return out, err
}

// walkNoFollow 遍历 root，显式跳过重解析点（不跟随 junction/符号链接）。
// 用于"有重解析点时"的降完整性/授权：icacls /T 会顺着 junction 走进根外目录。
func walkNoFollow(root string, visit func(p string, d os.DirEntry) error) error {
	return filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if isReparsePoint(p) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		return visit(p, d)
	})
}

// hasReparsePoint 判断 root 下是否存在重解析点。常驻目录一般没有，可走 icacls /T 快速路径。
func hasReparsePoint(root string) (bool, error) {
	found := false
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		if p == root {
			return nil
		}
		if isReparsePoint(p) {
			found = true
			if d.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
	return found, err
}

// applyRootWithoutFollow 在存在重解析点时，自己遍历并逐个应用授权/完整性，
// 不把 /T 交给 icacls（它会跟随 junction）。范围策略不变：仍然覆盖整棵根目录。
func applyRootWithoutFollow(root, tool, sid string) error {
	var dirs, files []string
	if err := walkNoFollow(root, func(p string, d os.DirEntry) error {
		if d.IsDir() {
			dirs = append(dirs, p)
		} else {
			files = append(files, p)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("扫描办公根目录失败，终端命令已拒绝执行：%v", err)
	}
	if err := applyIcaclsBatched(tool, dirs, "*"+sid+":(OI)(CI)F", "(OI)(CI)Low"); err != nil {
		return fmt.Errorf("办公根目录没法授权给当前用户，终端命令已拒绝执行：%v", err)
	}
	if err := applyIcaclsBatched(tool, files, "*"+sid+":F", "Low"); err != nil {
		return fmt.Errorf("办公根目录没法标成低完整性，终端命令已拒绝执行：%v", err)
	}
	return nil
}

// applyIcaclsBatched 分批调用 icacls，避免一次命令行过长。
func applyIcaclsBatched(tool string, paths []string, grant, integrity string) error {
	const batch = 40
	for i := 0; i < len(paths); i += batch {
		end := i + batch
		if end > len(paths) {
			end = len(paths)
		}
		chunk := paths[i:end]
		args := append([]string{}, chunk...)
		args = append(args, "/grant", grant, "/Q")
		if out, err := runIcacls(tool, args...); err != nil {
			return fmt.Errorf("%v：%s", err, firstLine(string(out)))
		}
		args = append([]string{}, chunk...)
		args = append(args, "/setintegritylevel", integrity, "/Q")
		if out, err := runIcacls(tool, args...); err != nil {
			return fmt.Errorf("%v：%s", err, firstLine(string(out)))
		}
	}
	return nil
}

// isReparsePoint 判断路径本身是否是重解析点（junction、符号链接、OneDrive 占位等）。
// 用 Win32 属性直接判断：filepath.EvalSymlinks 在 Windows 上不会解析 junction，
// os.Lstat 也不能可靠地标出 junction，只有 FILE_ATTRIBUTE_REPARSE_POINT 是准的。
func isReparsePoint(p string) bool {
	ptr, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return false
	}
	attrs, err := syscall.GetFileAttributes(ptr)
	if err != nil {
		return false
	}
	return attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// isHardLinked 判断文件是否被多个目录项链接（Windows 硬链接计数 > 1）。
// L1 用它跳过可能是根外文件的硬链接；目录和打不开的路径一律返回 false。
func isHardLinked(p string) bool {
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(ptr, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return false
	}
	return info.NumberOfLinks > 1
}

// prepareCommandTree 为普通子进程（runCommand）建 Job Object：
// 超时/取消时 TerminateJobObject 结束整棵进程树；句柄关闭时也不会留下后台进程。
func prepareCommandTree() (*commandTree, error) {
	job, err := newCommandJob()
	if err != nil {
		return nil, err
	}
	return &commandTree{
		attach: func(pid int) error {
			proc, oerr := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
			if oerr != nil {
				return oerr
			}
			defer windows.CloseHandle(proc)
			return windows.AssignProcessToJobObject(job, proc)
		},
		kill: func(pid int) {
			_ = windows.TerminateJobObject(job, 1)
			killProcessTree(pid)
		},
		cleanup: func() { _ = windows.CloseHandle(job) },
	}, nil
}

// killProcessTree 按进程 id 直接结束（Job 不可用时的兜底）。
func killProcessTree(pid int) {
	proc, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(proc)
	_ = windows.TerminateProcess(proc, 1)
}

// currentUserSID 返回当前进程用户的安全标识符，给 icacls 授权用（避开本地化用户名）。
func currentUserSID() (string, error) {
	tok, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer tok.Close()
	user, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}

// lowIntegrityToken 复制出一个低完整性的受限令牌：管理员相关权限被禁用，
// 完整性等级压到 Low，进程只能写同样被标成 Low 的对象。
func lowIntegrityToken() (windows.Token, error) {
	var current windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), cmdTokenAllAccess, &current); err != nil {
		return 0, fmt.Errorf("读不到当前进程令牌：%v", err)
	}
	defer windows.CloseHandle(windows.Handle(current))

	var restricted windows.Token
	r, _, e := procCreateRestrictedToken.Call(
		uintptr(current),
		uintptr(cmdDisableMaxPrivilege|cmdLuaToken),
		0, 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&restricted)),
	)
	if r == 0 {
		return 0, fmt.Errorf("创建受限令牌失败：%v", e)
	}
	sid, err := windows.CreateWellKnownSid(windows.WinLowLabelSid)
	if err != nil {
		windows.CloseHandle(windows.Handle(restricted))
		return 0, fmt.Errorf("构造低完整性 SID 失败：%v", err)
	}
	label := windows.SIDAndAttributes{Sid: sid, Attributes: 0}
	r, _, e = procSetTokenInformation.Call(
		uintptr(restricted),
		uintptr(windows.TokenIntegrityLevel),
		uintptr(unsafe.Pointer(&label)),
		unsafe.Sizeof(label),
	)
	if r == 0 {
		windows.CloseHandle(windows.Handle(restricted))
		return 0, fmt.Errorf("设置低完整性等级失败：%v", e)
	}
	return restricted, nil
}

// newCommandJob 建一个随句柄关闭就结束整棵进程树的任务组。
func newCommandJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("创建沙箱进程组失败：%v", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
	info.BasicLimitInformation.ActiveProcessLimit = 64
	if _, serr := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); serr != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("设置沙箱进程组限制失败：%v", serr)
	}
	return job, nil
}
