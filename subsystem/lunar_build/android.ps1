# Lunar Android - 独立编译脚本
#
# 两种模式（全仓库统一约定，见 subsystem\build_common.ps1 顶部说明）：
#   build  编译模式：从 Harness 共享资源生成五档 mipmap 图标 → Gradle assembleDebug
#          → 产物复制到仓库根目录 Lunar_Android.apk
#          （参与仓库根 build.ps1 的全量统一编译；可用 -SkipAndroid 跳过）
#   test   单元测试编译：仅编译并执行 app 的 JVM 单元测试，输出执行结果与 JaCoCo 覆盖率
#
# 版本号：默认取构建时刻的 YY.MMDD.HHmm；可用 -Version 显式覆盖，
# 由统一构建脚本传入时与主程序保持同一个值。
#
# 用法: .\android.ps1 [-Mode build|test] [-Version YY.MMDD.HHmm]

param(
    [ValidateSet("build", "test")]
    [string]$Mode = "build",

    # 与统一构建脚本保持同一套参数；安卓产物不区分目标架构，TargetOS/TargetArch 仅为透传兼容
    [ValidateSet("windows", "linux", "darwin")]
    [string]$TargetOS = "windows",

    [ValidateSet("amd64", "arm64")]
    [string]$TargetArch = "amd64",

    # 发布版本号（YY.MMDD.HHmm）；省略时按本次编译时间生成
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$BuildDir = $PSScriptRoot

# 载入共享构建辅助（仓库根定位与统一控制台编码）
$repoRoot = $BuildDir
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot "subsystem\build_common.ps1"))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
. (Join-Path $repoRoot "subsystem\build_common.ps1")
$ScriptDir = Join-Path $repoRoot "subsystem\lunar_android"
$outRoot = Join-Path $BuildDir "out"
$androidAppBuild = Join-Path $outRoot "android-app"
$gradleCache = Join-Path $outRoot "gradle-cache"
$logDir = Join-Path $outRoot "logs"
New-Item -ItemType Directory -Force -Path $gradleCache,$logDir | Out-Null

# ---------- 安卓应用图标生成 ----------
# 安卓图标与桌面 exe 同源：直接解析 Harness 共享的 icon.ico 取面积最大的帧
# （通常 256×256 且为 PNG 编码），按标准密度高质量缩放，保留 alpha。
$androidIconTargets = @(
    @{ Dir = "mipmap-mdpi"; Size = 48 },
    @{ Dir = "mipmap-hdpi"; Size = 72 },
    @{ Dir = "mipmap-xhdpi"; Size = 96 },
    @{ Dir = "mipmap-xxhdpi"; Size = 144 },
    @{ Dir = "mipmap-xxxhdpi"; Size = 192 }
)

# Read-IcoLargestFrame 解析 ico，返回面积最大帧的 Bitmap 与目录声明的宽高。
function Read-IcoLargestFrame {
    param([string]$Path)

    $bytes = [System.IO.File]::ReadAllBytes($Path)
    if ($bytes.Length -lt 6) { throw "图标文件损坏: $Path" }
    if ([System.BitConverter]::ToUInt16($bytes, 0) -ne 0 -or
        [System.BitConverter]::ToUInt16($bytes, 2) -ne 1) {
        throw "不是标准 ICO 文件: $Path"
    }
    $count = [int][System.BitConverter]::ToUInt16($bytes, 4)
    if ($count -le 0) { throw "图标文件不含图像帧: $Path" }

    $bestArea = -1
    $bestEntry = 0
    $bestWidth = 0
    $bestHeight = 0
    $bestLength = 0
    $bestOffset = 0
    for ($i = 0; $i -lt $count; $i++) {
        $entry = 6 + $i * 16
        # 目录里的 0 表示 256（ico 尺寸字段只有一个字节）
        $width = [int]$bytes[$entry]
        $height = [int]$bytes[$entry + 1]
        if ($width -eq 0) { $width = 256 }
        if ($height -eq 0) { $height = 256 }
        $length = [int][System.BitConverter]::ToUInt32($bytes, $entry + 8)
        $offset = [int][System.BitConverter]::ToUInt32($bytes, $entry + 12)
        if ($length -le 0 -or $offset -lt 0 -or $offset + $length -gt $bytes.Length) { continue }
        if ($width * $height -gt $bestArea) {
            $bestArea = $width * $height
            $bestEntry = $entry
            $bestWidth = $width
            $bestHeight = $height
            $bestLength = $length
            $bestOffset = $offset
        }
    }
    if ($bestArea -lt 0) { throw "图标文件不含可用图像帧: $Path" }

    $frame = New-Object byte[] $bestLength
    [System.Array]::Copy($bytes, $bestOffset, $frame, 0, $bestLength)
    Add-Type -AssemblyName System.Drawing

    # 256×256 帧通常是 PNG：直接解码
    if ($bestLength -gt 8 -and $frame[0] -eq 0x89 -and $frame[1] -eq 0x50 -and
        $frame[2] -eq 0x4E -and $frame[3] -eq 0x47) {
        $stream = New-Object System.IO.MemoryStream -ArgumentList @(, $frame)
        try {
            $image = [System.Drawing.Image]::FromStream($stream)
            try {
                $bitmap = New-Object System.Drawing.Bitmap($image.Width, $image.Height, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
                $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
                try {
                    $graphics.CompositingMode = [System.Drawing.Drawing2D.CompositingMode]::SourceCopy
                    $graphics.Clear([System.Drawing.Color]::Transparent)
                    $graphics.DrawImage($image, 0, 0, $image.Width, $image.Height)
                }
                finally { $graphics.Dispose() }
            }
            finally { $image.Dispose() }
            return @{ Image = $bitmap; Width = $bestWidth; Height = $bestHeight }
        }
        finally { $stream.Dispose() }
    }

    # BMP 帧（DIB + AND 掩码）：补一个单帧 ICO 头交给 System.Drawing.Icon 解析
    $single = New-Object byte[] (22 + $bestLength)
    [System.Array]::Copy($bytes, 0, $single, 0, 6)
    ([System.BitConverter]::GetBytes([UInt16]1)).CopyTo($single, 4)
    [System.Array]::Copy($bytes, $bestEntry, $single, 6, 16)
    ([System.BitConverter]::GetBytes([UInt32]22)).CopyTo($single, 18)
    [System.Array]::Copy($frame, 0, $single, 22, $bestLength)
    $stream = New-Object System.IO.MemoryStream -ArgumentList @(, $single)
    try {
        $icon = New-Object System.Drawing.Icon -ArgumentList $stream
        try { return @{ Image = $icon.ToBitmap(); Width = $bestWidth; Height = $bestHeight } }
        finally { $icon.Dispose() }
    }
    finally { $stream.Dispose() }
}

# Save-IconPng 按目标边长缩放并写出 32bpp PNG（保留透明通道）
function Save-IconPng {
    param(
        [System.Drawing.Image]$Source,
        [int]$Size,
        [string]$TargetPath
    )

    $bitmap = New-Object System.Drawing.Bitmap($Size, $Size, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
    try {
        $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
        try {
            $graphics.CompositingMode = [System.Drawing.Drawing2D.CompositingMode]::SourceCopy
            $graphics.CompositingQuality = [System.Drawing.Drawing2D.CompositingQuality]::HighQuality
            $graphics.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
            $graphics.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::HighQuality
            $graphics.PixelOffsetMode = [System.Drawing.Drawing2D.PixelOffsetMode]::HighQuality
            $graphics.Clear([System.Drawing.Color]::Transparent)
            $graphics.DrawImage($Source, (New-Object System.Drawing.Rectangle(0, 0, $Size, $Size)))
        }
        finally { $graphics.Dispose() }
        $bitmap.Save($TargetPath, [System.Drawing.Imaging.ImageFormat]::Png)
    }
    finally { $bitmap.Dispose() }
}

# Build-AndroidIcons 把共享 icon.ico 同步到 app/src/main/res/mipmap-*/ic_launcher.png。
# 五档 PNG 都比 icon.ico 新时跳过，避免每次构建都触发资源重新合并。
function Build-AndroidIcons {
    $iconSource = Join-Path (Join-Path $repoRoot "subsystem\assets_embed\assets\icons") "icon.ico"
    if (-not (Test-Path $iconSource)) {
        throw "未找到安卓图标源文件: $iconSource"
    }
    $resDir = Join-Path $ScriptDir "app\src\main\res"
    if (-not (Test-Path $resDir)) {
        throw "未找到安卓资源目录: $resDir"
    }

    $sourceTime = (Get-Item $iconSource).LastWriteTimeUtc
    $fresh = $true
    foreach ($target in $androidIconTargets) {
        $pngPath = Join-Path (Join-Path $resDir $target.Dir) "ic_launcher.png"
        if (-not (Test-Path $pngPath) -or
            (Get-Item $pngPath).LastWriteTimeUtc -lt $sourceTime) {
            $fresh = $false
            break
        }
    }
    if ($fresh) {
        Write-Info "安卓图标已与 icon.ico 同步，跳过生成"
        return
    }

    $frame = Read-IcoLargestFrame -Path $iconSource
    try {
        Write-Step "从 icon.ico 最大帧 $($frame.Width)×$($frame.Height) 生成安卓图标"
        foreach ($target in $androidIconTargets) {
            $dir = Join-Path $resDir $target.Dir
            New-Item -ItemType Directory -Force -Path $dir | Out-Null
            Save-IconPng -Source $frame.Image -Size $target.Size -TargetPath (Join-Path $dir "ic_launcher.png")
        }
        Write-Ok "安卓图标已更新（mipmap-mdpi ~ mipmap-xxxhdpi）"
    }
    finally {
        $frame.Image.Dispose()
    }
}

# ---------- 单元测试结果与覆盖率 ----------
# 构建目录重定向到 lunar_build/out/android-app：
# test-results/testDebugUnitTest/*.xml 与 reports/jacoco/jacocoTestReport/jacocoTestReport.xml。
function Write-AndroidTestSummary {
    $resultDir = Join-Path $androidAppBuild "test-results\testDebugUnitTest"
    $resultFiles = @(Get-ChildItem -Path $resultDir -Filter "*.xml" -ErrorAction SilentlyContinue)

    $tests = 0
    $failures = 0
    $errors = 0
    $skipped = 0
    foreach ($file in $resultFiles) {
        try { [xml]$xml = Get-Content -Raw -LiteralPath $file.FullName } catch { continue }
        foreach ($suite in @($xml.testsuite)) {
            if (-not $suite) { continue }
            $tests += [int]$suite.tests
            $failures += [int]$suite.failures
            $errors += [int]$suite.errors
            $skipped += [int]$suite.skipped
        }
    }

    if ($resultFiles.Count -eq 0) {
        Write-Warn "未发现单元测试用例（app/src/test 为空）"
    }
    else {
        Write-Ok "单元测试执行结果: 用例 $tests，失败 $failures，错误 $errors，跳过 $skipped"
    }

    $jacocoXml = Join-Path $androidAppBuild "reports\jacoco\jacocoTestReport\jacocoTestReport.xml"
    if (-not (Test-Path $jacocoXml)) {
        Write-Warn "覆盖率: N/A（无测试用例，JaCoCo 未生成执行数据）"
        return
    }
    try { [xml]$report = Get-Content -Raw -LiteralPath $jacocoXml } catch {
        Write-Warn "覆盖率: N/A（JaCoCo 报告解析失败）"
        return
    }
    $lineCounter = @($report.report.counter) | Where-Object { $_.type -eq 'LINE' } | Select-Object -First 1
    if (-not $lineCounter) {
        Write-Warn "覆盖率: N/A（JaCoCo 报告缺少行覆盖统计）"
        return
    }
    $covered = [int]$lineCounter.covered
    $missed = [int]$lineCounter.missed
    $total = $covered + $missed
    $percent = if ($total -gt 0) { [math]::Round(100.0 * $covered / $total, 1) } else { 0.0 }
    Write-Ok "行覆盖率: $percent% ($covered/$total)"
    Write-Info "覆盖率报告: $jacocoXml"
}

Invoke-BuildScript -Name "Lunar Android" -Body {
    Write-Banner -Title "Lunar Android" -Detail "模式: $Mode"

    # Gradle Wrapper：按宿主平台选择批处理或 shell 入口
    $gradlew = Join-Path $ScriptDir "gradlew.bat"
    if ($env:OS -ne "Windows_NT") {
        $gradlew = Join-Path $ScriptDir "gradlew"
    }
    if (-not (Test-Path $gradlew)) {
        throw "未找到安卓工程构建入口: $gradlew"
    }

    if ($Mode -eq "test") {
        Write-Stage "单元测试"
        Push-Location $ScriptDir
        try {
            $exitCode = Invoke-NativeCommand { & $gradlew "testDebugUnitTest" "jacocoTestReport" "--console=plain" "--project-cache-dir=$gradleCache" }
            if ($exitCode -ne 0) { throw "安卓单元测试失败 (exit code: $exitCode)" }
        }
        finally {
            Pop-Location
        }
        Write-AndroidTestSummary
        return
    }

    $buildVersion = New-BuildVersion -Version $Version
    Write-Info "构建版本: $buildVersion"

    Write-Stage "图标"
    # 安卓图标与 exe 图标同源（Harness 共享 subsystem\assets_embed\assets\icons\icon.ico），必须在 Gradle 打包前生成
    Build-AndroidIcons

    Write-Stage "编译"
    Push-Location $ScriptDir
    try {
        $exitCode = Invoke-NativeCommand { & $gradlew "assembleDebug" "-PappVersionName=$buildVersion" "--console=plain" "--project-cache-dir=$gradleCache" }
        if ($exitCode -ne 0) { throw "安卓版编译失败 (exit code: $exitCode)" }
    }
    finally {
        Pop-Location
    }

    $apkPath = Join-Path $androidAppBuild "outputs\apk\debug\app-debug.apk"
    if (-not (Test-Path $apkPath)) {
        throw "未找到安卓构建产物: $apkPath"
    }
    $targetApk = Join-Path $repoRoot "Lunar_Android.apk"
    Copy-Item -LiteralPath $apkPath -Destination $targetApk -Force
    Write-Ok "安卓版构建成功: $targetApk"
}
