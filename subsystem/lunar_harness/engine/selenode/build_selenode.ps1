#requires -Version 5.1
<#
.SYNOPSIS
    构建 Selenode 原生层 selenode_runtime_1.dll（CUDA 13.2 / VS 18 Insiders / Ninja）。

.PARAMETER Clean
    删除 out 构建目录后重新配置。

.PARAMETER SkipCopy
    只构建，不复制 DLL 与 CUDA 运行库。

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
$cppDir    = Join-Path $selenode 'cpp'
$outDir    = Join-Path $buildRoot 'out'
$cfgLog    = Join-Path $buildRoot 'configure.log'
$buildLog  = Join-Path $buildRoot 'build.log'

$repoRoot = $selenode
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot 'subsystem\build_common.ps1'))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw '未找到仓库根目录（subsystem\build_common.ps1）' }

$vsInstall = 'C:\Program Files\Microsoft Visual Studio\18\Insiders'
$vsShell   = Join-Path $vsInstall 'Common7\Tools\Launch-VsDevShell.ps1'
$cudaBin   = 'C:\Program Files\NVIDIA GPU Computing Toolkit\CUDA\v13.2\bin\x64'
# nvcc 在 <CUDA_ROOT>\bin：精简 PATH 环境下显式补齐。
$cudaRoot  = 'C:\Program Files\NVIDIA GPU Computing Toolkit\CUDA\v13.2'
$env:PATH  = (Join-Path $cudaRoot 'bin') + ';' + $cudaBin + ';' + $env:PATH
if (Test-Path (Join-Path $env:SystemRoot 'System32')) {
    $env:PATH = (Join-Path $env:SystemRoot 'System32') + ';' + $env:PATH
}
$destDir   = Join-Path $repoRoot 'local_data\engine'

function Show-Tail {
    param([string]$Path, [int]$Lines = 160)
    if (Test-Path $Path) {
        Write-Host "----- tail $Path -----"
        Get-Content $Path -Tail $Lines | ForEach-Object { Write-Host $_ }
    }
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

$cacheFile = Join-Path $outDir 'CMakeCache.txt'
$ggmlPrefix = Join-Path $buildRoot 'ggml\dist'
if (-not (Test-Path (Join-Path $ggmlPrefix 'lib\ggml.lib'))) {
    throw "缺少共享 ggml：先运行 build_ggml.ps1（期望 $ggmlPrefix）"
}
if (-not (Test-Path $cacheFile)) {
    Write-Host "[2/5] 配置 CMake -> $outDir"
    # 原生命令把状态信息写到 stderr；PS 5.1 在 Stop 模式下会把它当成终止错误。
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & cmake -S $cppDir -B $outDir -G Ninja `
        -DCMAKE_BUILD_TYPE=Release `
        -DCMAKE_CUDA_ARCHITECTURES="75-virtual;80-virtual;86-real;89-real;120-real" `
        "-DHT_GGML_PREFIX=$ggmlPrefix" *> $cfgLog
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    if ($code -ne 0) {
        Show-Tail $cfgLog 200
        throw "CMake 配置失败，退出码 $code（日志: $cfgLog）"
    }
} else {
    Write-Host "[2/5] 复用已有构建目录（如需重配请加 -Clean）"
}

Write-Host "[3/5] 构建 selenode_runtime_1（parallel=$Jobs）"
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& cmake --build $outDir --target selenode_runtime_1 --parallel $Jobs *> $buildLog
$code = $LASTEXITCODE
$ErrorActionPreference = $prevEap
if ($code -ne 0) {
    Show-Tail $buildLog 240
    throw "构建失败，退出码 $code（日志: $buildLog）"
}

$dll = Join-Path $outDir 'bin\selenode_runtime_1.dll'
if (-not (Test-Path $dll)) {
    $found = Get-ChildItem -Path $outDir -Recurse -Filter 'selenode_runtime_1.dll' -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if ($found) { $dll = $found.FullName }
}
if (-not (Test-Path $dll)) {
    Show-Tail $buildLog 120
    throw "构建成功但未找到 selenode_runtime_1.dll"
}

Write-Host "[4/5] DLL: $dll ($([math]::Round((Get-Item $dll).Length / 1MB, 1)) MB)"

if ($SkipCopy) {
    Write-Host "[5/5] -SkipCopy：跳过复制"
    Write-Host "构建完成: $dll"
    exit 0
}

New-Item -ItemType Directory -Force -Path $destDir | Out-Null
Copy-Item -Force $dll (Join-Path $destDir 'selenode_runtime_1.dll')
Write-Host "已复制 DLL -> $destDir"

$cudaDeps = @('cudart64_13.dll', 'cublas64_13.dll', 'cublasLt64_13.dll')
foreach ($dep in $cudaDeps) {
    $src = Join-Path $cudaBin $dep
    if (-not (Test-Path $src)) {
        throw "缺少 CUDA 运行库: $src"
    }
    Copy-Item -Force $src (Join-Path $destDir $dep)
    Write-Host "已复制 $dep"
}
# cuBLAS 13 在部分路径上通过 nvJitLink 生成内核；存在则一并带上。
$jit = Join-Path $cudaBin 'nvJitLink_130_0.dll'
if (Test-Path $jit) {
    Copy-Item -Force $jit (Join-Path $destDir 'nvJitLink_130_0.dll')
    Write-Host "已复制 nvJitLink_130_0.dll"
}

Write-Host "[5/5] 完成。输出目录: $destDir"
Get-ChildItem $destDir -Filter '*.dll' | Select-Object Name, Length | Format-Table -AutoSize
exit 0
