#requires -Version 5.1
<#
.SYNOPSIS
    构建 Selenode 推理内核（VS 18 Insiders / Ninja / CUDA）。

.DESCRIPTION
    内核源码就在 cpp/kernel：core + CPU 后端 + CUDA 后端，没有额外的第三方
    构建树，也没有图形后端。产物布局 build/kernel/dist/{bin,lib,include}，
    bin 下的 DLL 同时复制到 local_data/engine。
    所有依赖于内核的模块（next、图像引擎、测试）都从这里导入目标。

.PARAMETER Clean
    删除内核构建目录后重新配置。

.PARAMETER SkipCopy
    只构建，不复制 DLL 到 local_data/engine。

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
$srcDir    = Join-Path $selenode 'cpp\kernel'
$outDir    = Join-Path $buildRoot 'kernel'
$distDir   = Join-Path $outDir 'dist'
$cfgLog    = Join-Path $buildRoot 'configure_kernel.log'
$buildLog  = Join-Path $buildRoot 'build_kernel.log'

$repoRoot = $selenode
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot 'subsystem\build_common.ps1'))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw '未找到仓库根目录（subsystem\build_common.ps1）' }
. (Join-Path $repoRoot 'subsystem\build_common.ps1')
$destDir = Join-Path $repoRoot 'local_data\engine'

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

if (-not (Test-Path (Join-Path $outDir 'CMakeCache.txt'))) {
    Write-Host "[2/5] 配置 CMake -> $outDir"
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & cmake -S $srcDir -B $outDir -G Ninja `
        -DCMAKE_BUILD_TYPE=Release `
        -DCMAKE_RUNTIME_OUTPUT_DIRECTORY="$distDir\bin" `
        -DCMAKE_ARCHIVE_OUTPUT_DIRECTORY="$distDir\lib" `
        *> $cfgLog
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    if ($code -ne 0) {
        Show-Tail $cfgLog 200
        throw "CMake 配置失败，退出码 $code（日志: $cfgLog）"
    }
} else {
    Write-Host "[2/5] 复用已有构建目录（如需重配请加 -Clean）"
}

Write-Host "[3/5] 构建内核（parallel=$Jobs）"
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& cmake --build $outDir --parallel $Jobs *> $buildLog
$code = $LASTEXITCODE
$ErrorActionPreference = $prevEap
if ($code -ne 0) {
    Show-Tail $buildLog 240
    throw "构建失败，退出码 $code（日志: $buildLog）"
}

# 构建树把产物写在 <build>/kernel/{bin,lib}；dist 是给消费方的稳定布局。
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
