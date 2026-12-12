#requires -Version 5.1
<#
.SYNOPSIS
    构建随包分发的 LGPL 版 FFmpeg（禁用全部 GPL 组件），产物部署到 local_data/engine/ffmpeg。

.DESCRIPTION
    媒体层只通过子进程调用 ffmpeg / ffprobe，不链接 libav*。这里产出两个独立可执行文件：
    仅启用 demux / decode / scale / 音频重采样与 PNG 帧输出所需组件，许可证为 LGPL-2.1-or-later。
    HTTPS 由 Windows SChannel 提供（--enable-schannel），不引入 OpenSSL/GnuTLS 或额外运行时 DLL。
    构建依赖 MinGW-w64（gcc / ar / mingw32-make）与 Git for Windows 自带的 POSIX 工具
    （bash / sed / grep 等充当 configure 的 shell 环境），不使用 MSYS2、不启用 x86 汇编。

.PARAMETER Clean
    清理 out/ffmpeg 下的构建产物（保留已校验的 vendor 源码包）后重新构建。

.PARAMETER SkipDeploy
    只构建，不复制到 local_data/engine/ffmpeg。

.PARAMETER Jobs
    并行编译任务数，默认 16。
#>
[CmdletBinding()]
param(
    [switch]$Clean,
    [switch]$SkipDeploy,
    [int]$Jobs = 16
)

# 原生编译器/构建工具会把警告写到 stderr；在 PowerShell 5 下 Stop 会把警告
# 当成终止错误。这里统一用 Continue，并以 $LASTEXITCODE 判定失败。
$ErrorActionPreference = 'Continue'

$FF_VERSION = '8.1.4'
# 构建签名变化（例如启用 SChannel TLS）时强制重建，避免复用旧配置的产物。
$FF_BUILD_SIGNATURE = "$FF_VERSION|schannel-tls"
$FF_URL = "https://ffmpeg.org/releases/ffmpeg-$FF_VERSION.tar.xz"
$FF_SHA256 = '8155BDAF6640BFCEC206D543A152832D1737A225EB64EDF7D9E4F912F0F04BAC'
$ZLIB_VERSION = '1.3.1'
$ZLIB_URL = "https://github.com/madler/zlib/archive/refs/tags/v$ZLIB_VERSION.tar.gz"
$ZLIB_SHA256 = '17E88863F3600672AB49182F217281B6FC4D3C762BDE361935E436A95214D05C'

$lunarBuild = $PSScriptRoot
$repoRoot = $lunarBuild
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot 'subsystem\build_common.ps1'))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw '未找到仓库根目录（subsystem\build_common.ps1）' }
. (Join-Path $repoRoot 'subsystem\build_common.ps1')

$outRoot = Join-Path $lunarBuild 'out'
$buildRoot = Join-Path $outRoot 'ffmpeg'
$srcRoot = Join-Path $buildRoot 'src'
$vendorDir = Join-Path $buildRoot 'vendor'
$distDir = Join-Path $buildRoot 'dist'
$zlibBuild = Join-Path $buildRoot 'zlib-build'
$zlibInclude = Join-Path $buildRoot 'zlib-include'
$logDir = Join-Path $outRoot 'logs'
$cfgLog = Join-Path $logDir 'configure_ffmpeg.log'
New-Item -ItemType Directory -Force -Path $logDir | Out-Null
$destDir = Join-Path $repoRoot 'local_data\engine\ffmpeg'

function Show-Tail {
    param([string]$Path, [int]$Lines = 80)
    if (Test-Path $Path) {
        Write-Host "----- tail $Path -----"
        Get-Content $Path -Tail $Lines | ForEach-Object { Write-Host $_ }
    }
}

function Resolve-Tool {
    param([string]$Name, [string[]]$Candidates)
    $cmd = Get-Command $Name -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    foreach ($candidate in $Candidates) {
        if ($candidate -and (Test-Path $candidate)) { return $candidate }
    }
    throw "未找到 $Name（请安装 MinGW-w64 并加入 PATH）"
}

function Resolve-GitBash {
    $candidates = @()
    if ($env:GIT_INSTALL_ROOT) {
        $candidates += (Join-Path $env:GIT_INSTALL_ROOT 'usr\bin\bash.exe')
        $candidates += (Join-Path $env:GIT_INSTALL_ROOT 'bin\bash.exe')
    }
    $git = Get-Command git -ErrorAction SilentlyContinue
    if ($git) {
        $gitRoot = Split-Path (Split-Path $git.Source -Parent) -Parent
        $candidates += (Join-Path $gitRoot 'usr\bin\bash.exe')
        $candidates += (Join-Path $gitRoot 'bin\bash.exe')
    }
    $candidates += 'D:\Git\usr\bin\bash.exe'
    foreach ($candidate in $candidates) {
        if ($candidate -and (Test-Path $candidate)) { return $candidate }
    }
    throw '未找到 Git for Windows 的 bash.exe（configure 需要 POSIX shell 与 sed/grep）'
}

function Convert-ToUnixPath {
    param([string]$Path)
    $full = [IO.Path]::GetFullPath($Path)
    if ($full.Length -ge 2 -and $full[1] -eq ':') {
        return '/' + $full.Substring(0, 1).ToLower() + ($full.Substring(2) -replace '\\', '/')
    }
    return ($full -replace '\\', '/')
}

function Get-VerifiedSource {
    param([string]$Url, [string]$File, [string]$Sha256)
    New-Item -ItemType Directory -Force -Path $vendorDir | Out-Null
    $target = Join-Path $vendorDir $File
    if (Test-Path $target) {
        $actual = (Get-FileHash $target -Algorithm SHA256).Hash
        if ($actual -eq $Sha256) { return $target }
        Remove-Item -Force $target
    }
    Write-Host "下载 $Url"
    $ProgressPreference = 'SilentlyContinue'
    try {
        Invoke-WebRequest -Uri $Url -OutFile $target -TimeoutSec 600
    } catch {
        throw "下载失败 ${Url}: $($_.Exception.Message)"
    }
    $actual = (Get-FileHash $target -Algorithm SHA256).Hash
    if ($actual -ne $Sha256) {
        Remove-Item -Force $target
        throw "$File 校验失败: $actual != $Sha256"
    }
    return $target
}

$gcc = Resolve-Tool 'gcc' @('D:\mingw64\bin\gcc.exe')
$ar = Resolve-Tool 'ar' @('D:\mingw64\bin\ar.exe')
$strip = Resolve-Tool 'strip' @('D:\mingw64\bin\strip.exe')
$make = Resolve-Tool 'mingw32-make' @('D:\mingw64\bin\mingw32-make.exe')
$bash = Resolve-GitBash
$mingwBin = Split-Path $gcc -Parent
$gitBin = Split-Path $bash -Parent

if ($Clean -and (Test-Path $buildRoot)) {
    Write-Host "清理构建产物（保留 vendor 源码包）: $buildRoot"
    foreach ($child in 'src', 'dist', 'zlib-build', 'zlib-include') {
        $path = Join-Path $buildRoot $child
        if (Test-Path $path) { Remove-Item -Recurse -Force $path }
    }
    Get-ChildItem $logDir -Filter '*ffmpeg*.log' -File -ErrorAction SilentlyContinue |
        Remove-Item -Force
}
New-Item -ItemType Directory -Force -Path $srcRoot, $distDir, $zlibBuild, $zlibInclude | Out-Null

$ffArchive = Get-VerifiedSource $FF_URL "ffmpeg-$FF_VERSION.tar.xz" $FF_SHA256
$zlibArchive = Get-VerifiedSource $ZLIB_URL "zlib-$ZLIB_VERSION.tar.gz" $ZLIB_SHA256

$ffSrc = Join-Path $srcRoot "ffmpeg-$FF_VERSION"
if (-not (Test-Path (Join-Path $ffSrc 'configure'))) {
    Write-Host "[1/5] 解压 FFmpeg $FF_VERSION"
    & tar -xf $ffArchive -C $srcRoot
    if ($LASTEXITCODE -ne 0) { throw "解压 FFmpeg 失败 ($LASTEXITCODE)" }
}

$zlibSrcName = "zlib-$ZLIB_VERSION"
$zlibSrc = Join-Path $srcRoot $zlibSrcName
if (-not (Test-Path (Join-Path $zlibSrc 'zlib.h'))) {
    Write-Host "[2/5] 解压 zlib $ZLIB_VERSION"
    & tar -xzf $zlibArchive -C $srcRoot
    if ($LASTEXITCODE -ne 0) { throw "解压 zlib 失败 ($LASTEXITCODE)" }
    # GitHub 归档目录为 zlib-<version>，保持一致。
}

$libz = Join-Path $zlibBuild 'libz.a'
if (-not (Test-Path $libz)) {
    Write-Host "[3/5] 编译 zlib（静态）"
    Copy-Item -Force (Join-Path $zlibSrc 'zlib.h') $zlibInclude
    Copy-Item -Force (Join-Path $zlibSrc 'zconf.h') $zlibInclude
    $sources = 'adler32', 'compress', 'crc32', 'deflate', 'gzclose', 'gzlib', 'gzread',
               'gzwrite', 'infback', 'inffast', 'inflate', 'inftrees', 'trees', 'uncompr', 'zutil'
    foreach ($name in $sources) {
        & $gcc -O2 -c (Join-Path $zlibSrc "$name.c") -I $zlibSrc -o (Join-Path $zlibBuild "$name.o")
        if ($LASTEXITCODE -ne 0) { throw "zlib 编译失败: $name" }
    }
    $objects = Get-ChildItem $zlibBuild -Filter '*.o' | ForEach-Object { $_.FullName }
    & $ar rcs $libz $objects
    if ($LASTEXITCODE -ne 0 -or -not (Test-Path $libz)) { throw 'zlib 静态库打包失败' }
} else {
    Write-Host '[3/5] zlib 已存在，跳过'
}

$marker = Join-Path $distDir '.version'
$needBuild = -not (Test-Path (Join-Path $distDir 'bin\ffmpeg.exe')) -or
             -not (Test-Path $marker) -or
             ((Get-Content $marker -Raw -ErrorAction SilentlyContinue).Trim() -ne $FF_BUILD_SIGNATURE)
if ($needBuild) {
    Write-Host "[4/5] 配置并编译 FFmpeg $FF_VERSION（LGPL）"
    $configure = Join-Path $buildRoot 'configure_ffmpeg.sh'
    $ffUnix = Convert-ToUnixPath $ffSrc
    $distUnix = Convert-ToUnixPath $distDir
    $zlibUnix = Convert-ToUnixPath $zlibSrc
    $zlibLibUnix = Convert-ToUnixPath $zlibBuild
    $flags = @(
        "--prefix=$distUnix",
        '--arch=x86_64', '--target-os=mingw32', '--disable-shared', '--enable-static',
        '--disable-doc', '--disable-debug', '--disable-ffplay', '--disable-autodetect',
        '--disable-everything', '--disable-x86asm',
        '--enable-avformat', '--enable-avcodec', '--enable-avutil',
        '--enable-swscale', '--enable-swresample',
        '--enable-zlib', "--extra-cflags='-I$zlibUnix'",
        "--extra-ldflags='-L$zlibLibUnix -static -static-libgcc'",
        '--enable-protocol=file,pipe,http,tcp,https,tls',
        # Windows 自带 SChannel 提供 TLS，不引入 OpenSSL/GnuTLS，也不新增运行时 DLL。
        '--enable-schannel',
        ('--enable-demuxer=' + 'image2,image2pipe,apng,gif,gif_pipe,webp_pipe,mov,matroska,' +
            'ogg,wav,flac,mp3,aac,avi,mpegts,mpegtsraw'),
        ('--enable-parser=' + 'h264,hevc,vp8,vp9,av1,mpeg4video,mjpeg,aac,flac,mpegaudio,' +
            'opus,vorbis,gif'),
        ('--enable-decoder=' + 'png,apng,gif,webp,mjpeg,bmp,tiff,rawvideo,h264,hevc,vp8,vp9,' +
            'av1,mpeg4,mpeg2video,theora,vorbis,opus,flac,mp3,mp3float,aac,ac3,eac3,' +
            'pcm_s16le,pcm_s24le,pcm_s32le,pcm_f32le'),
        '--enable-encoder=png,apng,gif,mjpeg,bmp,pcm_s16le',
        '--enable-muxer=image2,image2pipe,apng,gif,wav,null',
        '--enable-filter=scale,fps,select,format,setpts,aresample,aformat,anull'
    )
    $scriptText = @"
cd '$ffUnix' || exit 2
export PATH='$($mingwBin -replace '\\','/')':"/usr/bin:`$PATH"
./configure $($flags -join ' ') > '$(Convert-ToUnixPath $cfgLog)' 2>&1
exit `$?
"@
    # bash 需要 LF；PowerShell 5 的 Set-Content 会写 CRLF。
    [IO.File]::WriteAllText($configure, ($scriptText -replace "`r`n", "`n"),
        (New-Object Text.UTF8Encoding($false)))

    $env:PATH = "$mingwBin;$gitBin;$env:PATH"
    & $bash $configure
    if ($LASTEXITCODE -ne 0) {
        Show-Tail $cfgLog 120
        throw "FFmpeg configure 失败 ($LASTEXITCODE)"
    }
    $buildLog = Join-Path $logDir 'build_ffmpeg.log'
    & $make -C $ffSrc -j $Jobs *> $buildLog
    if ($LASTEXITCODE -ne 0) {
        Show-Tail $buildLog 120
        throw "FFmpeg 编译失败 ($LASTEXITCODE)"
    }
    & $make -C $ffSrc install *> (Join-Path $logDir 'install_ffmpeg.log')
    if ($LASTEXITCODE -ne 0) { throw "FFmpeg install 失败 ($LASTEXITCODE)" }
} else {
    Write-Host '[4/5] FFmpeg 已构建，跳过'
}

$ffmpegExe = Join-Path $distDir 'bin\ffmpeg.exe'
$ffprobeExe = Join-Path $distDir 'bin\ffprobe.exe'
if (-not (Test-Path $ffmpegExe) -or -not (Test-Path $ffprobeExe)) {
    throw "构建完成但缺少 ffmpeg.exe / ffprobe.exe: $distDir\bin"
}
& $strip --strip-all $ffmpegExe
& $strip --strip-all $ffprobeExe
Set-Content -Path (Join-Path $distDir '.version') -Value $FF_BUILD_SIGNATURE -Encoding ASCII

if (-not $SkipDeploy) {
    Write-Host "[5/5] 部署 -> $destDir"
    New-Item -ItemType Directory -Force -Path $destDir | Out-Null
    Copy-Item -Force $ffmpegExe (Join-Path $destDir 'ffmpeg.exe')
    Copy-Item -Force $ffprobeExe (Join-Path $destDir 'ffprobe.exe')
    foreach ($name in 'COPYING.LGPLv2.1', 'COPYING.LGPLv3', 'LICENSE.md') {
        $license = Join-Path $ffSrc $name
        if (Test-Path $license) { Copy-Item -Force $license (Join-Path $destDir $name) }
    }
    $sourceNote = @"
FFmpeg $FF_VERSION（LGPL-2.1-or-later 构建，未启用 --enable-gpl / --enable-nonfree）
TLS: Windows SChannel（--enable-schannel），仅使用系统 API，不引入 OpenSSL/GnuTLS。

源码: $FF_URL
SHA256: $FF_SHA256
构建脚本: subsystem/lunar_build/runtime-ffmpeg.ps1

本目录中的 ffmpeg.exe / ffprobe.exe 是独立程序，由星月智能通过子进程调用，
不与 selenode_runtime.dll 链接。依据 LGPL-2.1 第 6 条，随包提供许可证文本，
并提供上述固定版本源码的获取方式；上游源码在发布后至少三年内可从上述地址取得。
"@
    [IO.File]::WriteAllText((Join-Path $destDir 'SOURCE.txt'),
        ($sourceNote -replace "`r`n", "`n"), (New-Object Text.UTF8Encoding($false)))
} else {
    Write-Host '[5/5] -SkipDeploy：跳过部署'
}

$size = (Get-Item $ffmpegExe).Length + (Get-Item $ffprobeExe).Length
Write-Host ("完成: ffmpeg {0:N1} MB + ffprobe {1:N1} MB" -f
    ((Get-Item $ffmpegExe).Length / 1MB), ((Get-Item $ffprobeExe).Length / 1MB))
Write-Host ("合计 {0:N1} MB -> {1}" -f ($size / 1MB), $destDir)
