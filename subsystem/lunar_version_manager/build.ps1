# Lunar VersionManager - 编译脚本
#
# 两种模式（全仓库统一约定，见 subsystem\build_common.ps1 顶部说明）：
#   build  编译模式：生成 icon.syso 并输出 Lunar_VersionManager.exe 到仓库根目录
#          （根 build.ps1 会依次调用全部子项目，即全量统一编译）
#   test   单元测试编译：仅编译并执行本项目单元测试，输出执行结果与覆盖率
#
# 用法: .\build.ps1 [-Mode build|test] [-TargetOS windows|linux|darwin] [-TargetArch amd64|arm64]

param(
    [ValidateSet("build", "test")]
    [string]$Mode = "build",

    [ValidateSet("windows", "linux", "darwin")]
    [string]$TargetOS = "windows",

    [ValidateSet("amd64", "arm64")]
    [string]$TargetArch = "amd64"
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

Invoke-BuildScript -Name "Lunar VersionManager" -Body {
    Write-Banner -Title "Lunar VersionManager" -Detail "模式: $Mode / 目标: $TargetOS-$TargetArch"
    $Go = Resolve-Go -Purpose "构建 Lunar VersionManager"

    if ($Mode -eq "test") {
        Invoke-GoTests -Go $Go -ProjectDir $ScriptDir -Name "Lunar VersionManager"
        return
    }

    Write-Stage "编码与图标"
    # 桌面窗口使用 WebView2（webview_go，CGO）；只有 Windows 目标需要 CGO。
    if ($TargetOS -eq "windows") {
        $env:CGO_ENABLED = "1"
        if (-not (Get-Command gcc -ErrorAction SilentlyContinue)) {
            foreach ($candidate in @("D:\mingw64\bin", "C:\mingw64\bin")) {
                if (Test-Path (Join-Path $candidate "gcc.exe")) {
                    $env:PATH = "$candidate;$env:PATH"
                    break
                }
            }
        }
    } else {
        $env:CGO_ENABLED = "0"
    }
    $env:GOOS = $TargetOS
    $env:GOARCH = $TargetArch

    $iconSource = Join-Path $ScriptDir "icon.ico"
    if ($TargetOS -eq "windows" -and (Test-Path $iconSource)) {
        Update-IconSyso -IconPath $iconSource -SysoPath (Join-Path $ScriptDir "icon.syso") `
            -Arch $TargetArch -GoPath $Go -StateDir (Join-Path $repoRoot "local_data\cache\icon-syso") | Out-Null
    }

    Write-Stage "编译"
    $binaryName = "Lunar_VersionManager.exe"
    if ($TargetOS -ne "windows") { $binaryName = "Lunar_VersionManager" }
    $outputPath = Join-Path $repoRoot $binaryName

    Push-Location $ScriptDir
    try {
        $ldflags = "-s -w"
        if ($TargetOS -eq "windows") { $ldflags += " -H windowsgui" }
        $buildArgs = @("build", "-ldflags=$ldflags", "-trimpath", "-o", $outputPath)
        $exitCode = Invoke-NativeCommand { & $Go @buildArgs }
        if ($exitCode -ne 0) { throw "Go build 失败 (exit code: $exitCode)" }
    }
    finally {
        Pop-Location
    }

    Write-Ok "版本管理器构建成功: $outputPath"
}