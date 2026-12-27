# Lunar Harness - 统一构建脚本（仓库根目录）
#
# 两种模式（全仓库统一约定，见 subsystem\build_common.ps1 顶部说明）：
#   build  全量统一编译：依次编译全部子项目（含安卓）并产出可发布产物到仓库根目录
#          （安卓为 Lunar_Android.apk）。统一推理引擎等重量级依赖仍按需增量构建，
#          已存在的原生库不会被强制重建；确需跳过安卓时加 -SkipAndroid。
#   test   依次执行全部子项目的单元测试，输出执行结果与覆盖率
#
# 构建目标（build 模式）：
#   1. subsystem/lunar_harness  星月智能主程序（月华 + 琉璃）→ Lunar_Harness.exe
#   2. subsystem/art_studio     星月艺术工坊（独立节点式应用）→ Lunar_ArtStudio.exe
#   3. subsystem/lunar_version_manager 版本管理器（更新与发布）→ Lunar_VersionManager.exe
#   4. subsystem/lunar_launcher  月枢启动器 → Lunar_Launcher.exe（仓库根目录，与主程序同层）
#   5. subsystem/lunar_android   安卓版 → Lunar_Android.apk（-SkipAndroid 可跳过）
#
# 各子构建脚本自身向上查找仓库根，可被本脚本或手工从任意目录调用。
#
# 用法: .\build.ps1 [-Mode build|test] [-TargetOS windows|linux|darwin] [-TargetArch amd64|arm64]
#                   [-SkipAndroid] [-Version YY.MMDD.HHmm]

param(
    [ValidateSet("build", "test")]
    [string]$Mode = "build",

    [ValidateSet("windows", "linux", "darwin")]
    [string]$TargetOS = "windows",

    [ValidateSet("amd64", "arm64")]
    [string]$TargetArch = "amd64",

    # 跳过独立的安卓子系统（默认参与全量统一编译）
    [switch]$SkipAndroid,

    # 发布版本号（YY.MMDD.HHmm）；省略时按本次编译时间生成
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$ScriptRoot = $PSScriptRoot   # 本脚本位于仓库根目录

# 载入共享构建辅助（Go 工具链定位）
$repoRoot = $ScriptRoot
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot "subsystem\build_common.ps1"))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
. (Join-Path $repoRoot "subsystem\build_common.ps1")

function Test-CommandExists {
    param([string]$Command)
    $null -ne (Get-Command $Command -ErrorAction SilentlyContinue)
}

function Assert-BuildEnvironment {
    Write-Stage "环境与依赖检查"

    # 复用共享定位：PATH -> 常见安装目录 -> %USERPROFILE%\sdk\go*（取最新版本）
    $script:GoToolchain = Resolve-Go -Purpose "统一构建"
    $goVersion = & $script:GoToolchain version 2>&1
    Write-Ok $goVersion
    Write-Info "Go 路径: $script:GoToolchain"

    if ($TargetOS -eq "windows") {
        if (-not (Test-CommandExists "gcc")) {
            throw "未找到 GCC 编译器，CGO 支持需要 GCC (请安装 MinGW-w64 或 TDM-GCC)"
        }
        $gccVersion = gcc --version 2>&1 | Select-Object -First 1
        Write-Ok $gccVersion
    }

    # 测试模式不产出 exe，不需要 rsrc
    if ($Mode -eq "test" -or $TargetOS -ne "windows") { return }

    # 复用共享定位：PATH -> %USERPROFILE%\go\bin -> go env GOPATH\bin。
    # 缺工具时直接报错而不是静默产出无图标 exe。
    $rsrc = Find-Rsrc -GoPath $script:GoToolchain
    if (-not $rsrc) {
        throw "未找到 rsrc（github.com/akavel/rsrc），无法嵌入 exe 图标。请运行 go install github.com/akavel/rsrc@latest，或把 $env:USERPROFILE\go\bin 加入 PATH。"
    }
    Write-Ok $rsrc
}

function Invoke-SubBuild {
    param(
        [Parameter(Mandatory = $true)][string]$Path,
        [Parameter(Mandatory = $true)][string]$Name,
        [string]$Script = "build.ps1",
        [hashtable]$ExtraArgs = @{}
    )

    Write-Stage "$Name"
    $buildScript = Join-Path $Path $Script
    if (-not (Test-Path $buildScript)) {
        throw "未找到构建脚本: $buildScript"
    }

    $splat = @{ Mode = $Mode; TargetOS = $TargetOS; TargetArch = $TargetArch }
    foreach ($key in $ExtraArgs.Keys) { $splat[$key] = $ExtraArgs[$key] }

    & $buildScript @splat
    if ($LASTEXITCODE -ne 0) { throw "$Name $Mode 失败 (exit code: $LASTEXITCODE)" }
}

Invoke-BuildScript -Name "Lunar 统一构建" -Body {
    Write-Banner -Title "Lunar Harness - 统一构建系统" -Detail "模式: $Mode / 目标: $TargetOS-$TargetArch"

    Assert-BuildEnvironment

    if ($Mode -eq "test") {
        # 统一资源嵌入模块是纯库：先跑它的资源契约与 go:embed 规范守卫测试
        Invoke-SubBuild -Path "$ScriptRoot\subsystem\assets_embed" -Name "Lunar Assets Embed"
        Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_launcher" -Name "Lunar Launcher"
        Invoke-SubBuild -Path "$ScriptRoot\subsystem\art_studio" -Name "Lunar ArtStudio"
        Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_version_manager" -Name "Lunar VersionManager"
        # 统一推理运行时是独立模块：先跑它自己的单测，再跑依赖它的主程序
        Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_build" -Name "Selenode Runtime" -Script "runtime-go.ps1"
        Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_harness" -Name "Lunar Harness"

        if (-not $SkipAndroid) {
            Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_build" -Name "Lunar Android" -Script "android.ps1"
        }
        else {
            Write-Info "已跳过安卓单元测试 (-SkipAndroid)"
        }

        Write-Ok "全部单元测试执行完成"
        return
    }

    # 本次构建统一版本号：主程序与（可选的）安卓同批构建时取同一个值
    $buildVersion = New-BuildVersion -Version $Version
    Write-Info "构建版本: $buildVersion"

    # 统一资源嵌入模块（纯库）：所有子系统的静态资源都从这里取，先编译它以尽早暴露资源缺失
    Invoke-SubBuild -Path "$ScriptRoot\subsystem\assets_embed" -Name "Lunar Assets Embed"

    # 统一推理运行时的模块编译检查（独立模块，先于主程序；原生库仍按需增量构建）
    Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_build" -Name "Selenode Runtime" -Script "runtime-go.ps1"

    Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_harness" -Name "Lunar Harness" -ExtraArgs @{ Version = $buildVersion }

    # 星月艺术工坊：与主程序平行的独立应用，使用同一发布版本号，纳入版本管理器安装包可执行层
    Invoke-SubBuild -Path "$ScriptRoot\subsystem\art_studio" -Name "Lunar ArtStudio" -ExtraArgs @{ Version = $buildVersion }

    # 媒体层随包 FFmpeg（LGPL，独立子进程）：由 lunar_harness 的引擎构建阶段部署。
    $ffmpeg = Join-Path $ScriptRoot "local_data\engine\ffmpeg\ffmpeg.exe"
    if (Test-Path $ffmpeg) {
        Write-Ok "媒体后端 FFmpeg: $ffmpeg"
    } else {
        Write-Warn "未找到随包 FFmpeg（$ffmpeg）；运行期将回落到 PATH，缺 ffmpeg 时音视频输入不可用"
    }

    # 归档工具 7-Zip（版本管理器静默调用）：部署在引擎目录，不与主程序链接。
    $sevenZip = Join-Path $ScriptRoot "local_data\engine\7zip\7z.exe"
    if (Test-Path $sevenZip) {
        Write-Ok "归档工具 7-Zip: $sevenZip"
    } else {
        Write-Warn "未找到随包 7-Zip（$sevenZip）；版本管理器可改用系统 7-Zip 或配置 paths.seven_zip"
    }

    Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_version_manager" -Name "Lunar VersionManager"
    Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_launcher" -Name "Lunar Launcher"

    # 安卓子系统：与主程序共用同一版本号；-SkipAndroid 时跳过
    if (-not $SkipAndroid) {
        Invoke-SubBuild -Path "$ScriptRoot\subsystem\lunar_build" -Name "Lunar Android" -Script "android.ps1" -ExtraArgs @{ Version = $buildVersion }
    }
    else {
        Write-Info "已跳过安卓版 (-SkipAndroid)；可单独运行 subsystem\lunar_build\android.ps1"
    }

    Write-Ok "全部构建成功完成"
}
