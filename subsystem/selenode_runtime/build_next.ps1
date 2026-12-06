#requires -Version 5.1
<#
.SYNOPSIS
    构建新运行时（Selenode Next）并部署到 local_data/engine。

.DESCRIPTION
    只使用共享 ggml 产物（build/ggml/dist），构建树固定为 build/next，
    不影响旧 cpp/CMakeLists.txt 的 DLL 产物。
    构建完成后把 selenode_runtime.dll 及其 ggml/CUDA 运行依赖复制到
    local_data/engine，文件名不带序号，与装载约定一致。
    测试运行前把 local_data/engine 放到 PATH 最前：ggml.dll 的 CUDA/Vulkan
    后端与 CUDA 运行库都在那里，缺了会在加载阶段失败。

.PARAMETER Clean
    删除 build/next 后重新配置。

.PARAMETER SkipTest
    只构建，不运行 op_conformance。

.PARAMETER SkipDeploy
    只构建，不复制到 local_data/engine。

.PARAMETER Jobs
    并行编译任务数，默认 16。
#>
[CmdletBinding()]
param(
    [switch]$Clean,
    [switch]$SkipTest,
    [switch]$SkipDeploy,
    [int]$Jobs = 16
)

$ErrorActionPreference = 'Stop'

$selenode  = $PSScriptRoot
$buildRoot = Join-Path $selenode 'build'
$srcDir    = Join-Path $selenode 'cpp\next'
$outDir    = Join-Path $buildRoot 'next'
$cfgLog    = Join-Path $buildRoot 'configure_next.log'
$buildLog  = Join-Path $buildRoot 'build_next.log'

$repoRoot = $selenode
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot 'subsystem\build_common.ps1'))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw '未找到仓库根目录（subsystem\build_common.ps1）' }

$vsInstall = 'C:\Program Files\Microsoft Visual Studio\18\Insiders'
$vsShell   = Join-Path $vsInstall 'Common7\Tools\Launch-VsDevShell.ps1'
if (-not (Test-Path $vsShell)) { throw "找不到 VS 开发环境脚本: $vsShell" }

$kernelBin = Join-Path $buildRoot 'kernel\dist\bin'
$cudaBin = 'C:\Program Files\NVIDIA GPU Computing Toolkit\CUDA\v13.2\bin\x64'
$destDir = Join-Path $repoRoot 'local_data\engine'

function Show-Tail {
    param([string]$Path, [int]$Lines = 120)
    if (Test-Path $Path) {
        Write-Host "----- tail $Path -----"
        Get-Content $Path -Tail $Lines | ForEach-Object { Write-Host $_ }
    }
}

Write-Host "[1/5] 加载 VS 环境: $vsInstall"
. $vsShell -VsInstallationPath $vsInstall -Arch amd64 -SkipAutomaticLocation -NoLogo

if ($Clean -and (Test-Path $outDir)) {
    Write-Host "[2/5] 清理构建目录: $outDir"
    Remove-Item -Recurse -Force $outDir
}

if (-not (Test-Path (Join-Path $outDir 'CMakeCache.txt'))) {
    Write-Host "[3/5] 配置 CMake -> $outDir"
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & cmake -S $srcDir -B $outDir -G Ninja -DCMAKE_BUILD_TYPE=Release *> $cfgLog
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    if ($code -ne 0) {
        Show-Tail $cfgLog 160
        throw "CMake 配置失败，退出码 $code（日志: $cfgLog）"
    }
} else {
    Write-Host "[3/5] 复用已有构建目录（如需重配请加 -Clean）"
}

Write-Host "[4/5] 构建 next 目标（parallel=$Jobs）"
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& cmake --build $outDir --parallel $Jobs *> $buildLog
$code = $LASTEXITCODE
$ErrorActionPreference = $prevEap
if ($code -ne 0) {
    Show-Tail $buildLog 200
    throw "构建失败，退出码 $code（日志: $buildLog）"
}

$runtime = Join-Path $outDir 'selenode_runtime.dll'
if (-not (Test-Path $runtime)) { throw "构建成功但未找到 $runtime" }
$ortRuntime = Join-Path $outDir 'selenode_runtime_ort.dll'

# 部署：主库与 ORT 侧车不带序号，ggml 系列与 CUDA 运行库同批覆盖，避免新旧版本错配。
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

    if (Test-Path $ortRuntime) {
        Copy-Item -Force $ortRuntime (Join-Path $destDir 'selenode_runtime_ort.dll')
        Write-Host "已复制 selenode_runtime_ort.dll"
        # ORT 侧车运行期依赖 onnxruntime.dll（Spleeter）。
        $ortBin = Join-Path $buildRoot 'onnxruntime\bin\onnxruntime.dll'
        if (Test-Path $ortBin) {
            Copy-Item -Force $ortBin (Join-Path $destDir 'onnxruntime.dll')
            Write-Host "已复制 onnxruntime.dll"
        }
    }

    foreach ($name in @('selenode_kernel.dll', 'selenode_kernel_base.dll',
                        'selenode_kernel_cpu.dll', 'selenode_kernel_cuda.dll')) {
        $src = Join-Path $kernelBin $name
        if (-not (Test-Path $src)) { throw "缺少共享内核产物: $src（先运行 build_kernel.ps1）" }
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
