#requires -Version 5.1
<#
.SYNOPSIS
    构建新运行时（Selenode Next）并部署到 local_data/engine。

.DESCRIPTION
    使用 out/kernel/dist 的共享内核产物，构建树固定为 out/next，
    不影响源工程中的其他 CMake 目标。
    构建完成后把 selenode_runtime.dll 及其 ggml/CUDA 运行依赖复制到
    local_data/engine，文件名不带序号，与装载约定一致。
    测试运行前把 local_data/engine 放到 PATH 最前：ggml.dll 的 CUDA/Vulkan
    后端与 CUDA 运行库都在那里，缺了会在加载阶段失败。

.PARAMETER Clean
    删除 out/next 后重新配置。

.PARAMETER SkipTest
    只构建，不运行 op_conformance。

.PARAMETER SkipDeploy
    只构建，不复制到 local_data/engine。

.PARAMETER Jobs
    并行编译任务数，默认 16。

.PARAMETER DisableCache
    关闭 ccache 编译器包装；默认使用 ccache（若本机已安装）。

.PARAMETER CcacheDebug
    将单次 ccache 诊断写入 out/logs/ccache-next，用于排查未命中或不支持的参数。

.PARAMETER EnablePch
    为少数 C++ 重型 target 启用实验性预编译头；默认关闭，需实测收益。
#>
[CmdletBinding()]
param(
    [switch]$Clean,
    [switch]$SkipTest,
    [switch]$SkipDeploy,
    [switch]$DisableCache,
    [switch]$CcacheDebug,
    [switch]$EnablePch,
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

$selenode   = Join-Path $repoRoot 'subsystem\selenode_runtime'
$buildRoot  = Join-Path $lunarBuild 'out'
$srcDir     = Join-Path $selenode 'cpp\next'
$outDir     = Join-Path $buildRoot 'next'
$kernelDist = Join-Path $buildRoot 'kernel\dist'
$logDir     = Join-Path $buildRoot 'logs'
$cfgLog     = Join-Path $logDir 'configure_next.log'
$buildLog   = Join-Path $logDir 'build_next.log'
New-Item -ItemType Directory -Force -Path $logDir | Out-Null
$useCcache = if ($DisableCache) { 'OFF' } else { 'ON' }
$usePch = if ($EnablePch) { 'ON' } else { 'OFF' }
if ($CcacheDebug) {
    $ccacheDebugDir = Join-Path $logDir 'ccache-next'
    New-Item -ItemType Directory -Force -Path $ccacheDebugDir | Out-Null
    $env:CCACHE_DEBUG = '1'
    $env:CCACHE_DEBUGDIR = $ccacheDebugDir
}

$vsInstall = 'C:\Program Files\Microsoft Visual Studio\18\Insiders'
$vsShell   = Join-Path $vsInstall 'Common7\Tools\Launch-VsDevShell.ps1'
if (-not (Test-Path $vsShell)) { throw "找不到 VS 开发环境脚本: $vsShell" }

$kernelBin = Join-Path $kernelDist 'bin'
$cudaBin = 'C:\Program Files\NVIDIA GPU Computing Toolkit\CUDA\v13.2\bin\x64'
$destDir = Join-Path $repoRoot 'local_data\engine'

function Show-Tail {
    param([string]$Path, [int]$Lines = 120)
    if (Test-Path $Path) {
        Write-Host "----- tail $Path -----"
        Get-Content $Path -Tail $Lines | ForEach-Object { Write-Host $_ }
    }
}

function Save-CcacheStats {
    if ($useCcache -ne 'ON') { return }
    $ccache = Get-Command ccache.exe -ErrorAction SilentlyContinue
    if (-not $ccache) { return }
    $statsPath = Join-Path $logDir 'ccache-next-stats.txt'
    & $ccache.Source --show-stats --verbose *> $statsPath
    & $ccache.Source --show-config *> (Join-Path $logDir 'ccache-next-config.txt')
    Write-Host "ccache 统计: $statsPath"
}

Write-Host "[1/5] 加载 VS 环境: $vsInstall"
. $vsShell -VsInstallationPath $vsInstall -Arch amd64 -SkipAutomaticLocation -NoLogo

if ($Clean -and (Test-Path $outDir)) {
    Write-Host "[2/5] 清理构建目录: $outDir"
    Remove-Item -Recurse -Force $outDir
}

$configureNeeded = -not (Test-Path (Join-Path $outDir 'CMakeCache.txt'))
if (-not $configureNeeded) {
    $cachedCcache = Select-String -Path (Join-Path $outDir 'CMakeCache.txt') -Pattern '^SELENODE_USE_CCACHE:BOOL=(ON|OFF)$' | Select-Object -First 1
    if (-not $cachedCcache -or $cachedCcache.Matches[0].Groups[1].Value -ne $useCcache) { $configureNeeded = $true }
    $cachedPch = Select-String -Path (Join-Path $outDir 'CMakeCache.txt') -Pattern '^SELENODE_ENABLE_PCH:BOOL=(ON|OFF)$' | Select-Object -First 1
    if (-not $cachedPch -or $cachedPch.Matches[0].Groups[1].Value -ne $usePch) { $configureNeeded = $true }
}
if ($configureNeeded) {
    Write-Host "[3/5] 配置 CMake -> $outDir（ccache=$useCcache, pch=$usePch）"
    $configureSwitches = @(
        '-S', $srcDir, '-B', $outDir, '-G', 'Ninja',
        '-DCMAKE_BUILD_TYPE=Release',
        "-DSELENODE_KERNEL_DIST=$kernelDist",
        "-DSELENODE_USE_CCACHE=$useCcache",
        "-DSELENODE_ENABLE_PCH=$usePch"
    )
    $configureStarted = [Diagnostics.Stopwatch]::StartNew()
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & cmake @configureSwitches *> $cfgLog
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    $configureStarted.Stop()
    if ($code -ne 0) {
        Show-Tail $cfgLog 160
        throw "CMake 配置失败，退出码 $code（日志: $cfgLog）"
    }
    Write-Host ("      配置耗时: {0:N1} s" -f $configureStarted.Elapsed.TotalSeconds)
} else {
    Write-Host "[3/5] 复用已有构建目录（ccache=$useCcache, pch=$usePch；如需重配请加 -Clean）"
}

$cl = Get-Command cl.exe -ErrorAction SilentlyContinue
if ($cl) {
    Sync-MsvcShowIncludesPrefix -BuildDir $outDir -ClPath $cl.Source
    if (-not (Test-MsvcShowIncludesPrefix -BuildDir $outDir -ClPath $cl.Source)) {
        throw "构建目录 $outDir 的 Ninja 头文件依赖前缀已损坏（msvc_deps_prefix 与 cl.exe 输出编码不一致）：ninja 不会记录头文件依赖，头文件改动后的增量构建会混用旧对象并导致运行期堆损坏。请使用 -Clean 重新构建，或删除 $outDir 后重试。"
    }
}

Write-Host "[4/5] 构建 next 目标（parallel=$Jobs, ccache=$useCcache）"
$buildStarted = [Diagnostics.Stopwatch]::StartNew()
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& cmake --build $outDir --parallel $Jobs *> $buildLog
$code = $LASTEXITCODE
$ErrorActionPreference = $prevEap
$buildStarted.Stop()
Write-Host ("      构建耗时: {0:N1} s（退出码 {1}）" -f $buildStarted.Elapsed.TotalSeconds, $code)
if ($code -ne 0) {
    Show-Tail $buildLog 200
    throw "构建失败，退出码 $code（日志: $buildLog）"
}
Save-CcacheStats

$runtime = Join-Path $outDir 'selenode_runtime.dll'
if (-not (Test-Path $runtime)) { throw "构建成功但未找到 $runtime" }

# 部署：主库不带序号，ggml 系列与 CUDA 运行库同批覆盖，避免新旧版本错配。
if (-not $SkipDeploy) {
    Write-Host "[5/5] 部署 -> $destDir"
    New-Item -ItemType Directory -Force -Path $destDir | Out-Null
    Copy-Item -Force $runtime (Join-Path $destDir 'selenode_runtime.dll')
    Write-Host "已复制 selenode_runtime.dll"

    # 旧序号库（_2.._9）已并入主库，部署时清掉，避免运行期误装两套实现。
    foreach ($name in @('selenode_runtime_2.dll', 'selenode_runtime_3.dll', 'selenode_runtime_4.dll',
                        'selenode_runtime_5.dll', 'selenode_runtime_6.dll', 'selenode_runtime_9.dll')) {
        $stale = Join-Path $destDir $name
        if (Test-Path $stale) {
            Remove-Item -Force $stale
            Write-Host "已移除旧序号库 $name"
        }
    }

    # 历史侧车产物不再分发：部署时清掉，避免运行期误装两套实现。
    foreach ($stale in @('selenode_runtime_ort.dll', 'onnxruntime.dll', 'onnxruntime_providers_shared.dll')) {
        $path = Join-Path $destDir $stale
        if (Test-Path $path) { Remove-Item -Force $path; Write-Host "已移除旧产物 $stale" }
    }

    foreach ($name in @('selenode_kernel.dll', 'selenode_kernel_base.dll',
                        'selenode_kernel_cpu.dll', 'selenode_kernel_cuda.dll')) {
        $src = Join-Path $kernelBin $name
        if (-not (Test-Path $src)) { throw "缺少共享内核产物: $src（先运行 runtime-kernel.ps1）" }
        Copy-Item -Force $src (Join-Path $destDir $name)
        Write-Host "已复制 $name"
    }
    # 旧内核产物与 Vulkan 加载器不再分发，部署时清掉。
    foreach ($stale in @('ggml.dll', 'ggml-base.dll', 'ggml-cpu.dll', 'ggml-cuda.dll',
                         'ggml-vulkan.dll', 'vulkan-1.dll')) {
        $path = Join-Path $destDir $stale
        if (Test-Path $path) { Remove-Item -Force $path; Write-Host "已移除旧产物 $stale" }
    }
    # CUDA 运行库必须同时就位，否则内核的 CUDA 后端加载失败。
    foreach ($name in @('cudart64_13.dll', 'cublas64_13.dll', 'cublasLt64_13.dll', 'nvJitLink_130_0.dll')) {
        $src = Join-Path $cudaBin $name
        if (Test-Path $src) {
            Copy-Item -Force $src (Join-Path $destDir $name)
            Write-Host "已复制 $name"
        }
    }
} else {
    Write-Host "[5/5] -SkipDeploy：跳过部署"
}

if ($SkipTest) {
    Write-Host "构建完成: $runtime（-SkipTest：跳过运行）"
    exit 0
}

$exe = Join-Path $outDir 'op_conformance.exe'
if (-not (Test-Path $exe)) { throw "构建成功但未找到 $exe" }

Write-Host "运行 $exe"
$env:PATH = $destDir + ';' + $env:PATH
& $exe
exit $LASTEXITCODE
