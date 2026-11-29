#requires -Version 5.1
<#
.SYNOPSIS
    构建统一 ggml 1.0 共享库（CUDA + Vulkan / VS 18 Insiders / Ninja）。

.DESCRIPTION
    core / image / qwen_tts / omnivoice_tts 全部链接这里产出的同一份 ggml，
    进程内因此只有一套后端注册表与缓冲池。
    同时编译 CUDA 与 Vulkan 两个 GPU 后端，运行期由 core 的后端探测决定使用哪一个。
    产物布局：build/ggml/dist/{bin,lib,include}，bin 下的 DLL 同时复制到 local_data/engine。

.PARAMETER Clean
    删除 ggml 构建目录后重新配置。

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
$srcDir    = Join-Path $selenode 'cpp\ggml_shared'
$ggmlDir   = Join-Path $selenode 'cpp\third_party\llama.cpp\ggml'
$outDir    = Join-Path $buildRoot 'ggml'
$distDir   = Join-Path $outDir 'dist'
$cfgLog    = Join-Path $buildRoot 'configure_ggml.log'
$buildLog  = Join-Path $buildRoot 'build_ggml.log'

$repoRoot = $selenode
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot 'subsystem\build_common.ps1'))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw '未找到仓库根目录（subsystem\build_common.ps1）' }
. (Join-Path $repoRoot 'subsystem\build_common.ps1')
$destDir = Join-Path $repoRoot 'local_data\engine'

$vsInstall = 'C:\Program Files\Microsoft Visual Studio\18\Insiders'
$vsShell   = Join-Path $vsInstall 'Common7\Tools\Launch-VsDevShell.ps1'
$cudaBin   = 'C:\Program Files\NVIDIA GPU Computing Toolkit\CUDA\v13.2\bin\x64'

# nvcc 在 <CUDA_ROOT>\bin（运行库在 bin\x64）：精简 PATH 环境下显式补齐，
# 否则 Launch-VsDevShell 之后仍找不到 nvcc。
$cudaRoot = 'C:\Program Files\NVIDIA GPU Computing Toolkit\CUDA\v13.2'
$env:PATH = (Join-Path $cudaRoot 'bin') + ';' + $cudaBin + ';' + $env:PATH
# 资源编译器（rc）等工具在 System32：精简 PATH 下同样需要显式补回。
if (Test-Path (Join-Path $env:SystemRoot 'System32')) {
    $env:PATH = (Join-Path $env:SystemRoot 'System32') + ';' + $env:PATH
}

# Vulkan SDK：ggml-vulkan 编译期要用 glslc 生成着色器，SPIRV-Headers 也由 SDK 提供；
# 运行期还需要 vulkan-1.dll（随产物一起发布，缺显卡驱动的机器也能加载后回退 CPU）。
$vulkanSdk = $env:VULKAN_SDK
if (-not $vulkanSdk -or -not (Test-Path $vulkanSdk)) {
    $sdkDir = Get-ChildItem 'C:\VulkanSDK' -Directory -ErrorAction SilentlyContinue |
        Sort-Object Name -Descending | Select-Object -First 1
    if ($sdkDir) { $vulkanSdk = $sdkDir.FullName }
}
if (-not $vulkanSdk -or -not (Test-Path (Join-Path $vulkanSdk 'Bin\glslc.exe'))) {
    throw "找不到 Vulkan SDK（需要 Bin\glslc.exe）：请安装 Vulkan SDK 或设置 VULKAN_SDK"
}
$env:VULKAN_SDK = $vulkanSdk
$env:PATH = (Join-Path $vulkanSdk 'Bin') + ';' + $env:PATH

function Show-Tail {
    param([string]$Path, [int]$Lines = 160)
    if (Test-Path $Path) {
        Write-Host "----- tail $Path -----"
        Get-Content $Path -Tail $Lines | ForEach-Object { Write-Host $_ }
    }
}

if (-not (Test-Path (Join-Path $srcDir 'CMakeLists.txt'))) {
    throw "找不到 ggml 源码: $srcDir"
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
$needConfigure = -not (Test-Path $cacheFile)
if (-not $needConfigure) {
    # 旧构建只开了 CUDA：缓存里 GGML_VULKAN=OFF 时必须重新配置，否则新参数不生效。
    $vulkanOn = Select-String -Path $cacheFile -Pattern '^GGML_VULKAN:BOOL=ON$' -Quiet
    if (-not $vulkanOn) {
        Write-Host "[2/5] 检测到构建目录未启用 Vulkan，重新配置"
        $needConfigure = $true
    }
}
if (-not $needConfigure) {
    # 发布产物必须覆盖用户机器，而不是只覆盖本机：
    #   - GGML_NATIVE=ON 会把 CPU 后端按编译机的指令集（这里是 AVX2）编死，老 CPU 直接非法指令；
    #   - CMAKE_CUDA_ARCHITECTURES=89 只编 Ada，RTX 20/30 系在第一次 kernel 启动时就 abort。
    # 缓存里只要还是旧口径就强制重配，不能“复用已有构建目录”把便携性丢掉。
    $nativeOff = Select-String -Path $cacheFile -Pattern '^GGML_NATIVE:BOOL=OFF$' -Quiet
    $archLine  = Select-String -Path $cacheFile -Pattern '^CMAKE_CUDA_ARCHITECTURES:.*=75-virtual;80-virtual;86-real;89-real;120-real$' -Quiet
    # CPU 侧固定 AVX2 基线（而不是编进本机指令集，也不是慢数倍的 SSE 基线）。
    $avx2On    = Select-String -Path $cacheFile -Pattern '^GGML_AVX2:BOOL=ON$' -Quiet
    if (-not $nativeOff -or -not $archLine -or -not $avx2On) {
        Write-Host "[2/5] 检测到构建目录仍按本机架构配置，重新配置为便携目标"
        $needConfigure = $true
    }
}
if ($needConfigure) {
    Write-Host "[2/5] 配置 CMake -> $outDir"
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & cmake -S $srcDir -B $outDir -G Ninja `
        -DCMAKE_BUILD_TYPE=Release `
        -DBUILD_SHARED_LIBS=ON `
        -DGGML_BACKEND_DL=OFF `
        -DGGML_BUILD_TESTS=OFF `
        -DGGML_BUILD_EXAMPLES=OFF `
        -DGGML_CUDA=ON `
        -DGGML_CUDA_NCCL=OFF `
        -DGGML_CUDA_GRAPHS=ON `
        -DGGML_LLAMAFILE=ON `
        -DGGML_VULKAN=ON `
        -DGGML_CCACHE=OFF `
        -DGGML_NATIVE=OFF `
        -DGGML_SSE42=ON `
        -DGGML_AVX=ON `
        -DGGML_AVX2=ON `
        -DGGML_BMI2=ON `
        -DGGML_AVX512=OFF `
        -DCMAKE_CUDA_ARCHITECTURES="75-virtual;80-virtual;86-real;89-real;120-real" `
        -DCMAKE_C_FLAGS="/DGGML_MAX_NAME=160" `
        -DCMAKE_CXX_FLAGS="/DGGML_MAX_NAME=160" `
        -DCMAKE_CUDA_FLAGS="-DGGML_MAX_NAME=160" `
        -DCMAKE_RUNTIME_OUTPUT_DIRECTORY="$distDir\bin" `
        -DCMAKE_ARCHIVE_OUTPUT_DIRECTORY="$distDir\lib" `
        -DCMAKE_LIBRARY_OUTPUT_DIRECTORY="$distDir\lib" *> $cfgLog
    $code = $LASTEXITCODE
    $ErrorActionPreference = $prevEap
    if ($code -ne 0) {
        Show-Tail $cfgLog 200
        throw "CMake 配置失败，退出码 $code（日志: $cfgLog）"
    }
} else {
    Write-Host "[2/5] 复用已有构建目录（如需重配请加 -Clean）"
}

Write-Host "[3/5] 构建共享 ggml（parallel=$Jobs）"
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& cmake --build $outDir --target ggml --parallel $Jobs *> $buildLog
$code = $LASTEXITCODE
$ErrorActionPreference = $prevEap
if ($code -ne 0) {
    Show-Tail $buildLog 240
    throw "构建失败，退出码 $code（日志: $buildLog）"
}

$dll = Join-Path $distDir 'bin\ggml.dll'
if (-not (Test-Path $dll)) {
    Show-Tail $buildLog 120
    throw "构建成功但未找到 ggml.dll（$dll）"
}

# 头文件随产物一起发布，消费方只依赖 dist 目录。
$incDir = Join-Path $distDir 'include'
New-Item -ItemType Directory -Force -Path $incDir | Out-Null
Copy-Item -Force (Join-Path $ggmlDir 'include\*.h') $incDir

$totalMb = [math]::Round(((Get-ChildItem (Join-Path $distDir 'bin') -Filter *.dll | Measure-Object Length -Sum).Sum / 1MB), 1)
# Vulkan 加载器随产物发布：没有显卡驱动的机器也能加载 ggml-vulkan.dll，
# 由后端探测判定无可用设备后退回 CPU（而不是整份 ggml 加载失败）。
$loaderCandidates = @(
    (Join-Path $vulkanSdk 'Bin\vulkan-1.dll'),
    'C:\Windows\System32\vulkan-1.dll'
)
$vulkanLoader = $loaderCandidates | Where-Object { Test-Path $_ } | Select-Object -First 1
if (-not $vulkanLoader) { throw '找不到 vulkan-1.dll（Vulkan 加载器）' }
Copy-Item -Force $vulkanLoader (Join-Path $distDir 'bin\vulkan-1.dll')
Write-Host "[4/5] 共享 ggml: $distDir\bin ($totalMb MB)"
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
