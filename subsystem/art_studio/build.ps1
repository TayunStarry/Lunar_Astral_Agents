# Lunar Art Studio（星月艺术工坊）- 编译脚本
#
# 两种模式（全仓库统一约定，见 subsystem\build_common.ps1 顶部说明）：
#   build  编译模式：生成 icon.syso、关闭运行中的艺术工坊服务并输出 Lunar_ArtStudio.exe 到仓库根目录
#          （根 build.ps1 会依次调用全部子项目，即全量统一编译）
#   test   单元测试编译：仅编译并执行本项目单元测试，输出执行结果与覆盖率
#
# 用法: .\build.ps1 [-Mode build|test] [-TargetOS windows|linux|darwin] [-TargetArch amd64|arm64] [-Version YY.MMDD.HHmm]

param(
    [ValidateSet("build", "test")]
    [string]$Mode = "build",

    [ValidateSet("windows", "linux", "darwin")]
    [string]$TargetOS = "windows",

    [ValidateSet("amd64", "arm64")]
    [string]$TargetArch = "amd64",

    # 发布版本号（YY.MMDD.HHmm）；仅通过 -ldflags 注入 main.appVersion，不写入源码
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$ScriptDir = $PSScriptRoot

# 载入共享构建辅助（仓库根定位与统一控制台编码）
$repoRoot = $ScriptDir
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot "subsystem\build_common.ps1"))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
. (Join-Path $repoRoot "subsystem\build_common.ps1")

# ---------- 关闭已启动的艺术工坊服务 ----------
# 运行中的进程会占用输出可执行文件，必须先关闭：优先让旧实例自己优雅退出（-shutdown 关闭后端服务并释放端口），
# 失败时再强制结束进程。
function Stop-RunningArtStudio {
    if ($TargetOS -ne "windows") {
        return
    }
    $processes = @(Get-Process -Name "Lunar_ArtStudio" -ErrorAction SilentlyContinue)
    if (-not $processes) {
        Write-Info "未检测到运行中的星月艺术工坊服务"
        return
    }

    foreach ($process in $processes) {
        $closed = $false
        try {
            $exe = $process.Path
            if ($exe -and (Test-Path $exe)) {
                Start-Process -FilePath $exe -ArgumentList "-shutdown" -WindowStyle Hidden -Wait | Out-Null
                $closed = $process.WaitForExit(10000)
            }
        }
        catch {
            $closed = $false
        }
        if ($closed) {
            Write-Ok "已关闭星月艺术工坊服务 (PID $($process.Id))"
            continue
        }

        try {
            $process.Kill()
            $process.WaitForExit(5000) | Out-Null
            Write-Ok "已强制关闭星月艺术工坊服务 (PID $($process.Id))"
        }
        catch {
            Write-Warn "关闭星月艺术工坊服务失败 (PID $($process.Id)): $_"
        }
    }

    # 等待进程退出并释放文件句柄
    Start-Sleep -Milliseconds 500
}

Invoke-BuildScript -Name "Lunar ArtStudio" -Body {
    Write-Banner -Title "Lunar ArtStudio" -Detail "模式: $Mode / 目标: $TargetOS-$TargetArch"
    $Go = Resolve-Go -Purpose "构建 Lunar ArtStudio"

    if ($Mode -eq "test") {
        Invoke-GoTests -Go $Go -ProjectDir $ScriptDir -Name "Lunar ArtStudio"
        return
    }

    Write-Stage "编码与图标"
    # 独立 Go module，仅依赖 YAML 解析，无 CGO 依赖
    $env:CGO_ENABLED = "0"
    $env:GOOS = $TargetOS
    $env:GOARCH = $TargetArch

    $iconSource = Join-Path $ScriptDir "icon.ico"
    if ($TargetOS -eq "windows" -and (Test-Path $iconSource)) {
        Update-IconSyso -IconPath $iconSource -SysoPath (Join-Path $ScriptDir "icon.syso") `
            -Arch $TargetArch -GoPath $Go -StateDir (Join-Path $repoRoot "local_data\cache\icon-syso") | Out-Null
    }

    Stop-RunningArtStudio

    Write-Stage "编译"
    $binaryName = "Lunar_ArtStudio.exe"
    if ($TargetOS -ne "windows") { $binaryName = "Lunar_ArtStudio" }
    $outputPath = Join-Path $repoRoot $binaryName

    $ldflags = "-s -w"
    # Windows 目标编译为 GUI 子系统：启动不再弹出控制台终端窗口
    if ($TargetOS -eq "windows") { $ldflags += " -H windowsgui" }
    if ($Version) { $ldflags += " -X main.appVersion=$($Version.Trim())" }

    Push-Location $ScriptDir
    try {
        $buildArgs = @("build", "-ldflags=$ldflags", "-trimpath", "-o", $outputPath)
        $exitCode = Invoke-NativeCommand { & $Go @buildArgs }
        if ($exitCode -ne 0) { throw "Go build 失败 (exit code: $exitCode)" }
    }
    finally {
        Pop-Location
    }

    Write-Ok "星月艺术工坊构建成功: $outputPath"
}