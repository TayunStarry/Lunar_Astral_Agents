# Lunar_Astral_Agents - 编译脚本
# 统一构建「Lunar Harness」（月华 + 琉璃）：
#   1. 图标同步（exe 用 rsrc 写入 icon.syso；安卓端由同一份 icon.ico 生成 mipmap PNG）
#   2. 关闭运行中的 Lunar_Astral_Agents.exe
#   3. 统一推理引擎原生库按需构建（共享 ggml → 核心 → 图像 → 语音 → 音乐 → 歌词对齐/人声分离 → GPT-SoVITS，统一开关）
#   4. 端点自述文档生成（解析 server/variable.go 的统一路由注册表）
#   5. CGO 编译输出到仓库根目录：Lunar_Astral_Agents.exe
#   6. 同步编译安卓版，APK 输出到仓库根目录：Lunar_Astral_Agents_Android.apk
#
# 版本号：默认取构建时刻的 YY.MMDD.HHmm；可用 -Version 显式覆盖。
# 同一次构建把同一个值注入 Go（-ldflags）、OpenAPI 生成器与 Android Gradle。

param(
    [ValidateSet("windows", "linux", "darwin")]
    [string]$TargetOS = "windows",

    [ValidateSet("amd64", "arm64")]
    [string]$TargetArch = "amd64",

    # 强制重建统一推理引擎的全部原生库（共享 ggml、核心、图像、QwenTTS、OmniVoiceTTS、MiniMax Music、歌词对齐/人声分离、GPT-SoVITS）
    [switch]$WithEngine,

    # 跳过统一推理引擎原生库构建
    [switch]$SkipEngine,

    # 跳过安卓版 APK 编译
    [switch]$SkipAndroid,

    # 发布版本号（YY.MMDD.HHmm）；省略时按本次编译时间生成
    [string]$Version = ""
)

$ErrorActionPreference = "Stop"
$ScriptDir = $PSScriptRoot

# 载入共享构建辅助（Go 工具链定位：PATH -> 常见目录 -> %USERPROFILE%\sdk\go*）
$repoRoot = $ScriptDir
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot "subsystem\build_common.ps1"))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
. (Join-Path $repoRoot "subsystem\build_common.ps1")
$Go = Resolve-Go -Purpose "构建 Lunar Harness"

# ---------- 版本号 ----------
# 默认按编译时间生成（YY.MMDD.HHmm），-Version 可显式覆盖。
$buildVersion = if ($Version) { $Version.Trim() } else { Get-Date -Format "yy.MMdd.HHmm" }
if ($buildVersion -notmatch '^\d{2}\.\d{4}\.\d{4}$') {
    throw "版本号必须为 YY.MMDD.HHmm：$buildVersion"
}
Write-Host "构建版本: $buildVersion" -ForegroundColor DarkGray

# ---------- 图标资源处理 ----------
# 图标源文件随内嵌资源一起放在 assets\icons（运行期由 assets 包 go:embed 解出），
# 这里用同一份 icon.ico 生成 exe 自身图标（icon.syso 必须留在主包目录）。
function Build-IconIfNeeded {
    $iconSource = Join-Path $ScriptDir "assets\icons\icon.ico"
    if ($TargetOS -ne "windows" -or -not (Test-Path $iconSource)) {
        return
    }
    # icon.ico 更新后必须重新生成 icon.syso，否则 exe 图标会停留在旧版本。
    $sysoPath = Join-Path $ScriptDir "icon.syso"
    if ((Test-Path $sysoPath) -and
        ((Get-Item $sysoPath).LastWriteTimeUtc -ge (Get-Item $iconSource).LastWriteTimeUtc)) {
        return
    }

    Push-Location $ScriptDir
    try {
        if (-not (Get-Command rsrc -ErrorAction SilentlyContinue)) {
            # 图标是装饰性资源：rsrc 缺失时告警跳过，不阻断构建
            Write-Host "未找到 rsrc 工具，跳过图标编译（可执行 go install github.com/akavel/rsrc@latest 安装）" -ForegroundColor Yellow
            return
        }
        & rsrc -ico $iconSource -o icon.syso
        if ($LASTEXITCODE -ne 0) { throw "rsrc 图标编译失败" }
    }
    finally {
        Pop-Location
    }
}

# ---------- 安卓应用图标生成 ----------
# 桌面 exe 与 APK 共用同一份 assets\icons\icon.ico（月华头像）：
# exe 侧由 rsrc 写进 icon.syso，安卓侧必须在 Gradle 打包前转成五档 mipmap PNG，
# 否则换图标时只有一端更新。这里直接解析 ico 目录取面积最大的帧（通常 256×256，
# 且多为 PNG 编码），再按标准密度尺寸高质量缩放，保留 alpha。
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
        $stream = New-Object System.IO.MemoryStream -ArgumentList @(,$frame)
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
    $stream = New-Object System.IO.MemoryStream -ArgumentList @(,$single)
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

# Build-AndroidIcons 把 icon.ico 同步到 android/app/src/main/res/mipmap-*/ic_launcher.png。
# 五档 PNG 都比 icon.ico 新时跳过，避免每次构建都触发资源重新合并。
function Build-AndroidIcons {
    if ($SkipAndroid) {
        Write-Host "已跳过安卓版编译，安卓图标未生成 (-SkipAndroid)" -ForegroundColor DarkGray
        return
    }

    $iconSource = Join-Path $ScriptDir "assets\icons\icon.ico"
    if (-not (Test-Path $iconSource)) {
        throw "未找到安卓图标源文件: $iconSource"
    }
    $resDir = Join-Path $ScriptDir "android\app\src\main\res"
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
        Write-Host "安卓图标已与 icon.ico 同步，跳过生成" -ForegroundColor DarkGray
        return
    }

    $frame = Read-IcoLargestFrame -Path $iconSource
    try {
        Write-Host "从 icon.ico 最大帧 $($frame.Width)×$($frame.Height) 生成安卓图标..." -ForegroundColor Cyan
        foreach ($target in $androidIconTargets) {
            $dir = Join-Path $resDir $target.Dir
            New-Item -ItemType Directory -Force -Path $dir | Out-Null
            Save-IconPng -Source $frame.Image -Size $target.Size -TargetPath (Join-Path $dir "ic_launcher.png")
        }
        Write-Host "✓ 安卓图标已更新（mipmap-mdpi ~ mipmap-xxxhdpi）" -ForegroundColor Green
    }
    finally {
        $frame.Image.Dispose()
    }
}

# ---------- 辅助函数：执行命令并保留退出码 ----------
function Invoke-NativeCommand {
    param(
        [scriptblock]$ScriptBlock
    )

    # 临时将 ErrorActionPreference 改为 Continue，避免 stderr 输出被当作错误
    $originalEAP = $ErrorActionPreference
    $ErrorActionPreference = "Continue"

    try {
        & $ScriptBlock 2>&1 | ForEach-Object {
            if ($_ -is [System.Management.Automation.ErrorRecord]) {
                Write-Host $_.Exception.Message -ForegroundColor DarkYellow
            } else {
                Write-Host $_
            }
        }
        return $LASTEXITCODE
    }
    finally {
        $ErrorActionPreference = $originalEAP
    }
}

# ---------- 关闭已启动的月华服务 ----------
# 运行中的进程会占用输出可执行文件，且会锁住 TTS 引擎 DLL，必须先关闭。
function Stop-RunningCore {
    $processes = @()
    foreach ($name in @("Lunar_Astral_Agents", "Lunar_Astral_Agents_Desktop")) {
        $processes += Get-Process -Name $name -ErrorAction SilentlyContinue
    }
    if (-not $processes) {
        Write-Host "未检测到运行中的月华服务" -ForegroundColor DarkGray
        return
    }

    foreach ($process in $processes) {
        try {
            $process.Kill()
            $process.WaitForExit(5000) | Out-Null
            Write-Host "已关闭月华服务 (PID $($process.Id))" -ForegroundColor Green
        }
        catch {
            Write-Host "关闭月华服务失败 (PID $($process.Id)): $_" -ForegroundColor Yellow
        }
    }

    # 等待进程退出并释放文件句柄
    Start-Sleep -Milliseconds 500
}

# ---------- 统一推理引擎原生库构建 ----------
# 共享 ggml、核心、图像、语音、音乐、歌词对齐/人声分离与 GPT-SoVITS 库是同一套原生推理框架，
# 必须作为整体维护：共享 ggml 先行构建，GGML 体系的库都链接它；-WithEngine 一次性重建全部，
# -SkipEngine 一次性跳过。单个库的增量构建仍可单独运行 engine\selenode\build_*.ps1。
# 音乐（DLL5）、歌词对齐/人声分离（DLL6）与 GPT-SoVITS（DLL9）在运行期按 DLL 是否存在决定
# 能力开关，构建失败时只告警继续，不阻断整体构建；DLL6 与 DLL9 共用 build\onnxruntime 开发包。
function Invoke-EngineBuild {
    if ($WithEngine -and $SkipEngine) {
        throw "-WithEngine 与 -SkipEngine 不能同时使用"
    }
    if ($SkipEngine) {
        Write-Host "已跳过统一推理引擎原生库构建 (-SkipEngine)" -ForegroundColor DarkGray
        return
    }

    $jobs = $env:NUMBER_OF_PROCESSORS
    if (-not $jobs) { $jobs = 16 }

    $engineDir = Join-Path $ScriptDir "engine\selenode"
    $distDir   = Join-Path $repoRoot "local_data\engine"
    $components = @(
        @{ Name = "共享 ggml";          Script = "build_ggml.ps1";           Output = (Join-Path $engineDir "build\ggml\dist\lib\ggml.lib") },
        @{ Name = "推理引擎核心库";      Script = "build_selenode.ps1";       Output = (Join-Path $distDir "selenode_runtime_1.dll") },
        @{ Name = "图像引擎库";          Script = "build_image.ps1";          Output = (Join-Path $distDir "selenode_runtime_2.dll") },
        @{ Name = "QwenTTS 引擎库";      Script = "build_qwen_tts.ps1";       Output = (Join-Path $distDir "selenode_runtime_3.dll") },
        @{ Name = "OmniVoice 引擎库";    Script = "build_omnivoice_tts.ps1";  Output = (Join-Path $distDir "selenode_runtime_4.dll") },
        @{ Name = "MiniMax Music 引擎库"; Script = "build_minimax_music.ps1"; Output = (Join-Path $distDir "selenode_runtime_5.dll"); Optional = $true },
        # 歌词强制对齐 + 人声分离：对齐链接共享 ggml（CPU），分离链接 ONNX Runtime
        @{ Name = "歌词对齐/人声分离库";  Script = "build_aligner.ps1";       Output = (Join-Path $distDir "selenode_runtime_6.dll"); Optional = $true },
        # GPT-SoVITS 走 ONNX Runtime（不链接共享 ggml），依赖 ONNX 开发包、Rust 工具链与上游子模块
        @{ Name = "GPT-SoVITS 引擎库";    Script = "build_gpt_sovits.ps1";    Output = (Join-Path $distDir "selenode_runtime_9.dll"); Optional = $true }
    )

    foreach ($component in $components) {
        $scriptPath = Join-Path $engineDir $component.Script
        if (-not (Test-Path $scriptPath)) {
            throw "未找到 $($component.Name) 构建脚本: $scriptPath"
        }
        if (-not $WithEngine -and (Test-Path $component.Output)) {
            Write-Host "$(Split-Path $component.Output -Leaf) 已存在，跳过 $($component.Name)（-WithEngine 可强制重建）" -ForegroundColor DarkGray
            continue
        }

        Write-Host "构建 $($component.Name)..." -ForegroundColor Cyan
        # 用独立 powershell 进程执行：子脚本以 exit 返回退出码，避免污染当前脚本作用域
        $argList = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $scriptPath, '-Jobs', "$jobs")
        if ($WithEngine) { $argList += '-Clean' }
        & powershell.exe @argList
        if ($LASTEXITCODE -ne 0) {
            # 可选库（音乐、GPT-SoVITS）缺失时只是对应能力在运行期不可用，不阻断整体构建
            if ($component.Optional) {
                Write-Host "跳过 $($component.Name)：构建未通过 (exit code: $LASTEXITCODE)，运行期将禁用对应能力" -ForegroundColor Yellow
                continue
            }
            throw "$($component.Name) 构建失败 (exit code: $LASTEXITCODE)"
        }
    }
}

# ---------- 端点自述文档生成 ----------
# 调用本模块内的生成器解析 server/variable.go 中的 SystemEndpoints 统一路由注册表，
# 生成 server/endpoint_docs.gen.json（由 server 包经 go:embed 嵌入，经 /api-docs 提供）。
# 生成器运行在宿主平台，必须在设置 GOOS/GOARCH 之前执行。
function Invoke-EndpointDocsGenerate {
    Write-Host "生成端点自述文档（编译时）..." -ForegroundColor DarkGray
    $genDocArgs = @(
        "run", "./cmd/endpointdocs",
        "-service", "LunarHarness",
        "-display", "Lunar Harness",
        "-version", $buildVersion,
        "-src", (Join-Path $ScriptDir "server\variable.go"),
        "-out", (Join-Path $ScriptDir "server\endpoint_docs.gen.json"),
        "-docs-path", "/api-docs",
        "-extra", "GET|/|月华消息终端静态前端（内嵌 clients/lunar 资源）",
        "-extra", "GET|/mobile/|月华移动端静态前端（内嵌 clients/mobile 资源）",
        "-extra", "GET|/desktop/|琉璃桌面静态前端（内嵌 clients/crystal 资源）",
        "-extra", "GET|/library/|资源库静态前端（内嵌 clients/library 资源，需手动打开）",
        "-extra", "GET|/memory-ui/|记忆库内容管理静态前端（内嵌 clients/memory 资源，由前端群聊入口打开）",
        "-extra", "GET|/database-ui/|数据库管理静态前端（内嵌 clients/database 资源，由前端群聊入口打开）",
        "-extra", "GET|/assets/|前端公共资源（共享 ES Module / 第三方依赖 / 渲染引擎，内嵌 assets 资源）",
        "-extra", "GET|/ws|WebSocket 消息通道（结构化消息投递给全部连接；引擎总线原始帧仅投递给显式订阅 ?bus=1 的同频道连接）"
    )
    Push-Location $ScriptDir
    try {
        $genExitCode = Invoke-NativeCommand { & $Go @genDocArgs }
        if ($genExitCode -ne 0) { throw "端点自述文档生成失败" }
    }
    finally {
        Pop-Location
    }
}

# ---------- 安卓版同步编译 ----------
# 安卓工程自行把 clients/mobile 与 assets 内嵌资源同步进 APK（见 android/app/build.gradle.kts），
# 这里只负责调用 Gradle 并把产物复制到仓库根目录，与桌面端可执行文件并列输出。
function Invoke-AndroidBuild {
    if ($SkipAndroid) {
        Write-Host "已跳过安卓版编译 (-SkipAndroid)" -ForegroundColor DarkGray
        return
    }

    $androidDir = Join-Path $ScriptDir "android"
    $gradlew = Join-Path $androidDir "gradlew.bat"
    if ($TargetOS -ne "windows") {
        $gradlew = Join-Path $androidDir "gradlew"
    }
    if (-not (Test-Path $gradlew)) {
        throw "未找到安卓工程构建入口: $gradlew"
    }

    Write-Host "开始编译安卓版（assembleDebug）..." -ForegroundColor Cyan
    Push-Location $androidDir
    try {
        $exitCode = Invoke-NativeCommand { & $gradlew "assembleDebug" "-PappVersionName=$buildVersion" "--console=plain" }
        if ($exitCode -ne 0) { throw "安卓版编译失败 (exit code: $exitCode)" }
    }
    finally {
        Pop-Location
    }

    $apkPath = Join-Path $androidDir "app\build\outputs\apk\debug\app-debug.apk"
    if (-not (Test-Path $apkPath)) {
        throw "未找到安卓构建产物: $apkPath"
    }
    $targetApk = Join-Path $repoRoot "Lunar_Astral_Agents_Android.apk"
    Copy-Item -LiteralPath $apkPath -Destination $targetApk -Force
    Write-Host "✓ 安卓版构建成功: $targetApk" -ForegroundColor Green
}

# ---------- 编译主流程 ----------
try {
    Write-Host ""
    Write-Host "  Lunar_Astral_Agents 构建 (目标: $TargetOS / $TargetArch)" -ForegroundColor Cyan
    Write-Host ""

    # 编译图标
    Build-IconIfNeeded

    # 关闭已启动的月华服务
    Stop-RunningCore

    # VC++ 运行库随包携带：DLL 已存在时也要补齐，避免换机后缺库加载失败。
    Copy-VCRuntime -DestDir (Join-Path $repoRoot "local_data\engine")

    $binaryName = "Lunar_Astral_Agents.exe"
    if ($TargetOS -ne "windows") { $binaryName = $binaryName -replace '\.exe$', '' }

    # 按需构建统一推理引擎原生库（共享 ggml → 核心 → 图像 → 语音 → 音乐 → 歌词对齐/人声分离 → GPT-SoVITS）
    Invoke-EngineBuild

    # 本次构建统一版本号（Go / OpenAPI / Android 共用）
    Write-Host "构建版本号: $buildVersion" -ForegroundColor DarkGray

    # 生成端点自述文档（须在设置 GOOS/GOARCH 之前）
    Invoke-EndpointDocsGenerate

    # 启用 CGO（sqlite3 / onnxruntime 等依赖 C 运行时）
    $env:CGO_ENABLED = "1"
    $env:GOOS = $TargetOS
    $env:GOARCH = $TargetArch

    if ($TargetOS -eq "windows" -and -not (Get-Command gcc -ErrorAction SilentlyContinue)) {
        throw "未找到 GCC，CGO 编译需要 MinGW-w64 或 TDM-GCC"
    }

    Push-Location $ScriptDir
    try {
        # 输出到仓库根目录：可执行文件按自身所在目录解析 local_data / 模型目录
        # （窗口图标已内嵌进可执行文件，不依赖任何目录下的 .ico）
        $outputPath = "..\..\$binaryName"

        $ldflags = "-s -w -X LunarSubsystem/LunarHarness/internal/version.buildVersion=$buildVersion"

        $buildArgs = @(
            "build",
            "-ldflags=$ldflags",
            "-trimpath",
            "-o", $outputPath
        )
        $exitCode = Invoke-NativeCommand { & $Go $buildArgs }
        if ($exitCode -ne 0) { throw "Go build 失败" }
    }
    finally {
        Pop-Location
    }

    # 安卓图标与 exe 图标同源（assets\icons\icon.ico），必须在 Gradle 打包前生成
    Build-AndroidIcons

    # 安卓版与桌面端同批编译，APK 直接输出到仓库根目录
    Invoke-AndroidBuild

    Write-Host ""
    Write-Host "✓ Lunar_Astral_Agents 构建成功: $outputPath" -ForegroundColor Green
}
catch {
    Write-Host "`n[ERROR] Lunar_Astral_Agents 构建失败: $_" -ForegroundColor Red
    exit 1
}