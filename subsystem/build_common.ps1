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
# 背景：Go 工具链定位逻辑此前被复制在 agent_search / ltp3_keygen / ltp9_keygen 三个脚本里，
# 且那份实现存在缺陷（安装多个 Go SDK 时会返回数组，见 Find-Go 注释）。这里收敛为唯一实现。

# 将控制台输出编码统一为 UTF-8：Go/npm 等原生程序经管道输出 UTF-8 字节时，
# PowerShell 默认按系统 OEM 代码页（中文系统为 GBK）解码，会把
# "✓ 端点自述文档已生成" 之类输出显示成 "鉁?绔偣..." 乱码。
try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch { }

<#
.SYNOPSIS
    定位 Go 工具链可执行文件。
.DESCRIPTION
    查找顺序：PATH -> 常见安装目录 -> go SDK 布局 %USERPROFILE%\sdk\go<版本>（版本号大者优先）。
    始终返回【单个】路径字符串；找不到返回 $null。

    注意：不要用管道 + ForEach-Object 直接输出候选路径。安装多个 Go SDK（例如同时有
    sdk\go1.25.0 与 sdk\go1.26.2）时，那会把多条路径一起输出成数组，调用方 & $Go 时
    PowerShell 会把整个数组拼成一个非法命令名，报 CommandNotFoundException。
    这里显式只挑一个，并按版本号取最新。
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
    统一推理原生库（holistic_thinking_*.dll、ggml-*.dll）动态链接 MSVCP140 /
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
    取 Go 工具链并校验存在，返回可执行文件路径；找不到则抛出可读错误。
#>
function Resolve-Go {
    param([string]$Purpose = "构建")

    $go = Find-Go
    if (-not $go) {
        throw "未找到 Go 工具链（$Purpose）：已查找 PATH、常见安装目录与 %USERPROFILE%\sdk\go*，请安装 Go 或将其加入 PATH。"
    }
    return $go
}
