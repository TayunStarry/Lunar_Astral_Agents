#requires -Version 5.1
<#
.SYNOPSIS
    构建 selenode_runtime_9.dll（GPT-SoVITS-cpp / ONNX Runtime / Ninja）。

.DESCRIPTION
    与 1~4 号库同一套 ht_* C ABI，但上游是 ONNX Runtime SDK，不链接共享 ggml。
    构建前需准备 ONNX Runtime Windows 开发包（include/ + lib/onnxruntime.lib + bin/）。

.PARAMETER OnnxRuntimePath
    ONNX Runtime 开发包根目录，默认 build\onnxruntime。

.PARAMETER Cuda
    启用 CUDA（需要 CUDA Toolkit 与 GPU 版 ONNX Runtime）。

.PARAMETER Clean
    删除构建目录后重新配置。

.PARAMETER SkipCopy
    只构建，不复制 DLL 与运行库。

.PARAMETER Jobs
    并行编译任务数，默认 16。
#>
[CmdletBinding()]
param(
    [string]$OnnxRuntimePath = '',
    [switch]$Cuda,
    [switch]$Clean,
    [switch]$SkipCopy,
    [int]$Jobs = 16
)

$ErrorActionPreference = 'Stop'

$selenode   = $PSScriptRoot
# 所有 CMake 构建树统一收敛到 engine\selenode\build；gpt_sovits 的
# sentencepiece / boost / tokenizers-cpp 目录最深，输出目录名保持简短。
$buildRoot  = Join-Path $selenode 'build'
$cppDir     = Join-Path $selenode 'cpp\gpt_sovits'
$vendorDir  = Join-Path $selenode 'cpp\third_party\gpt-sovits-cpp'
$outDir     = Join-Path $buildRoot 'out_gpt_sovits'
$cfgLog     = Join-Path $buildRoot 'configure_gpt_sovits.log'
$buildLog   = Join-Path $buildRoot 'build_gpt_sovits.log'

if ($buildRoot.Length -gt 70) {
    Write-Warning "构建根目录较长（$buildRoot），可能触发对象路径上限"
}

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

# ---------------------------------------------------------------- 依赖检查
if (-not (Test-Path (Join-Path $vendorDir 'CMakeLists.txt'))) {
    throw "缺少上游源码：$vendorDir（应包含 GPT-SoVITS-cpp 的 CMakeLists.txt/include/src）"
}
if (-not (Test-Path (Join-Path $vendorDir 'cmake\base.cmake'))) {
    throw "缺少 cmake-scripts：$vendorDir\cmake（按 .gitmodules 的 CppModules/cmake-scripts 补齐）"
}

$requiredSubmodules = @(
    'nlohmannjson', 'cpp-pinyin', 'boost-cmake', 'tokenizers-cpp', 'libsndfile',
    'cppjieba', 'libsamplerate', 'cld2-cmake', 'xtl', 'xtensor-blas', 'xtensor',
    'fmt', 'utfcpp', 'xsimd', 'cpptrace'
)
$missing = @()
foreach ($name in $requiredSubmodules) {
    if (-not (Test-Path (Join-Path $vendorDir ("third_party\$name\CMakeLists.txt")))) {
        $missing += $name
    }
}
# SRELL 是单头文件库，没有 CMakeLists。
if (-not (Test-Path (Join-Path $vendorDir 'third_party\SRELL\srell.hpp'))) {
    $missing += 'SRELL'
}
if ($missing.Count -gt 0) {
    throw ("上游子模块不完整，缺少: {0}`n请按 {1}\.gitmodules 把这些仓库放到 third_party 对应目录。" -f
        ($missing -join ', '), $vendorDir)
}

$ortRoot = if ($OnnxRuntimePath) { $OnnxRuntimePath } else { Join-Path $buildRoot 'onnxruntime' }
if (-not (Test-Path (Join-Path $ortRoot 'include\onnxruntime_cxx_api.h'))) {
    throw "缺少 ONNX Runtime 头文件：$ortRoot\include\onnxruntime_cxx_api.h（可用 -OnnxRuntimePath 指定）"
}
if (-not (Test-Path (Join-Path $ortRoot 'lib\onnxruntime.lib'))) {
    throw "缺少 ONNX Runtime 导入库：$ortRoot\lib\onnxruntime.lib"
}
$ortRoot = (Resolve-Path -LiteralPath $ortRoot).Path

# tokenizers-cpp 的 tokenizers_c 是 Rust 库，CMake 配置期就要找到 cargo。
if (-not (Get-Command cargo.exe -ErrorAction SilentlyContinue)) {
    throw "找不到 cargo：tokenizers-cpp 需要 Rust 工具链（安装后把 %USERPROFILE%\.cargo\bin 加入 PATH）"
}

$cmakeArgs = @(
    '-S', $cppDir, '-B', $outDir, '-G', 'Ninja', '-DCMAKE_BUILD_TYPE=Release',
    "-DHT_GSV_ONNXRUNTIME_PATH=$ortRoot",
    ("-DHT_GSV_CUDA=" + $(if ($Cuda) { 'ON' } else { 'OFF' }))
)

$vsInstall = 'C:\Program Files\Microsoft Visual Studio\18\Insiders'
$vsShell   = Join-Path $vsInstall 'Common7\Tools\Launch-VsDevShell.ps1'
if (-not (Test-Path $vsShell)) { throw "找不到 VS 开发环境脚本: $vsShell" }
Write-Host "[1/6] 加载 VS 环境: $vsInstall"
. $vsShell -VsInstallationPath $vsInstall -Arch amd64 -SkipAutomaticLocation -NoLogo
if (-not (Get-Command cl.exe -ErrorAction SilentlyContinue)) {
    throw "VS 环境加载后仍找不到 cl.exe"
}

if ($Clean -and (Test-Path $outDir)) {
    Write-Host "[2/6] 清理构建目录: $outDir"
    Remove-Item -Recurse -Force $outDir
}

$cacheFile = Join-Path $outDir 'CMakeCache.txt'
if (-not (Test-Path $cacheFile)) {
    Write-Host "[2/6] 配置 CMake -> $outDir"
    # 原生命令把状态信息写到 stderr；PS 5.1 在 Stop 模式下会把它当成终止错误。
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & cmake @cmakeArgs *> $cfgLog
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    if ($code -ne 0) {
        Show-Tail $cfgLog 240
        throw "CMake 配置失败，退出码 $code（日志: $cfgLog）"
    }
} else {
    Write-Host "[2/6] 复用已有构建目录（如需重配请加 -Clean）"
}

Write-Host "[3/6] 构建 selenode_runtime_9（parallel=$Jobs）"
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& cmake --build $outDir --target selenode_runtime_9 --parallel $Jobs *> $buildLog
$code = $LASTEXITCODE
$ErrorActionPreference = $prevEap
if ($code -ne 0) {
    Show-Tail $buildLog 260
    throw "构建失败，退出码 $code（日志: $buildLog）"
}

$dll = Join-Path $outDir 'bin\selenode_runtime_9.dll'
if (-not (Test-Path $dll)) {
    $found = Get-ChildItem -Path $outDir -Recurse -Filter 'selenode_runtime_9.dll' -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if ($found) { $dll = $found.FullName }
}
if (-not (Test-Path $dll)) {
    Show-Tail $buildLog 160
    throw "构建成功但未找到 selenode_runtime_9.dll"
}
Write-Host "[4/6] DLL: $dll ($([math]::Round((Get-Item $dll).Length / 1MB, 1)) MB)"

if ($SkipCopy) {
    Write-Host "[5/6] -SkipCopy：跳过复制"
    Write-Host "构建完成: $dll"
    exit 0
}

New-Item -ItemType Directory -Force -Path $destDir | Out-Null
Copy-Item -Force $dll (Join-Path $destDir 'selenode_runtime_9.dll')

# ONNX Runtime 运行库必须和 DLL 同目录，Go 侧才能按同目录搜索路径解析依赖。
$ortBin = Join-Path $ortRoot 'bin'
if (Test-Path $ortBin) {
    Get-ChildItem -Path $ortBin -Filter 'onnxruntime*.dll' -File | ForEach-Object {
        Copy-Item -Force $_.FullName (Join-Path $destDir $_.Name)
    }
}

# 运行时资源（BPE/词典）：默认放到 models.yaml 指向的 gpt_sovits 模型目录。
$resSrc = Join-Path $vendorDir 'res'
$resDst = Join-Path $repoRoot 'local_data\models\gpt_sovits\res'
if (Test-Path $resSrc) {
    New-Item -ItemType Directory -Force -Path $resDst | Out-Null
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'SilentlyContinue'
    Copy-Item -Recurse -Force (Join-Path $resSrc '*') $resDst
    $ErrorActionPreference = $prevEap
}

Write-Host "[5/6] 已复制 DLL 与 ONNX Runtime 到 $destDir；res -> $resDst"
Write-Host "[6/6] 完成。"
Get-ChildItem $destDir -Filter 'selenode_runtime_9.dll' | Select-Object Name, Length | Format-Table -AutoSize
exit 0
