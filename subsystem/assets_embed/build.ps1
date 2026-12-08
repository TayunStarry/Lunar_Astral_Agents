# Lunar Assets Embed - 编译脚本
#
# 本模块是纯 Go 库：没有可执行产物，只被其它子系统 import。
# 两种模式（全仓库统一约定，见 subsystem\build_common.ps1 顶部说明）：
#   build  编译模式：编译全部包，确认资源嵌入与接口可用（不产出二进制）
#   test   单元测试模式：执行资源域 / 访问器 / go:embed 规范守卫测试
#
# 用法: .\build.ps1 [-Mode build|test]

param(
    [ValidateSet("build", "test")]
    [string]$Mode = "build",

    # 与统一构建脚本保持同一套参数；纯 Go 资源库不区分目标平台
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

Invoke-BuildScript -Name "Lunar Assets Embed" -Body {
    Write-Banner -Title "Lunar Assets Embed" -Detail "模式: $Mode"
    $Go = Resolve-Go -Purpose "构建 Lunar Assets Embed"
    $env:CGO_ENABLED = "0"

    if ($Mode -eq "test") {
        Invoke-GoTests -Go $Go -ProjectDir $ScriptDir -Name "Lunar Assets Embed"
        return
    }

    Write-Stage "编译资源嵌入模块"
    Push-Location $ScriptDir
    try {
        $exitCode = Invoke-NativeCommand { & $Go build ./... }
        if ($exitCode -ne 0) { throw "Lunar Assets Embed 编译失败，退出码 $exitCode" }
    } finally {
        Pop-Location
    }
    Write-Ok "编译通过（纯库，无独立产物）"
}
