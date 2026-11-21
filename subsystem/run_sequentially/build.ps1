# RunSequentially（依律执行）- 编译脚本
# 将按序启动 exe / bat / ps1 的启动器编译为 RunSequentially.exe，输出到本目录，
# 与默认配置 run_sequentially.json 同层，双击或命令行均可直接运行。
#
# 用法: .\build.ps1 [-TargetOS windows|linux|darwin] [-TargetArch amd64|arm64]

param(
    [ValidateSet("windows", "linux", "darwin")]
    [string]$TargetOS = "windows",

    [ValidateSet("amd64", "arm64")]
    [string]$TargetArch = "amd64"
)

$ErrorActionPreference = "Stop"
$ScriptDir = $PSScriptRoot

# 载入共享构建辅助（Go 工具链定位）
$repoRoot = $ScriptDir
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot "subsystem\build_common.ps1"))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
. (Join-Path $repoRoot "subsystem\build_common.ps1")
$Go = Resolve-Go -Purpose "构建 RunSequentially"

# ---------- 编译主流程 ----------
try {
    # 纯标准库、无 CGO 依赖
    $env:CGO_ENABLED = "0"
    $env:GOOS = $TargetOS
    $env:GOARCH = $TargetArch

    $binaryName = "RunSequentially.exe"
    if ($TargetOS -ne "windows") { $binaryName = "RunSequentially" }
    $outputPath = Join-Path $ScriptDir $binaryName

    Push-Location $ScriptDir
    try {
        & $Go build -ldflags="-s -w" -trimpath -o $outputPath 2>&1 | Out-Host
        if ($LASTEXITCODE -ne 0) { throw "Go build 失败" }
    }
    finally {
        Pop-Location
    }

    Write-Host "依律执行构建成功: $outputPath" -ForegroundColor Green
}
catch {
    Write-Host "`n[ERROR] 依律执行构建失败: $_" -ForegroundColor Red
    exit 1
}
