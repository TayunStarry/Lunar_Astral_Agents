# Lunar Harness - 编译脚本
#
# 两种模式（全仓库统一约定，见 subsystem\build_common.ps1 顶部说明）：
#   build  编译模式：图标 → 关闭运行中服务 → 原生推理库（按需增量）→
#          端点自述文档 → CGO 编译输出 Lunar_Harness.exe 到仓库根目录
#          （根 build.ps1 会依次调用全部子项目，即全量统一编译）
#   test   单元测试编译：仅编译并执行本项目单元测试，输出执行结果与覆盖率
#
# 安卓版是独立子系统（subsystem\lunar_android），不随本脚本编译。
#
# 用法: .\build.ps1 [-Mode build|test] [-TargetOS windows|linux|darwin] [-TargetArch amd64|arm64]
#                   [-WithEngine] [-CleanEngine] [-SkipEngine] [-Version YY.MMDD.HHmm]

param(
    [ValidateSet("build", "test")]
    [string]$Mode = "build",

    [ValidateSet("windows", "linux", "darwin")]
    [string]$TargetOS = "windows",

    [ValidateSet("amd64", "arm64")]
    [string]$TargetArch = "amd64",

    # 强制走统一推理引擎原生库构建（增量编译，不复用产物跳过判断）
    [switch]$WithEngine,

    # 与 -WithEngine 合用：清空内核 / 主库 / FFmpeg 的构建目录后全量重建
    [switch]$CleanEngine,

    # 跳过统一推理引擎原生库构建
    [switch]$SkipEngine,

    # 发布版本号（YY.MMDD.HHmm）；省略时按本次编译时间生成
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$ScriptDir = $PSScriptRoot

# 载入共享构建辅助（Go 工具链定位：PATH -> 常见目录 -> %USERPROFILE%\sdk\go*）
$repoRoot = $ScriptDir
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot "subsystem\build_common.ps1"))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
. (Join-Path $repoRoot "subsystem\build_common.ps1")

# ---------- 关闭已启动的月华服务 ----------
# 运行中的进程会占用输出可执行文件，且会锁住 TTS 引擎 DLL，必须先关闭。
# 优先让旧实例自己收尾：调用其内部开关关闭控制台窗口，TUI 会走正常退出路径还原屏幕；
# 直接强杀会让备用屏幕停在那里，留下一个已经失去机能的终端页面。
function Stop-RunningCore {
    $processes = @(Get-Process -Name "Lunar_Harness" -ErrorAction SilentlyContinue)
    if (-not $processes) {
        Write-Info "未检测到运行中的月华服务"
        return
    }

    foreach ($process in $processes) {
        $closed = $false
        try {
            $exe = $process.Path
            if ($exe -and (Test-Path $exe)) {
                # 位置参数（不是 -flag）：config 包会在 main 之前解析命令行，未知标志会直接退出
                & $exe close-instance $process.Id | Out-Null
                $closed = $process.WaitForExit(10000)
            }
        }
        catch {
            $closed = $false
        }
        if ($closed) {
            Write-Ok "已关闭月华服务 (PID $($process.Id))"
            continue
        }

        try {
            $process.Kill()
            $process.WaitForExit(5000) | Out-Null
            Write-Ok "已强制关闭月华服务 (PID $($process.Id))"
        }
        catch {
            Write-Warn "关闭月华服务失败 (PID $($process.Id)): $_"
        }
    }

    # 等待进程退出并释放文件句柄
    Start-Sleep -Milliseconds 500
}

# ---------- 统一推理引擎原生库构建 ----------
# 全部分支（文本 / 图像 / 语音 / 音乐 / 对齐 / 人声分离）收敛为单主库 selenode_runtime.dll。
# -WithEngine 强制走原生库构建（增量，不删构建树），-CleanEngine 与之一并清空构建目录全量重建；
# -SkipEngine 一次性跳过；runtime-native.ps1 产出主库并部署内核。
function Invoke-EngineBuild {
    if ($WithEngine -and $SkipEngine) {
        throw "-WithEngine 与 -SkipEngine 不能同时使用"
    }
    if ($CleanEngine -and $SkipEngine) {
        throw "-CleanEngine 与 -SkipEngine 不能同时使用"
    }
    if ($SkipEngine) {
        Write-Info "已跳过统一推理引擎原生库构建 (-SkipEngine)"
        return
    }

    $jobs = $env:NUMBER_OF_PROCESSORS
    if (-not $jobs) { $jobs = 16 }

    $buildDir = Join-Path $repoRoot "subsystem\lunar_build"
    $distDir = Join-Path $repoRoot "local_data\engine"
    $components = @(
        @{ Name = "媒体后端 FFmpeg（LGPL）"; Script = "runtime-ffmpeg.ps1"; Output = (Join-Path $distDir "ffmpeg\ffmpeg.exe") },
        @{ Name = "推理内核（core + CPU + CUDA）"; Script = "runtime-kernel.ps1"; Output = (Join-Path $buildDir "out\kernel\dist\lib\selenode_kernel.lib") },
        @{ Name = "统一推理引擎（主库 + ORT 侧车）"; Script = "runtime-native.ps1"; Output = (Join-Path $distDir "selenode_runtime.dll") }
    )

    foreach ($component in $components) {
        $scriptPath = Join-Path $buildDir $component.Script
        if (-not (Test-Path $scriptPath)) {
            throw "未找到 $($component.Name) 构建脚本: $scriptPath"
        }
        if (-not $WithEngine -and (Test-Path $component.Output)) {
            Write-Info "$(Split-Path $component.Output -Leaf) 已存在，跳过 $($component.Name)（-WithEngine 可强制重建）"
            continue
        }

        Write-Step "构建 $($component.Name)"
        # 用独立 powershell 进程执行：子脚本以 exit 返回退出码，避免污染当前脚本作用域
        $argList = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $scriptPath, '-Jobs', "$jobs")
        if ($CleanEngine) { $argList += '-Clean' }
        & powershell.exe @argList
        if ($LASTEXITCODE -ne 0) {
            # 可选组件（如人声分离的 ORT 侧车）构建失败只让对应能力在运行期不可用，不阻断整体构建
            if ($component.Optional) {
                Write-Warn "跳过 $($component.Name)：构建未通过 (exit code: $LASTEXITCODE)，运行期将禁用对应能力"
                continue
            }
            throw "$($component.Name) 构建失败 (exit code: $LASTEXITCODE)"
        }
    }
}

# ---------- 端点自述文档生成 ----------
# 调用本模块内的生成器解析 server/variable.go 中的 SystemEndpoints 统一路由注册表，
# 生成 subsystem/assets_embed/assets/server/endpoint_docs.gen.json（由统一资源模块嵌入，经 /api-docs 提供）。
# 生成器运行在宿主平台，必须在设置 GOOS/GOARCH 之前执行。
function Invoke-EndpointDocsGenerate {
    param([Parameter(Mandatory = $true)][string]$BuildVersion)

    Write-Step "生成端点自述文档（编译时）"
    $genDocArgs = @(
        "run", "./cmd/endpointdocs",
        "-service", "LunarHarness",
        "-display", "Lunar Harness",
        "-version", $BuildVersion,
        "-src", (Join-Path $ScriptDir "server\variable.go"),
        "-var", "systemEndpoints",
        # 推理端点由运行时模块自带并维护：宿主注册表只引用，文档这边同时解析两处。
        "-src-more", (Join-Path $ScriptDir "..\selenode_runtime\endpoints\routes.go"),
        "-var-more", "Routes",
        "-out", (Join-Path $ScriptDir "..\assets_embed\assets\server\endpoint_docs.gen.json"),
        "-docs-path", "/api-docs",
        "-extra", "GET|/|月华消息终端静态前端（内嵌 clients/lunar 资源）",
        "-extra", "GET|/mobile/|月华移动端静态前端（内嵌 clients/mobile 资源）",
        "-extra", "GET|/desktop/|琉璃桌面静态前端（内嵌 clients/crystal 资源）",
        "-extra", "GET|/library/|资源库静态前端（内嵌 clients/library 资源，需手动打开）",
        "-extra", "GET|/memory-ui/|记忆库内容管理静态前端（内嵌 clients/memory 资源，由前端群聊入口打开）",
        "-extra", "GET|/database-ui/|数据库管理静态前端（内嵌 clients/database 资源，由前端群聊入口打开）",
        "-extra", "GET|/assets/|前端公共资源（共享 ES Module / 第三方依赖 / 渲染引擎，内嵌 assets 资源）",
        "-extra", "GET|/ws|WebSocket 消息通道（结构化消息投递给全部连接；引擎总线原始帧仅投递给显式订阅 ?bus=1 的同频道连接）"
    )
    Push-Location $ScriptDir
    try {
        $exitCode = Invoke-NativeCommand { & $Go @genDocArgs }
        if ($exitCode -ne 0) { throw "端点自述文档生成失败 (exit code: $exitCode)" }
    }
    finally {
        Pop-Location
    }
}

Invoke-BuildScript -Name "Lunar Harness" -Body {
    Write-Banner -Title "Lunar Harness" -Detail "模式: $Mode / 目标: $TargetOS-$TargetArch"
    $Go = Resolve-Go -Purpose "构建 Lunar Harness"

    if ($Mode -eq "test") {
        Invoke-GoTests -Go $Go -ProjectDir $ScriptDir -Name "Lunar Harness" -CGO
        return
    }

    if ($WithEngine -and $SkipEngine) { throw "-WithEngine 与 -SkipEngine 不能同时使用" }

    $buildVersion = New-BuildVersion -Version $Version
    Write-Info "构建版本: $buildVersion"

    Write-Stage "图标与运行环境"
    if ($TargetOS -eq "windows") {
        Update-IconSyso -IconPath (Join-Path $repoRoot "subsystem\assets_embed\assets\icons\icon.ico") `
            -SysoPath (Join-Path $ScriptDir "icon.syso") `
            -Arch $TargetArch -GoPath $Go -StateDir (Join-Path $repoRoot "local_data\cache\icon-syso") | Out-Null
    }

    Stop-RunningCore

    # VC++ 运行库随包携带：DLL 已存在时也要补齐，避免换机后缺库加载失败。
    Copy-VCRuntime -DestDir (Join-Path $repoRoot "local_data\engine")

    Write-Stage "统一推理引擎原生库"
    Invoke-EngineBuild

    Write-Stage "端点自述文档"
    Invoke-EndpointDocsGenerate -BuildVersion $buildVersion

    Write-Stage "编译"
    # 启用 CGO（sqlite3 等依赖 C 运行时）
    $env:CGO_ENABLED = "1"
    $env:GOOS = $TargetOS
    $env:GOARCH = $TargetArch

    if ($TargetOS -eq "windows" -and -not (Get-Command gcc -ErrorAction SilentlyContinue)) {
        throw "未找到 GCC，CGO 编译需要 MinGW-w64 或 TDM-GCC"
    }

    $binaryName = "Lunar_Harness.exe"
    if ($TargetOS -ne "windows") { $binaryName = $binaryName -replace '\.exe$', '' }

    Push-Location $ScriptDir
    try {
        # 输出到仓库根目录：可执行文件按自身所在目录解析 local_data / 模型目录
        # （窗口图标已内嵌进可执行文件，不依赖任何目录下的 .ico）
        $outputPath = "..\..\$binaryName"
        $ldflags = "-s -w -X LunarSubsystem/LunarHarness/internal/version.buildVersion=$buildVersion"
        $buildArgs = @("build", "-ldflags=$ldflags", "-trimpath", "-o", $outputPath)
        $exitCode = Invoke-NativeCommand { & $Go @buildArgs }
        if ($exitCode -ne 0) { throw "Go build 失败 (exit code: $exitCode)" }
    }
    finally {
        Pop-Location
    }

    Write-Ok "Lunar Harness 构建成功: $outputPath"
}
