#requires -Version 5.1
<#
.SYNOPSIS
    构建 holistic_thinking_4.dll（OmniVoice / VS 18 Insiders / Ninja）。

.DESCRIPTION
    链接 build_ggml.ps1 产出的共享 ggml，不再自带 ggml 副本。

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

$holistic  = $PSScriptRoot
$buildRoot = Join-Path $holistic 'build'
$cppDir    = Join-Path $holistic 'cpp\omnivoice_tts'
$outDir    = Join-Path $buildRoot 'out_omnivoice_tts'
$cfgLog    = Join-Path $buildRoot 'configure_omnivoice_tts.log'
$buildLog  = Join-Path $buildRoot 'build_omnivoice_tts.log'
$ggmlPrefix = Join-Path $buildRoot 'ggml\dist'

$repoRoot = $holistic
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
if (-not $env:VULKAN_SDK) {
    foreach ($candidate in @('C:\VulkanSDK\1.4.350.0', 'C:\VulkanSDK')) {
        if (Test-Path (Join-Path $candidate 'Bin\glslc.exe')) { $env:VULKAN_SDK = $candidate; break }
    }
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

Write-Host "[3/5] 构建 holistic_thinking_4（parallel=$Jobs）"
$prevEap = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
& cmake --build $outDir --target holistic_thinking_4 --parallel $Jobs *> $buildLog
$code = $LASTEXITCODE
$ErrorActionPreference = $prevEap
if ($code -ne 0) {
    Show-Tail $buildLog 240
    throw "构建失败，退出码 $code（日志: $buildLog）"
}

$dll = Join-Path $outDir 'bin\holistic_thinking_4.dll'
if (-not (Test-Path $dll)) {
    $found = Get-ChildItem -Path $outDir -Recurse -Filter 'holistic_thinking_4.dll' -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if ($found) { $dll = $found.FullName }
}
if (-not (Test-Path $dll)) {
    Show-Tail $buildLog 120
    throw "构建成功但未找到 holistic_thinking_4.dll"
}

Write-Host "[4/5] DLL: $dll ($([math]::Round((Get-Item $dll).Length / 1MB, 1)) MB)"

if ($SkipCopy) {
    Write-Host "[5/5] -SkipCopy：跳过复制"
    Write-Host "构建完成: $dll"
    exit 0
}

New-Item -ItemType Directory -Force -Path $destDir | Out-Null
Copy-Item -Force $dll (Join-Path $destDir 'holistic_thinking_4.dll')
Write-Host "已复制 DLL -> $destDir"

Write-Host "[5/5] 完成。输出目录: $destDir"
Get-ChildItem $destDir -Filter 'holistic_thinking_4.dll' | Select-Object Name, Length | Format-Table -AutoSize
exit 0
