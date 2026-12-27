# 构建脚本共享辅助 —— 由各 build.ps1 点源引入
#
# 用法（放到脚本靠前位置，$PSScriptRoot 可用之后）：
#     $repoRoot = $PSScriptRoot
#     while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot "subsystem\build_common.ps1"))) {
#         $repoRoot = Split-Path -Parent $repoRoot
#     }
#     if (-not $repoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
#     . (Join-Path $repoRoot "subsystem\build_common.ps1")
#
# Go 工具链定位统一由本文件提供：Find-Go 始终返回单个路径，安装多个 Go SDK 时也能正确选择
# （见下方 Find-Go 注释）。

# 将控制台输出编码统一为 UTF-8：Go/npm 等原生程序经管道输出 UTF-8 字节时，
# PowerShell 默认按系统 OEM 代码页（中文系统为 GBK）解码，会把
# "✓ 端点自述文档已生成" 之类输出显示成 "鉁?绔偣..." 乱码。
try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch { }

# ============================================================================
# 子项目编译脚本统一契约
# ----------------------------------------------------------------------------
# 所有 subsystem\*\build.ps1 遵循同一套参数、日志与收尾流程：
#   参数   -Mode build|test（默认 build）
#          -TargetOS windows|linux|darwin、-TargetArch amd64|arm64
#          -Version 仅对嵌入构建版本号的子项目提供
#   日志   Write-Banner / Write-Stage / Write-Step / Write-Info / Write-Ok /
#          Write-Warn / Write-Fail，颜色与前缀固定
#   错误   Invoke-BuildScript 统一捕获异常、打印 Write-Fail 并以 exit 1 退出
#   流程   build 模式产出可发布产物；test 模式只编译并执行单元测试，
#          由 Invoke-GoTests 输出逐包结果与汇总覆盖率
#   全量   仓库根 build.ps1 依次调用全部子项目的 build 模式，即「全量统一编译」；
#          单个子项目内部的重量级依赖（如统一推理引擎内核 / DLL）仍按需增量构建
# ============================================================================

<#
.SYNOPSIS
    从脚本目录向上定位仓库根目录（以 subsystem\build_common.ps1 为标记）。
.DESCRIPTION
    仅供已载入共享库的脚本使用；脚本自身定位共享库请用文件头的点源样例。
#>
function Resolve-RepoRoot {
    param([string]$ScriptDir = "")

    if (-not $ScriptDir) { $ScriptDir = (Get-Location).Path }
    $root = $ScriptDir
    while ($root) {
        if (Test-Path (Join-Path $root "subsystem\build_common.ps1")) { return $root }
        $parent = Split-Path -Parent $root
        if (-not $parent -or $parent -eq $root) { break }
        $root = $parent
    }
    throw "未找到仓库根目录（subsystem\build_common.ps1）"
}

# ---------- 统一日志 ----------
function Write-Banner {
    param(
        [Parameter(Mandatory = $true)][string]$Title,
        [string]$Detail = ""
    )
    Write-Host ""
    Write-Host ("  " + $Title) -ForegroundColor Cyan
    if ($Detail) { Write-Host ("  " + $Detail) -ForegroundColor DarkGray }
    Write-Host ""
}

function Write-Stage {
    param([Parameter(Mandatory = $true)][string]$Text)
    Write-Host ""
    Write-Host "--- $Text ---" -ForegroundColor Yellow
}

function Write-Step {
    param([Parameter(Mandatory = $true)][string]$Text)
    Write-Host "[步骤] $Text" -ForegroundColor Cyan
}

function Write-Info {
    param([Parameter(Mandatory = $true)][string]$Text)
    Write-Host "       $Text" -ForegroundColor DarkGray
}

function Write-Ok {
    param([Parameter(Mandatory = $true)][string]$Text)
    Write-Host "  ✓ $Text" -ForegroundColor Green
}

function Write-Warn {
    param([Parameter(Mandatory = $true)][string]$Text)
    Write-Host "  ! $Text" -ForegroundColor Yellow
}

function Write-Fail {
    param([Parameter(Mandatory = $true)][string]$Text)
    Write-Host ""
    Write-Host "[ERROR] $Text" -ForegroundColor Red
}

<#
.SYNOPSIS
    统一执行入口：捕获异常后打印错误并以非零码退出。
.DESCRIPTION
    各 build.ps1 用 Invoke-BuildScript -Name "..." -Body { ... } 包裹主流程，
    保证错误输出格式与退出码一致。
#>
function Invoke-BuildScript {
    param(
        [Parameter(Mandatory = $true)][string]$Name,
        [Parameter(Mandatory = $true)][scriptblock]$Body
    )
    try {
        & $Body
    }
    catch {
        Write-Fail "$Name 失败: $_"
        exit 1
    }
}

<#
.SYNOPSIS
    执行命令并把 stderr 当作普通输出显示，返回原生退出码。
#>
function Invoke-NativeCommand {
    param(
        [Parameter(Mandatory = $true)][scriptblock]$ScriptBlock
    )

    # 临时将 ErrorActionPreference 改为 Continue，避免 stderr 输出被当作错误
    $originalEAP = $ErrorActionPreference
    $ErrorActionPreference = "Continue"

    try {
        & $ScriptBlock 2>&1 | ForEach-Object {
            if ($_ -is [System.Management.Automation.ErrorRecord]) {
                Write-Host $_.Exception.Message -ForegroundColor DarkYellow
            }
            else {
                Write-Host $_
            }
        }
        return $LASTEXITCODE
    }
    finally {
        $ErrorActionPreference = $originalEAP
    }
}

<#
.SYNOPSIS
    生成或校验发布版本号（YY.MMDD.HHmm）；省略时按当前时间生成。
#>
function New-BuildVersion {
    param([string]$Version = "")

    $value = if ($Version) { $Version.Trim() } else { Get-Date -Format "yy.MMdd.HHmm" }
    if ($value -notmatch '^\d{2}\.\d{4}\.\d{4}$') {
        throw "版本号必须为 YY.MMDD.HHmm：$value"
    }
    return $value
}

<#
.SYNOPSIS
    单元测试模式使用宿主平台：清除交叉编译环境变量，Go 回落到本机 GOOS/GOARCH。
#>
function Use-HostGoTarget {
    Remove-Item Env:GOOS -ErrorAction SilentlyContinue
    Remove-Item Env:GOARCH -ErrorAction SilentlyContinue
}

<#
.SYNOPSIS
    定位 Go 工具链可执行文件。
.DESCRIPTION
    查找顺序：PATH -> 常见安装目录 -> go SDK 布局 %USERPROFILE%\sdk\go<版本>（版本号大者优先）。
    始终返回单个路径字符串；找不到返回 $null。
#>
function Find-Go {
    # 1) PATH（Windows 上优先 go.exe，其它平台退回 go）
    $cmd = Get-Command go.exe -ErrorAction SilentlyContinue
    if (-not $cmd) { $cmd = Get-Command go -ErrorAction SilentlyContinue }
    if ($cmd -and $cmd.Source) { return $cmd.Source }

    # 2) 常见安装目录
    foreach ($c in @(
            "C:\Program Files\Go\bin\go.exe",
            "C:\Go\bin\go.exe",
            (Join-Path $env:USERPROFILE "go\bin\go.exe")
        )) {
        if ($c -and (Test-Path $c)) { return $c }
    }

    # 3) %USERPROFILE%\sdk\goX.Y.Z —— 取版本号最大的一个
    if ($env:USERPROFILE) {
        $sdkRoot = Join-Path $env:USERPROFILE "sdk"
        if (Test-Path $sdkRoot) {
            $best = $null
            $bestVer = $null
            foreach ($d in @(Get-ChildItem $sdkRoot -Directory -Filter "go*" -ErrorAction SilentlyContinue)) {
                $exe = Join-Path $d.FullName "bin\go.exe"
                if (-not (Test-Path $exe)) { continue }

                $ver = $null
                if ($d.Name -match '^go(\d+(?:\.\d+)*)$') {
                    try { $ver = [version]$matches[1] } catch { $ver = $null }
                }

                if (-not $best) { $best = $exe; $bestVer = $ver; continue }
                if ($ver -and (-not $bestVer -or $ver -gt $bestVer)) { $best = $exe; $bestVer = $ver }
            }
            if ($best) { return $best }
        }
    }

    return $null
}

<#
.SYNOPSIS
    把 VC++ 运行库复制到目标目录，做 app-local 部署。
.DESCRIPTION
    统一推理原生库（selenode_runtime_*.dll、selenode_kernel*.dll）动态链接 MSVCP140 /
    VCRUNTIME140 / VCOMP140。目标机器未安装 VC++ 可再发行包时，这些原生库会因
    找不到依赖而加载失败，表现为主程序起不来。随包携带这 5 个 DLL（约 1 MB）即可
    免安装运行。

    来源优先级：$env:VCToolsRedistDir（VS 开发环境已加载时自动存在）
    -> C:\Program Files\Microsoft Visual Studio\*\*\VC\Redist\MSVC\<最新版本>\x64。
#>
function Copy-VCRuntime {
    param(
        [Parameter(Mandatory = $true)][string]$DestDir,
        [string[]]$Names = @(
            'msvcp140.dll',
            'msvcp140_atomic_wait.dll',
            'msvcp140_codecvt_ids.dll',
            'vcruntime140.dll',
            'vcruntime140_1.dll',
            'vcomp140.dll'
        )
    )

    # 解析到包含 x64 子目录的版本目录：VCToolsRedistDir 可能停在 MSVC 根或版本目录。
    $roots = @()
    if ($env:VCToolsRedistDir) { $roots += $env:VCToolsRedistDir }
    $roots += @(Get-ChildItem 'C:\Program Files\Microsoft Visual Studio\*\*\VC\Redist\MSVC' -Directory -ErrorAction SilentlyContinue |
        Select-Object -ExpandProperty FullName)
    $redistRoot = $null
    foreach ($root in $roots) {
        $root = $root.TrimEnd('\')
        if (Test-Path (Join-Path $root 'x64')) { $redistRoot = $root; break }
        $version = Get-ChildItem $root -Directory -ErrorAction SilentlyContinue |
            Sort-Object Name -Descending |
            Where-Object { Test-Path (Join-Path $_.FullName 'x64') } |
            Select-Object -First 1
        if ($version) {
            $redistRoot = $version.FullName
            break
        }
    }
    if (-not $redistRoot) {
        throw "未找到 VC 运行库目录（VC\Redist\MSVC\<版本>\x64）：请先安装 VS 开发工具或设置 VCToolsRedistDir"
    }

    $x64 = Join-Path $redistRoot 'x64'
    $searchDirs = @()
    foreach ($pattern in @('Microsoft.VC*.CRT', 'Microsoft.VC*.OpenMP')) {
        $dir = Get-ChildItem $x64 -Directory -Filter $pattern -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($dir) { $searchDirs += $dir.FullName }
    }
    if ($searchDirs.Count -eq 0) {
        throw "VC 运行库目录结构异常：$x64 下未找到 Microsoft.VC*.CRT"
    }

    New-Item -ItemType Directory -Force -Path $DestDir | Out-Null
    foreach ($name in $Names) {
        $src = $null
        foreach ($dir in $searchDirs) {
            $candidate = Join-Path $dir $name
            if (Test-Path $candidate) { $src = $candidate; break }
        }
        if (-not $src) {
            throw "缺少 VC 运行库 $name（查找范围: $($searchDirs -join '; ')）"
        }
        Copy-Item -Force $src (Join-Path $DestDir $name)
        Write-Host "已复制运行库 $name"
    }
}

<#
.SYNOPSIS
    定位 rsrc 图标编译工具（github.com/akavel/rsrc）。
.DESCRIPTION
    查找顺序：PATH -> %USERPROFILE%\go\bin -> go env GOPATH\bin。
#>
function Find-Rsrc {
    param([string]$GoPath)

    $cmd = Get-Command rsrc -ErrorAction SilentlyContinue
    if ($cmd -and $cmd.Source) { return $cmd.Source }

    $candidates = @()
    if ($env:USERPROFILE) { $candidates += (Join-Path $env:USERPROFILE "go\bin\rsrc.exe") }

    if (-not $GoPath) { $GoPath = Find-Go }
    if ($GoPath) {
        $gopath = $null
        try { $gopath = (& $GoPath env GOPATH 2>$null | Select-Object -First 1) } catch { }
        if ($gopath) {
            foreach ($p in ($gopath -split ';')) {
                if ($p.Trim()) { $candidates += (Join-Path $p.Trim() "bin\rsrc.exe") }
            }
        }
    }

    foreach ($c in $candidates) {
        if ($c -and (Test-Path $c)) { return $c }
    }
    return $null
}

<#
.SYNOPSIS
    读取 ico 目录，返回每一帧声明的尺寸与实际图像尺寸。
.DESCRIPTION
    解析 ico 目录与每帧数据，得到声明尺寸、实际像素尺寸与图像负载，
    供 New-CanonicalIco 判断是否需要规范化。
#>
function Get-IcoFrameList {
    param([Parameter(Mandatory = $true)][string]$Path)

    $bytes = [System.IO.File]::ReadAllBytes($Path)
    if ($bytes.Length -lt 6) { throw "图标文件损坏: $Path" }
    if ([System.BitConverter]::ToUInt16($bytes, 0) -ne 0 -or
        [System.BitConverter]::ToUInt16($bytes, 2) -ne 1) {
        throw "不是标准 ICO 文件: $Path"
    }
    $count = [int][System.BitConverter]::ToUInt16($bytes, 4)
    if ($count -le 0) { throw "图标文件不含图像帧: $Path" }

    $frames = @()
    for ($i = 0; $i -lt $count; $i++) {
        $entry = 6 + $i * 16
        $declW = [int]$bytes[$entry]
        $declH = [int]$bytes[$entry + 1]
        if ($declW -eq 0) { $declW = 256 }
        if ($declH -eq 0) { $declH = 256 }
        $length = [int][System.BitConverter]::ToUInt32($bytes, $entry + 8)
        $offset = [int][System.BitConverter]::ToUInt32($bytes, $entry + 12)
        if ($length -le 0 -or $offset -lt 0 -or $offset + $length -gt $bytes.Length) { continue }

        $payload = New-Object byte[] $length
        [System.Array]::Copy($bytes, $offset, $payload, 0, $length)

        $isPng = ($length -gt 24 -and $payload[0] -eq 0x89 -and $payload[1] -eq 0x50 -and
            $payload[2] -eq 0x4E -and $payload[3] -eq 0x47)
        if ($isPng) {
            $actualW = ([int]$payload[16] -shl 24) -bor ([int]$payload[17] -shl 16) -bor ([int]$payload[18] -shl 8) -bor [int]$payload[19]
            $actualH = ([int]$payload[20] -shl 24) -bor ([int]$payload[21] -shl 16) -bor ([int]$payload[22] -shl 8) -bor [int]$payload[23]
        }
        elseif ($length -ge 12) {
            $actualW = [System.BitConverter]::ToInt32($payload, 4)
            $actualH = [System.BitConverter]::ToInt32($payload, 8) / 2
        }
        else {
            $actualW = $declW
            $actualH = $declH
        }

        $frames += @{
            DeclW   = $declW
            DeclH   = $declH
            ActualW = [int]$actualW
            ActualH = [int]$actualH
            IsPng   = $isPng
            Payload = $payload
        }
    }
    if ($frames.Count -eq 0) { throw "图标文件不含可用图像帧: $Path" }
    return $frames
}

# 判断 ico 是否已是规范形态：16/24/32/48/64/128/256 各一帧，且声明尺寸等于实际尺寸。
function Test-IcoCanonical {
    param($Frames)

    foreach ($size in @(16, 24, 32, 48, 64, 128, 256)) {
        $hit = $Frames | Where-Object {
            $_.ActualW -eq $size -and $_.ActualH -eq $size -and
            $_.DeclW -eq $size -and $_.DeclH -eq $size
        }
        if (-not $hit) { return $false }
    }
    return $true
}

# 把单帧 ico 数据包装成单帧 ICO，交给 System.Drawing.Icon 解析（BMP 帧经此得到 Bitmap）。
function ConvertTo-FrameBitmap {
    param($Frame)

    Add-Type -AssemblyName System.Drawing

    if ($Frame.IsPng) {
        $stream = New-Object System.IO.MemoryStream -ArgumentList @(, $Frame.Payload)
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
        }
        finally { $stream.Dispose() }
        return $bitmap
    }

    $single = New-Object byte[] (22 + $Frame.Payload.Length)
    [System.Array]::Copy([System.BitConverter]::GetBytes([UInt16]0), 0, $single, 0, 2)
    [System.Array]::Copy([System.BitConverter]::GetBytes([UInt16]1), 0, $single, 2, 2)
    [System.Array]::Copy([System.BitConverter]::GetBytes([UInt16]1), 0, $single, 4, 2)
    $single[6] = [byte]$(if ($Frame.DeclW -ge 256) { 0 } else { $Frame.DeclW })
    $single[7] = [byte]$(if ($Frame.DeclH -ge 256) { 0 } else { $Frame.DeclH })
    $single[8] = 0
    $single[9] = 0
    [System.Array]::Copy([System.BitConverter]::GetBytes([UInt16]1), 0, $single, 10, 2)
    [System.Array]::Copy([System.BitConverter]::GetBytes([UInt16]32), 0, $single, 12, 2)
    [System.Array]::Copy([System.BitConverter]::GetBytes([UInt32]$Frame.Payload.Length), 0, $single, 14, 4)
    [System.Array]::Copy([System.BitConverter]::GetBytes([UInt32]22), 0, $single, 18, 4)
    [System.Array]::Copy($Frame.Payload, 0, $single, 22, $Frame.Payload.Length)

    $stream = New-Object System.IO.MemoryStream -ArgumentList @(, $single)
    try {
        $icon = New-Object System.Drawing.Icon -ArgumentList $stream
        try { return $icon.ToBitmap() }
        finally { $icon.Dispose() }
    }
    finally { $stream.Dispose() }
}

# 按目标边长高质量缩放并输出 32bpp ARGB 位图。
function New-IconScaledBitmap {
    param(
        [System.Drawing.Image]$Source,
        [int]$Size
    )

    $bitmap = New-Object System.Drawing.Bitmap($Size, $Size, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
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
    return $bitmap
}

# 把位图编码为 32bpp DIB 帧（BITMAPINFOHEADER + 自底向上的 BGRA + 全零 AND 掩码）。
function ConvertTo-IconDib {
    param(
        [System.Drawing.Bitmap]$Bitmap,
        [int]$Size
    )

    $maskRow = [int]([math]::Ceiling($Size / 32.0) * 4)
    $maskSize = $maskRow * $Size
    $xorSize = $Size * $Size * 4

    $stream = New-Object System.IO.MemoryStream
    $writer = New-Object System.IO.BinaryWriter($stream)
    try {
        $writer.Write([UInt32]40)                 # biSize
        $writer.Write([Int32]$Size)               # biWidth
        $writer.Write([Int32]($Size * 2))         # biHeight（XOR + AND）
        $writer.Write([UInt16]1)                  # biPlanes
        $writer.Write([UInt16]32)                 # biBitCount
        $writer.Write([UInt32]0)                  # biCompression = BI_RGB
        $writer.Write([UInt32]$xorSize)           # biSizeImage
        $writer.Write([Int32]0)                   # biXPelsPerMeter
        $writer.Write([Int32]0)                   # biYPelsPerMeter
        $writer.Write([UInt32]0)                  # biClrUsed
        $writer.Write([UInt32]0)                  # biClrImportant

        $rect = New-Object System.Drawing.Rectangle(0, 0, $Size, $Size)
        $data = $Bitmap.LockBits($rect, [System.Drawing.Imaging.ImageLockMode]::ReadOnly, [System.Drawing.Imaging.PixelFormat]::Format32bppArgb)
        try {
            $stride = $data.Stride
            $buffer = New-Object byte[] ($stride * $Size)
            [System.Runtime.InteropServices.Marshal]::Copy($data.Scan0, $buffer, 0, $buffer.Length)
        }
        finally { $Bitmap.UnlockBits($data) }

        # Format32bppArgb 在内存里就是 BGRA，DIB 只要求行序自底向上
        for ($y = $Size - 1; $y -ge 0; $y--) { $writer.Write($buffer, $y * $stride, $Size * 4) }
        $writer.Write((New-Object byte[] $maskSize))
        $writer.Flush()
        # 逗号阻止 PowerShell 把 byte[] 展开成 Object[]，否则调用方拿到的不是字节数组
        return ,$stream.ToArray()
    }
    finally {
        $writer.Dispose()
        $stream.Dispose()
    }
}

<#
.SYNOPSIS
    把任意 ico 规范化为 16/24/32/48/64/128/256 七帧、声明尺寸等于实际尺寸的 ico。
.DESCRIPTION
    统一输出 16/24/32/48/64/128/256 七帧、声明尺寸等于实际尺寸的 ico：
    小尺寸写 32bpp DIB，128/256 写 PNG，Windows 在各视图与 DPI 下都能命中原生档位。
#>
function New-CanonicalIco {
    param(
        [Parameter(Mandatory = $true)]$Frames,
        [Parameter(Mandatory = $true)][string]$TargetPath
    )

    Add-Type -AssemblyName System.Drawing

    $largest = $Frames | Sort-Object -Property @{ Expression = { $_.ActualW * $_.ActualH } } -Descending | Select-Object -First 1
    $source = ConvertTo-FrameBitmap -Frame $largest
    try {
        $encoded = @()
        foreach ($size in @(16, 24, 32, 48, 64)) {
            $small = New-IconScaledBitmap -Source $source -Size $size
            try { $encoded += @{ Size = $size; IsPng = $false; Data = (ConvertTo-IconDib -Bitmap $small -Size $size) } }
            finally { $small.Dispose() }
        }
        foreach ($size in @(128, 256)) {
            $large = New-IconScaledBitmap -Source $source -Size $size
            try {
                $ms = New-Object System.IO.MemoryStream
                try {
                    $large.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png)
                    $encoded += @{ Size = $size; IsPng = $true; Data = $ms.ToArray() }
                }
                finally { $ms.Dispose() }
            }
            finally { $large.Dispose() }
        }
    }
    finally { $source.Dispose() }

    $dir = Split-Path -Parent $TargetPath
    if ($dir -and -not (Test-Path $dir)) { New-Item -ItemType Directory -Force -Path $dir | Out-Null }

    $stream = New-Object System.IO.MemoryStream
    $writer = New-Object System.IO.BinaryWriter($stream)
    try {
        $writer.Write([UInt16]0)
        $writer.Write([UInt16]1)
        $writer.Write([UInt16]$encoded.Count)

        $offset = 6 + 16 * $encoded.Count
        foreach ($frame in $encoded) {
            $writer.Write([byte]$(if ($frame.Size -ge 256) { 0 } else { $frame.Size }))
            $writer.Write([byte]$(if ($frame.Size -ge 256) { 0 } else { $frame.Size }))
            $writer.Write([byte]0)
            $writer.Write([byte]0)
            $writer.Write([UInt16]1)
            $writer.Write([UInt16]32)
            $writer.Write([UInt32]$frame.Data.Length)
            $writer.Write([UInt32]$offset)
            $offset += $frame.Data.Length
        }
        foreach ($frame in $encoded) { $writer.Write($frame.Data) }
        $writer.Flush()
        [System.IO.File]::WriteAllBytes($TargetPath, $stream.ToArray())
    }
    finally {
        $writer.Dispose()
        $stream.Dispose()
    }
}

<#
.SYNOPSIS
    把 ico 编译成 icon.syso（重新生成并校验）。
.DESCRIPTION
    icon.syso 是 .gitignore 的构建产物。生成时要求 rsrc 可用，并校验产物为匹配目标架构、
    含非空 .rsrc 段的 COFF。是否需要重新生成由 Update-IconSyso 按内容哈希决定。
#>
function New-WindowsIconSyso {
    param(
        [Parameter(Mandatory = $true)][string]$IconPath,
        [Parameter(Mandatory = $true)][string]$SysoPath,
        [string]$Arch = "amd64",
        [string]$GoPath
    )

    if (-not (Test-Path $IconPath)) { throw "未找到 exe 图标源文件: $IconPath" }

    # 源 ico 若不是固定七帧、或声明尺寸与实际像素不一致，先规范化再嵌入：
    # 只有结构固定的图标，每次构建才会得到完全相同的 exe 图标尺寸表现。
    $embedIcon = (Resolve-Path $IconPath).Path
    $frames = Get-IcoFrameList -Path $embedIcon
    if (-not (Test-IcoCanonical -Frames $frames)) {
        $hash = [System.Security.Cryptography.SHA256]::Create()
        try { $digest = $hash.ComputeHash([System.IO.File]::ReadAllBytes($embedIcon)) } finally { $hash.Dispose() }
        $name = -join ($digest[0..7] | ForEach-Object { $_.ToString("x2") })
        $cacheDir = Join-Path ([System.IO.Path]::GetTempPath()) "LunarBuildIcons"
        $embedIcon = Join-Path $cacheDir ($name + ".ico")
        if (-not (Test-Path $embedIcon) -or (Get-Item $embedIcon).Length -le 0) {
            New-CanonicalIco -Frames $frames -TargetPath $embedIcon
        }
        Write-Host ("图标已规范化为 16/24/32/48/64/128/256 多尺寸 ICO（源: {0}）" -f $IconPath) -ForegroundColor DarkGray
    }

    $rsrc = Find-Rsrc -GoPath $GoPath
    if (-not $rsrc) {
        $where = if ($env:USERPROFILE) { Join-Path $env:USERPROFILE "go\bin" } else { "GOPATH\bin" }
        throw "未找到 rsrc（github.com/akavel/rsrc），Windows 构建需要它嵌入 exe 图标。请先运行 go install github.com/akavel/rsrc@latest，或把 $where 加入 PATH。"
    }

    $parent = Split-Path -Parent $SysoPath
    if ($parent -and -not (Test-Path $parent)) { New-Item -ItemType Directory -Force -Path $parent | Out-Null }
    if (Test-Path $SysoPath) { Remove-Item -LiteralPath $SysoPath -Force }

    & $rsrc -arch $Arch -ico $embedIcon -o $SysoPath
    if ($LASTEXITCODE -ne 0) { throw "rsrc 图标编译失败 (exit code: $LASTEXITCODE)" }
    if (-not (Test-Path $SysoPath) -or (Get-Item $SysoPath).Length -le 0) { throw "rsrc 未生成有效的 icon.syso: $SysoPath" }

    # 校验 COFF 头：机器码与目标架构一致，且存在非空 .rsrc 段
    $bytes = [System.IO.File]::ReadAllBytes($SysoPath)
    if ($bytes.Length -lt 40) { throw "icon.syso 内容异常（过短）: $SysoPath" }
    $machine = [System.BitConverter]::ToUInt16($bytes, 0)
    $expected = @{ "386" = 0x014C; "amd64" = 0x8664; "arm64" = 0xAA64 }[$Arch]
    if ($expected -and $machine -ne $expected) {
        throw ("icon.syso 架构不匹配：期望 {0} (0x{1:X4})，实际 0x{2:X4}" -f $Arch, $expected, $machine)
    }
    $sectionCount = [System.BitConverter]::ToUInt16($bytes, 2)
    $sectionTable = 20 + [System.BitConverter]::ToUInt16($bytes, 16)
    $hasRsrc = $false
    for ($i = 0; $i -lt $sectionCount; $i++) {
        $offset = $sectionTable + $i * 40
        if ($offset + 40 -gt $bytes.Length) { break }
        $name = [System.Text.Encoding]::ASCII.GetString($bytes, $offset, 8).TrimEnd([char]0)
        if ($name -eq ".rsrc" -and [System.BitConverter]::ToUInt32($bytes, $offset + 16) -gt 0) { $hasRsrc = $true }
    }
    if (-not $hasRsrc) { throw "icon.syso 不含有效的 .rsrc 段: $SysoPath" }
}

<#
.SYNOPSIS
    取 Go 工具链并校验存在，返回可执行文件路径；找不到则抛出可读错误。
#>
function Resolve-Go {
    param([string]$Purpose = "构建")

    $go = Find-Go
    if (-not $go) {
        throw "未找到 Go 工具链（$Purpose）：已查找 PATH、常见安装目录与 %USERPROFILE%\sdk\go*，请安装 Go 或将其加入 PATH。"
    }

    # 部分测试与生成器会在子进程中再次调用 go；把定位到的工具链目录补进 PATH，
    # 保证「脚本能找到 Go」与「子进程能找到 Go」口径一致。
    $goDir = Split-Path -Parent $go
    if ($goDir) {
        $pathItems = @($env:PATH -split ';' | Where-Object { $_ })
        if ($pathItems -notcontains $goDir) {
            $env:PATH = "$goDir;$env:PATH"
        }
    }
    return $go
}

<#
.SYNOPSIS
    编译并执行 Go 单元测试，输出逐包结果与汇总覆盖率。
.DESCRIPTION
    - 始终使用宿主平台（交叉编译的测试无法在本机执行）；
    - -count=1 跳过测试结果缓存，保证每次都是真实执行；
    - 覆盖率写入 CoverProfile，结束后用 go tool cover -func 输出总覆盖率；
    - 任一包测试失败即抛出异常，由 Invoke-BuildScript 统一收尾。
#>
function Invoke-GoTests {
    param(
        [Parameter(Mandatory = $true)][string]$Go,
        [Parameter(Mandatory = $true)][string]$ProjectDir,
        [Parameter(Mandatory = $true)][string]$Name,
        [string]$CoverProfile = "",
        [switch]$CGO
    )

    if (-not $CoverProfile) {
        $safeName = ($Name -replace '[^\w.-]', '_')
        $CoverProfile = Join-Path ([System.IO.Path]::GetTempPath()) ("lunar-" + $safeName + ".cover")
    }
    $coverDir = Split-Path -Parent $CoverProfile
    if ($coverDir -and -not (Test-Path $coverDir)) { New-Item -ItemType Directory -Force -Path $coverDir | Out-Null }
    if (Test-Path $CoverProfile) { Remove-Item -LiteralPath $CoverProfile -Force }

    Use-HostGoTarget
    if ($CGO) { $env:CGO_ENABLED = "1" }

    Write-Step "$Name 单元测试（宿主平台）"
    Push-Location $ProjectDir
    try {
        $testArgs = @("test", "./...", "-count=1", "-coverprofile=$CoverProfile")
        $exitCode = Invoke-NativeCommand { & $Go @testArgs }

        # go tool cover 需要在 Go module 目录内执行，否则会按包路径解析参数
        if ($exitCode -eq 0 -and (Test-Path $CoverProfile)) {
            $coverageLine = (& $Go tool cover "-func=$CoverProfile" 2>$null | Select-Object -Last 1)
        }
    }
    finally {
        Pop-Location
    }
    if ($exitCode -ne 0) { throw "$Name 单元测试失败 (exit code: $exitCode)" }

    if ($coverageLine) {
        Write-Ok "$Name 单元测试通过"
        Write-Ok "覆盖率汇总: $coverageLine"
        Write-Info "覆盖率明细: $CoverProfile"
    }
    else {
        Write-Warn "$Name 单元测试通过；未生成覆盖率数据（无测试用例）"
    }
}

# ---------- 图标（icon.syso）哈希缓存 ----------
function Get-StringSha256 {
    param([Parameter(Mandatory = $true)][string]$Text)

    $sha = [System.Security.Cryptography.SHA256]::Create()
    try { $bytes = $sha.ComputeHash([System.Text.Encoding]::UTF8.GetBytes($Text)) }
    finally { $sha.Dispose() }
    return ([System.BitConverter]::ToString($bytes) -replace '-', '').ToLowerInvariant()
}

function Get-FileSha256 {
    param([Parameter(Mandatory = $true)][string]$Path)

    $sha = [System.Security.Cryptography.SHA256]::Create()
    try {
        $stream = [System.IO.File]::OpenRead($Path)
        try { $bytes = $sha.ComputeHash($stream) }
        finally { $stream.Dispose() }
    }
    finally { $sha.Dispose() }
    return ([System.BitConverter]::ToString($bytes) -replace '-', '').ToLowerInvariant()
}

<#
.SYNOPSIS
    按源图标内容哈希生成 icon.syso；源与产物均未变化时跳过。
.DESCRIPTION
    缓存状态记录源路径、源 SHA256、目标架构与产物 SHA256；任一项变化或产物缺失时重新生成。
#>
function Update-IconSyso {
    param(
        [Parameter(Mandatory = $true)][string]$IconPath,
        [Parameter(Mandatory = $true)][string]$SysoPath,
        [string]$Arch = "amd64",
        [string]$GoPath,
        [string]$StateDir = ""
    )

    if (-not (Test-Path $IconPath)) { throw "未找到图标源文件: $IconPath" }
    $iconFull = (Resolve-Path $IconPath).Path
    $sysoFull = [System.IO.Path]::GetFullPath($SysoPath)

    if (-not $StateDir) {
        $StateDir = Join-Path ([System.IO.Path]::GetTempPath()) "LunarIconCache"
    }
    if (-not (Test-Path $StateDir)) { New-Item -ItemType Directory -Force -Path $StateDir | Out-Null }
    $statePath = Join-Path $StateDir ((Get-StringSha256 $sysoFull) + ".json")

    $sourceHash = Get-FileSha256 -Path $iconFull
    if (Test-Path $statePath) {
        $state = $null
        try { $state = Get-Content -Raw -LiteralPath $statePath | ConvertFrom-Json } catch { $state = $null }
        if ($state -and
            $state.source -eq $iconFull -and
            $state.sourceSha256 -eq $sourceHash -and
            $state.arch -eq $Arch -and
            (Test-Path $sysoFull) -and
            (Get-Item $sysoFull).Length -gt 0 -and
            (Get-FileSha256 -Path $sysoFull) -eq $state.sysoSha256) {
            Write-Info "图标未变更，跳过生成: $sysoFull"
            return $false
        }
    }

    New-WindowsIconSyso -IconPath $iconFull -SysoPath $sysoFull -Arch $Arch -GoPath $GoPath

    $record = [ordered]@{
        source       = $iconFull
        sourceSha256 = $sourceHash
        arch         = $Arch
        syso         = $sysoFull
        sysoSha256   = (Get-FileSha256 -Path $sysoFull)
        generatedAt  = (Get-Date).ToString("o")
    }
    $json = ($record | ConvertTo-Json)
    [System.IO.File]::WriteAllText($statePath, $json, (New-Object System.Text.UTF8Encoding($false)))
    Write-Ok "已生成图标: $sysoFull"
    return $true
}

# ---------- Ninja / MSVC 头文件依赖前缀校验 ----------
# Windows PowerShell 5.1（.NET Framework）没有 Encoding.Latin1，用 ISO-8859-1 代码页做字节级等价表示
function Get-MsvcLatin1Encoding {
    return [System.Text.Encoding]::GetEncoding(28591)
}

<#
.SYNOPSIS
    探测 cl.exe 实际输出的 /showIncludes 提示前缀字节。
.DESCRIPTION
    MSVC 提示行编码跟随控制台输出代码页；CMake 生成 rules.ninja 时按系统 ANSI
    代码页处理，两者不一致就会把前缀写成乱码。这里直接用当前控制台环境运行
    cl.exe 取得真实前缀字节，作为校验与修正的依据。
#>
function Get-MsvcShowIncludesPrefixBytes {
    param(
        [Parameter(Mandatory = $true)][string]$BuildDir,
        [Parameter(Mandatory = $true)][string]$ClPath
    )

    $latin1 = Get-MsvcLatin1Encoding
    $probeDir = Join-Path $BuildDir 'CMakeFiles\showincludes-probe'
    try {
        New-Item -ItemType Directory -Force -Path $probeDir | Out-Null
        $src = Join-Path $probeDir 'probe.cpp'
        $obj = Join-Path $probeDir 'probe.obj'
        $out = Join-Path $probeDir 'out.txt'
        [System.IO.File]::WriteAllText($src, "#include <cstdio>`r`n", (New-Object System.Text.UTF8Encoding($false)))
        if (Test-Path $out) { Remove-Item -Force $out }
        & cmd.exe /d /c "`"$ClPath`" /nologo /showIncludes /c `"$src`" /Fo`"$obj`" > `"$out`" 2>&1"
        if (-not (Test-Path $out)) { return $null }
        $probeText = $latin1.GetString([System.IO.File]::ReadAllBytes($out))
        foreach ($line in ($probeText -split "`n")) {
            $pathMatch = [regex]::Match($line, '[A-Za-z]:\\')
            if ($pathMatch.Success) { return $latin1.GetBytes($line.Substring(0, $pathMatch.Index)) }
        }
        return $null
    }
    catch {
        Write-Warn "MSVC showIncludes 前缀探测失败: $($_.Exception.Message)"
        return $null
    }
    finally {
        if (Test-Path $probeDir) { Remove-Item -Recurse -Force $probeDir -ErrorAction SilentlyContinue }
    }
}

<#
.SYNOPSIS
    校验 Ninja 构建目录记录的 MSVC /showIncludes 前缀是否与 cl.exe 实际输出一致。
.DESCRIPTION
    CMake 在非 UTF-8 代码页下探测前缀时，会把中文提示行按错误编码写进
    CMakeFiles/rules.ninja（如「注意: 包含文件:」被写成乱码）。ninja 的 msvc
    依赖解析因此永远匹配不到 include 行，所有对象记录 0 个头文件依赖：此后改动
    头文件不会触发重编，增量产物里会同时存在按旧/新头文件布局编译的对象，运行期
    表现为堆损坏或访问冲突。每次构建前校验，前缀不一致即拒绝复用构建目录。
#>
function Test-MsvcShowIncludesPrefix {
    param(
        [Parameter(Mandatory = $true)][string]$BuildDir,
        [Parameter(Mandatory = $true)][string]$ClPath
    )

    $latin1 = Get-MsvcLatin1Encoding
    $rules = Join-Path $BuildDir 'CMakeFiles\rules.ninja'
    if (-not (Test-Path $rules)) { return $true }
    $text = $latin1.GetString([System.IO.File]::ReadAllBytes($rules))
    $m = [regex]::Match($text, 'msvc_deps_prefix = ([^\r\n]+)')
    if (-not $m.Success) { return $true }
    $recorded = $latin1.GetBytes($m.Groups[1].Value)

    $actual = Get-MsvcShowIncludesPrefixBytes -BuildDir $BuildDir -ClPath $ClPath
    if (-not $actual) { return $true }
    if ($actual.Length -ne $recorded.Length) { return $false }
    for ($i = 0; $i -lt $actual.Length; $i++) {
        if ($actual[$i] -ne $recorded[$i]) { return $false }
    }
    return $true
}

<#
.SYNOPSIS
    把 Ninja 构建目录 rules.ninja 里的 msvc_deps_prefix 修正为 cl.exe 实际输出字节。
.DESCRIPTION
    CMake 生成 rules.ninja 时对 msvc_deps_prefix 的编码取决于探测时的控制台代码页，
    与构建时 cl.exe 的实际输出可能不一致。构建前按当前环境探测到的真实前缀字节
    重写该行，保证 ninja 能正确解析 /showIncludes 并记录头文件依赖。
#>
function Sync-MsvcShowIncludesPrefix {
    param(
        [Parameter(Mandatory = $true)][string]$BuildDir,
        [Parameter(Mandatory = $true)][string]$ClPath
    )

    $rules = Join-Path $BuildDir 'CMakeFiles\rules.ninja'
    if (-not (Test-Path $rules)) { return }
    $latin1 = Get-MsvcLatin1Encoding
    $raw = [System.IO.File]::ReadAllBytes($rules)
    $m = [regex]::Match($latin1.GetString($raw), 'msvc_deps_prefix = ([^\r\n]+)')
    if (-not $m.Success) { return }
    $recorded = $latin1.GetBytes($m.Groups[1].Value)

    $actual = Get-MsvcShowIncludesPrefixBytes -BuildDir $BuildDir -ClPath $ClPath
    if (-not $actual) { return }
    if ($actual.Length -eq $recorded.Length) {
        $same = $true
        for ($i = 0; $i -lt $actual.Length; $i++) {
            if ($actual[$i] -ne $recorded[$i]) { $same = $false; break }
        }
        if ($same) { return }
    }

    $start = $m.Groups[1].Index
    $end = $start + $m.Groups[1].Length
    $tailLen = $raw.Length - $end
    $patched = New-Object byte[] ($start + $actual.Length + $tailLen)
    [System.Array]::Copy($raw, 0, $patched, 0, $start)
    [System.Array]::Copy($actual, 0, $patched, $start, $actual.Length)
    [System.Array]::Copy($raw, $end, $patched, $start + $actual.Length, $tailLen)
    [System.IO.File]::WriteAllBytes($rules, $patched)
    Write-Host "已修正 Ninja 头文件依赖前缀编码: $rules"
}
