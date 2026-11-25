#requires -Version 5.1
<#
.SYNOPSIS
    构建 selenode_runtime_5.dll（minimaxmusic.cpp / MiniMax Music 3 / VS 18 Insiders / Ninja）。

.DESCRIPTION
    链接 build_ggml.ps1 产出的共享 ggml，不再自带 ggml 副本。
    上游五个 GGUF 组件由 models.yaml 的 minimax_music3 条目登记。

.PARAMETER Clean
    删除构建目录后重新配置。

.PARAMETER SkipCopy
    只构建，不复制 DLL。

.PARAMETER Jobs
    并行编译任务数，默认 16。
#>
[CmdletBinding()]
param(
    [switch]$Clean,
    [switch]$SkipCopy,
    [int]$Jobs = 16
)

$ErrorActionPreference = 'Stop'

$selenode  = $PSScriptRoot
$buildRoot = Join-Path $selenode 'build'
$cppDir    = Join-Path $selenode 'cpp\minimax_music'
$outDir    = Join-Path $buildRoot 'out_minimax_music'
$cfgLog    = Join-Path $buildRoot 'configure_minimax_music.log'
$buildLog  = Join-Path $buildRoot 'build_minimax_music.log'
$ggmlPrefix = Join-Path $buildRoot 'ggml\dist'

$repoRoot = $selenode
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot 'subsystem\build_common.ps1'))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw '未找到仓库根目录（subsystem\build_common.ps1）' }

$destDir = Join-Path $repoRoot 'local_data\engine'

function Show-Tail {
    param([string]$Path, [int]$Lines = 160)
    if (Test-Path $Path) {
        Write-Host "----- tail $Path -----"
        Get-Content $Path -Tail $Lines | ForEach-Object { Write-Host $_ }
    }
}

if (-not (Test-Path (Join-Path $cppDir 'CMakeLists.txt'))) {
    throw "找不到音乐工程: $cppDir"
}
$mm3Dir = Join-Path $selenode 'cpp\third_party\minimaxmusic.cpp'
if (-not (Test-Path (Join-Path $mm3Dir 'src\pipeline.cpp'))) {
    throw "缺少上游源码：$mm3Dir（应包含 minimaxmusic.cpp 的 src/vendor/mp3）"
}
if (-not (Test-Path (Join-Path $ggmlPrefix 'lib\ggml.lib'))) {
    throw "缺少共享 ggml：先运行 build_ggml.ps1（期望 $ggmlPrefix）"
}

$cmakeArgs = @(
    '-S', $cppDir, '-B', $outDir, '-G', 'Ninja', '-DCMAKE_BUILD_TYPE=Release',
    "-DHT_GGML_PREFIX=$ggmlPrefix"
)

$vsInstall = 'C:\Program Files\Microsoft Visual Studio\18\Insiders'
$vsShell   = Join-Path $vsInstall 'Common7\Tools\Launch-VsDevShell.ps1'
if (-not (Test-Path $vsShell)) { throw "找不到 VS 开发环境脚本: $vsShell" }
Write-Host "[1/5] 加载 VS 环境: $vsInstall"
. $vsShell -VsInstallationPath $vsInstall -Arch amd64 -SkipAutomaticLocation -NoLogo
if (-not (Get-Command cl.exe -ErrorAction SilentlyContinue)) {
    throw "VS 环境加载后仍找不到 cl.exe"
}

if ($Clean -and (Test-Path $outDir)) {
    Write-Host "[2/5] 清理构建目录: $outDir"
    Remove-Item -Recurse -Force $outDir
}

$cacheFile = Join-Path $outDir 'CMakeCache.txt'
if (-not (Test-Path $cacheFile)) {
    Write-Host "[2/5] 配置 CMake -> $outDir"
    # 原生命令把状态信息写到 stderr；PS 5.1 在 Stop 模式下会把它当成终止错误。
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & cmake @cmakeArgs *> $cfgLog
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    if ($code -ne 0) {
        Show-Tail $cfgLog 200
        throw "CMake 配置失败，退出码 $code（日志: $cfgLog）"
    }
} else {
    Write-Host "[2/5] 复用已有构建目录（如需重配请加 -Clean）"
}

Write-Host "[3/5] 构建 selenode_runtime_5（parallel=$Jobs）"
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& cmake --build $outDir --target selenode_runtime_5 --parallel $Jobs *> $buildLog
$code = $LASTEXITCODE
$ErrorActionPreference = $prevEap
if ($code -ne 0) {
    Show-Tail $buildLog 260
    throw "构建失败，退出码 $code（日志: $buildLog）"
}

$dll = Join-Path $outDir 'bin\selenode_runtime_5.dll'
if (-not (Test-Path $dll)) {
    $found = Get-ChildItem -Path $outDir -Recurse -Filter 'selenode_runtime_5.dll' -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if ($found) { $dll = $found.FullName }
}
if (-not (Test-Path $dll)) {
    Show-Tail $buildLog 160
    throw "构建成功但未找到 selenode_runtime_5.dll"
}

Write-Host "[4/5] DLL: $dll ($([math]::Round((Get-Item $dll).Length / 1MB, 1)) MB)"

if ($SkipCopy) {
    Write-Host "[5/5] -SkipCopy：跳过复制"
    Write-Host "构建完成: $dll"
    exit 0
}

New-Item -ItemType Directory -Force -Path $destDir | Out-Null
Copy-Item -Force $dll (Join-Path $destDir 'selenode_runtime_5.dll')
Write-Host "已复制 DLL -> $destDir"

Write-Host "[5/5] 完成。输出目录: $destDir"
Get-ChildItem $destDir -Filter 'selenode_runtime_5.dll' | Select-Object Name, Length | Format-Table -AutoSize
exit 0
