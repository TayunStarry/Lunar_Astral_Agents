# Lunar Publisher - 编译脚本
# 输出 Lunar_Publisher.exe 到仓库根目录（与主程序同一层）。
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

$repoRoot = $ScriptDir
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot "subsystem\build_common.ps1"))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
. (Join-Path $repoRoot "subsystem\build_common.ps1")
$Go = Resolve-Go -Purpose "构建 Lunar Publisher"

function Build-IconIfNeeded {
    if ($TargetOS -ne "windows" -or -not (Test-Path (Join-Path $ScriptDir "icon.ico"))) {
        return
    }
    if (Test-Path (Join-Path $ScriptDir "icon.syso")) {
        return
    }
    if (-not (Get-Command rsrc -ErrorAction SilentlyContinue)) {
        Write-Host "  [WARN] 未找到 rsrc，跳过图标嵌入" -ForegroundColor Yellow
        return
    }
    & rsrc -ico icon.ico -o icon.syso
    if ($LASTEXITCODE -ne 0) { throw "rsrc 图标编译失败" }
}

try {
    $env:CGO_ENABLED = "0"
    $env:GOOS = $TargetOS
    $env:GOARCH = $TargetArch

    Push-Location $ScriptDir
    try {
        Build-IconIfNeeded
    }
    finally {
        Pop-Location
    }

    $binaryName = "Lunar_Publisher.exe"
    if ($TargetOS -ne "windows") { $binaryName = "Lunar_Publisher" }
    $outputPath = Join-Path $repoRoot $binaryName

    Push-Location $ScriptDir
    try {
        & $Go build -ldflags="-s -w" -trimpath -o $outputPath 2>&1 | Out-Host
        if ($LASTEXITCODE -ne 0) { throw "Go build 失败" }
    }
    finally {
        Pop-Location
    }

    Write-Host "发布器构建成功: $outputPath" -ForegroundColor Green
}
catch {
    Write-Host "`n[ERROR] 发布器构建失败: $_" -ForegroundColor Red
    exit 1
}


