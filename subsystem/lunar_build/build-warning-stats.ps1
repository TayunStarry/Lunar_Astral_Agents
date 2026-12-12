#requires -Version 5.1
<#
.SYNOPSIS
    汇总 kernel/next 构建日志中的编译器警告。
.DESCRIPTION
    同一诊断会随 CUDA 模板实例化重复出现。本脚本按“来源分类 + 警告编号 +
    源文件 + 消息”统计独立键，同时保留原始行数；只读日志，不修改源码。
.PARAMETER LogPath
    一个或多个日志。默认读取 out/logs/build_kernel.log 与 build_next.log。
#>
[CmdletBinding()]
param(
    [string[]]$LogPath
)

$ErrorActionPreference = 'Stop'
$buildDir = $PSScriptRoot
# Ninja/CMake redirects use the console code page on Windows; keep Chinese diagnostic text readable.
try { [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false) } catch { }
if (-not $LogPath -or $LogPath.Count -eq 0) {
    $LogPath = @(
        (Join-Path $buildDir 'out\logs\build_kernel.log'),
        (Join-Path $buildDir 'out\logs\build_next.log')
    )
}

function Get-WarningOrigin {
    param([string]$Line)
    $normalized = $Line.Replace('/', '\')
    if ($normalized -match '\\AppData\\Local\\Temp\\tmpxft_') { return 'CUDA-generated' }
    if ($normalized -match '\\Program Files\\NVIDIA GPU Computing Toolkit\\CUDA\\') { return 'CUDA-toolchain' }
    if ($normalized -match '\\Microsoft Visual Studio\\|\\Windows Kits\\') { return 'MSVC-Windows-SDK' }
    if ($normalized -match '\\subsystem\\selenode_runtime\\cpp\\(jinja|httplib|webp|libwebp)\\') { return 'third-party' }
    if ($normalized -match '\\subsystem\\selenode_runtime\\cpp\\kernel\\src\\ggml\\') { return 'third-party-ggml' }
    if ($normalized -match '\\subsystem\\selenode_runtime\\cpp\\image\\support\\httplib') { return 'third-party' }
    if ($normalized -match '\\subsystem\\selenode_runtime\\cpp\\') { return 'project' }
    return 'external-or-unknown'
}

$records = New-Object 'System.Collections.Generic.List[object]'
foreach ($log in $LogPath) {
    if (-not (Test-Path -LiteralPath $log -PathType Leaf)) {
        Write-Warning "日志不存在: $log"
        continue
    }
    $counts = @{}
    $fullPath = (Resolve-Path -LiteralPath $log).Path
    $stream = [IO.FileStream]::new($fullPath, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::ReadWrite)
    $reader = [IO.StreamReader]::new($stream, [Text.Encoding]::UTF8, $true)
    try {
        while (($line = $reader.ReadLine()) -ne $null) {
        if ($line -notmatch 'warning') { continue }
        $code = $null
        if ($line -match 'warning\s+(C\d+|D\d+)') { $code = $matches[1] }
        elseif ($line -match 'warning\s+#(\d+-D)') { $code = 'NVCC#' + $matches[1] }
        if (-not $code) { continue }

        $source = ''
        if ($line -match '^(.+?)\(\d+\)\s*:\s+warning') { $source = $matches[1] }
        elseif ($line -match '^([^:]+):\s+warning') { $source = $matches[1] }
        $message = $line
        if ($line -match 'warning\s+(?:C\d+|D\d+|#\d+-D)\s*:\s*(.*)$') { $message = $matches[1] }
        $origin = Get-WarningOrigin $line
        $key = "$origin|$code|$source|$message"
            if (-not $counts.ContainsKey($key)) { $counts[$key] = 0 }
            $counts[$key]++
        }
    }
    finally {
        $reader.Dispose()
        $stream.Dispose()
    }

    Write-Host ""
    Write-Host "=== $([IO.Path]::GetFileName($log)) ==="
    $summary = @{}
    foreach ($key in $counts.Keys) {
        $parts = $key.Split('|')
        $origin = $parts[0]
        $code = $parts[1]
        $summaryKey = "$origin $code"
        if (-not $summary.ContainsKey($summaryKey)) { $summary[$summaryKey] = [pscustomobject]@{ Lines = 0; Unique = 0 } }
        $summary[$summaryKey].Lines += $counts[$key]
        $summary[$summaryKey].Unique++
        $records.Add([pscustomobject]@{
            Log = [IO.Path]::GetFileName($log)
            Origin = $origin
            Code = $code
            Source = $parts[2]
            Message = $parts[3]
            Lines = $counts[$key]
        })
    }
    $summary.GetEnumerator() | Sort-Object Name | ForEach-Object {
        [pscustomobject]@{ Category = $_.Key; Lines = $_.Value.Lines; Unique = $_.Value.Unique }
    } | Format-Table -AutoSize | Out-String -Width 200 | Write-Host
}

if ($records.Count -gt 0) {
    $csv = Join-Path $buildDir 'out\logs\warning-summary.csv'
    $records | Sort-Object Log,Origin,Code,Source | Export-Csv -LiteralPath $csv -NoTypeInformation -Encoding UTF8
    Write-Host "独立诊断明细: $csv（$($records.Count) 条）"
}
