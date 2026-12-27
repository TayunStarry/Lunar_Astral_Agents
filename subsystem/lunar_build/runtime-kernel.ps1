#requires -Version 5.1
<#
.SYNOPSIS
    构建 Selenode 推理内核（VS 18 Insiders / Ninja / CUDA）。

.DESCRIPTION
    内核源码就在 subsystem/selenode_runtime/cpp/kernel：core + CPU 后端 + CUDA 后端，
    没有额外的第三方构建树，也没有图形后端。产物布局 out/kernel/dist/{bin,lib,include}，
    bin 下的 DLL 同时复制到 local_data/engine。
    所有依赖于内核的模块（next、图像引擎、测试）都从这里导入目标。

.PARAMETER Clean
    删除内核构建目录后重新配置。

.PARAMETER SkipCopy
    只构建，不复制 DLL 到 local_data/engine。

.PARAMETER Jobs
    并行编译任务数，默认 16。

.PARAMETER DisableCache
    关闭 ccache 编译器包装；默认使用 ccache（若本机已安装）。

.PARAMETER CcacheDebug
    将单次 ccache 诊断写入 out/logs/ccache-kernel，用于排查未命中或不支持的参数。

.PARAMETER StrictWarnings
    诊断构建：移除 kernel 旧的 /wd4005、/wd4244 等全局 MSVC 抑制；默认关闭。
#>
[CmdletBinding()]
param(
    [switch]$Clean,
    [switch]$SkipCopy,
    [switch]$DisableCache,
    [switch]$CcacheDebug,
    [switch]$StrictWarnings,
    [int]$Jobs = 16
)

$ErrorActionPreference = 'Stop'

$lunarBuild = $PSScriptRoot
$repoRoot = $lunarBuild
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot 'subsystem\build_common.ps1'))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw '未找到仓库根目录（subsystem\build_common.ps1）' }
. (Join-Path $repoRoot 'subsystem\build_common.ps1')

$selenode  = Join-Path $repoRoot 'subsystem\selenode_runtime'
$buildRoot = Join-Path $lunarBuild 'out'
$srcDir    = Join-Path $selenode 'cpp\kernel'
$outDir    = Join-Path $buildRoot 'kernel'
$distDir   = Join-Path $outDir 'dist'
$logDir    = Join-Path $buildRoot 'logs'
$cfgLog    = Join-Path $logDir 'configure_kernel.log'
$buildLog  = Join-Path $logDir 'build_kernel.log'
$destDir   = Join-Path $repoRoot 'local_data\engine'
New-Item -ItemType Directory -Force -Path $logDir | Out-Null
$useCcache = if ($DisableCache) { 'OFF' } else { 'ON' }
$strictWarningMode = if ($StrictWarnings) { 'ON' } else { 'OFF' }
if ($CcacheDebug) {
    $ccacheDebugDir = Join-Path $logDir 'ccache-kernel'
    New-Item -ItemType Directory -Force -Path $ccacheDebugDir | Out-Null
    $env:CCACHE_DEBUG = '1'
    $env:CCACHE_DEBUGDIR = $ccacheDebugDir
}

$vsInstall = 'C:\Program Files\Microsoft Visual Studio\18\Insiders'
$vsShell   = Join-Path $vsInstall 'Common7\Tools\Launch-VsDevShell.ps1'
$cudaRoot  = 'C:\Program Files\NVIDIA GPU Computing Toolkit\CUDA\v13.2'
$cudaBin   = Join-Path $cudaRoot 'bin\x64'

# nvcc 在 <CUDA_ROOT>\bin（运行库在 bin\x64）：精简 PATH 环境下显式补齐，
# 否则 Launch-VsDevShell 之后仍找不到 nvcc。
$env:PATH = (Join-Path $cudaRoot 'bin') + ';' + $cudaBin + ';' + $env:PATH
# 资源编译器（rc）等工具在 System32：精简 PATH 下同样需要显式补回。
if (Test-Path (Join-Path $env:SystemRoot 'System32')) {
    $env:PATH = (Join-Path $env:SystemRoot 'System32') + ';' + $env:PATH
}

function Show-Tail {
    param([string]$Path, [int]$Lines = 160)
    if (Test-Path $Path) {
        Write-Host "----- tail $Path -----"
        Get-Content $Path -Tail $Lines | ForEach-Object { Write-Host $_ }
    }
}

function Save-CcacheStats {
    if ($useCcache -ne 'ON') { return }
    $ccache = Get-Command ccache.exe -ErrorAction SilentlyContinue
    if (-not $ccache) { return }
    $statsPath = Join-Path $logDir 'ccache-kernel-stats.txt'
    & $ccache.Source --show-stats --verbose *> $statsPath
    & $ccache.Source --show-config *> (Join-Path $logDir 'ccache-kernel-config.txt')
    Write-Host "ccache 统计: $statsPath"
}

if (-not (Test-Path (Join-Path $srcDir 'CMakeLists.txt'))) {
    throw "找不到内核源码: $srcDir"
}
if (-not (Test-Path $vsShell)) {
    throw "找不到 VS 开发环境脚本: $vsShell"
}

Write-Host "[1/5] 加载 VS 环境: $vsInstall"
. $vsShell -VsInstallationPath $vsInstall -Arch amd64 -SkipAutomaticLocation -NoLogo
if (-not (Get-Command cl.exe -ErrorAction SilentlyContinue)) {
    throw "VS 环境加载后仍找不到 cl.exe"
}
if (-not (Get-Command nvcc.exe -ErrorAction SilentlyContinue)) {
    throw "PATH 中找不到 nvcc.exe（CUDA 13.2）"
}

if ($Clean -and (Test-Path $outDir)) {
    Write-Host "[2/5] 清理构建目录: $outDir"
    Remove-Item -Recurse -Force $outDir
}

$configureNeeded = -not (Test-Path (Join-Path $outDir 'CMakeCache.txt'))
if (-not $configureNeeded) {
    $cachedCcache = Select-String -Path (Join-Path $outDir 'CMakeCache.txt') -Pattern '^SELENODE_USE_CCACHE:BOOL=(ON|OFF)$' | Select-Object -First 1
    if (-not $cachedCcache -or $cachedCcache.Matches[0].Groups[1].Value -ne $useCcache) { $configureNeeded = $true }
    $cachedStrict = Select-String -Path (Join-Path $outDir 'CMakeCache.txt') -Pattern '^SELENODE_STRICT_WARNINGS:BOOL=(ON|OFF)$' | Select-Object -First 1
    if (-not $cachedStrict -or $cachedStrict.Matches[0].Groups[1].Value -ne $strictWarningMode) { $configureNeeded = $true }
}
if ($configureNeeded) {
    Write-Host "[2/5] 配置 CMake -> $outDir（ccache=$useCcache）"
    $configureSwitches = @(
        '-S', $srcDir, '-B', $outDir, '-G', 'Ninja',
        '-DCMAKE_BUILD_TYPE=Release',
        "-DSELENODE_USE_CCACHE=$useCcache",
        "-DSELENODE_STRICT_WARNINGS=$strictWarningMode",
        "-DCMAKE_RUNTIME_OUTPUT_DIRECTORY=$distDir\bin",
        "-DCMAKE_ARCHIVE_OUTPUT_DIRECTORY=$distDir\lib"
    )
    $configureStarted = [Diagnostics.Stopwatch]::StartNew()
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & cmake @configureSwitches *> $cfgLog
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    $configureStarted.Stop()
    if ($code -ne 0) {
        Show-Tail $cfgLog 200
        throw "CMake 配置失败，退出码 $code（日志: $cfgLog）"
    }
    Write-Host ("      配置耗时: {0:N1} s" -f $configureStarted.Elapsed.TotalSeconds)
} else {
    Write-Host "[2/5] 复用已有构建目录（ccache=$useCcache；如需重配请加 -Clean）"
}

$clPath = (Get-Command cl.exe).Source
Sync-MsvcShowIncludesPrefix -BuildDir $outDir -ClPath $clPath
if (-not (Test-MsvcShowIncludesPrefix -BuildDir $outDir -ClPath $clPath)) {
    throw "构建目录 $outDir 的 Ninja 头文件依赖前缀已损坏（msvc_deps_prefix 与 cl.exe 输出编码不一致）：ninja 不会记录头文件依赖，头文件改动后的增量构建会混用旧对象并导致运行期堆损坏。请使用 -Clean 重新构建，或删除 $outDir 后重试。"
}

Write-Host "[3/5] 构建内核（parallel=$Jobs, ccache=$useCcache）"
$buildStarted = [Diagnostics.Stopwatch]::StartNew()
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& cmake --build $outDir --parallel $Jobs *> $buildLog
$code = $LASTEXITCODE
$ErrorActionPreference = $prevEap
$buildStarted.Stop()
Write-Host ("      构建耗时: {0:N1} s（退出码 {1}）" -f $buildStarted.Elapsed.TotalSeconds, $code)
if ($code -ne 0) {
    Show-Tail $buildLog 240
    throw "构建失败，退出码 $code（日志: $buildLog）"
}
Save-CcacheStats

# 构建树保留 bin/lib 子目录；dist 是给消费方的稳定布局。
$builtBin = Join-Path $outDir 'bin'
$builtLib = Join-Path $outDir 'lib'
$distBin  = Join-Path $distDir 'bin'
$distLib  = Join-Path $distDir 'lib'
if (-not (Test-Path (Join-Path $builtBin 'selenode_kernel.dll'))) {
    Show-Tail $buildLog 120
    throw "构建成功但未找到 selenode_kernel.dll（$builtBin）"
}
New-Item -ItemType Directory -Force -Path $distBin | Out-Null
New-Item -ItemType Directory -Force -Path $distLib | Out-Null
Copy-Item -Force (Join-Path $builtBin '*.dll') $distBin
if (Test-Path (Join-Path $builtLib '*.lib')) {
    Copy-Item -Force (Join-Path $builtLib '*.lib') $distLib
}

# 头文件随产物一起发布，消费方只依赖 dist 目录。
$incDir = Join-Path $distDir 'include'
New-Item -ItemType Directory -Force -Path $incDir | Out-Null
Copy-Item -Force (Join-Path $srcDir 'include\*.h') $incDir

$totalMb = [math]::Round(((Get-ChildItem (Join-Path $distDir 'bin') -Filter *.dll | Measure-Object Length -Sum).Sum / 1MB), 1)
Write-Host "[4/5] 内核产物: $distDir\bin ($totalMb MB)"
Get-ChildItem (Join-Path $distDir 'bin') -Filter *.dll |
    Select-Object Name, @{n = 'MB'; e = { [math]::Round($_.Length / 1MB, 1) } } | Format-Table -AutoSize

if ($SkipCopy) {
    Write-Host "[5/5] -SkipCopy：跳过复制"
    exit 0
}

New-Item -ItemType Directory -Force -Path $destDir | Out-Null
Get-ChildItem (Join-Path $distDir 'bin') -Filter *.dll | ForEach-Object {
    Copy-Item -Force $_.FullName (Join-Path $destDir $_.Name)
    Write-Host "已复制 $($_.Name)"
}

$cudaDeps = @('cudart64_13.dll', 'cublas64_13.dll', 'cublasLt64_13.dll')
foreach ($dep in $cudaDeps) {
    $src = Join-Path $cudaBin $dep
    if (-not (Test-Path $src)) {
        throw "缺少 CUDA 运行库: $src"
    }
    Copy-Item -Force $src (Join-Path $destDir $dep)
}
$jit = Join-Path $cudaBin 'nvJitLink_130_0.dll'
if (Test-Path $jit) {
    Copy-Item -Force $jit (Join-Path $destDir 'nvJitLink_130_0.dll')
}

# VC++ 运行库随包携带：目标机器没装可再发行包时原生库会加载失败。
Copy-VCRuntime -DestDir $destDir

Write-Host "[5/5] 完成。输出目录: $destDir"
exit 0
