#requires -Version 5.1
<#
.SYNOPSIS
    按「Gitee → GitCode → GitHub」顺序推送分支，GitHub 失败不影响退出码。

.DESCRIPTION
    Git 的多个 pushurl 只要有一个远程失败就会中断后续推送，
    所以这里逐个远程显式推送，保证国内仓库先落地：

      Gitee   必须成功，失败立即中止（退出码 1）
      GitCode 失败不阻断后续，最终退出码 2
      GitHub  失败只告警（多为网络问题），不影响退出码

.PARAMETER Branch
    要推送的分支，默认取当前分支。

.PARAMETER DryRun
    空跑校验，不真正写入远程。

.EXAMPLE
    .\scripts\push-sync.ps1

.EXAMPLE
    .\scripts\push-sync.ps1 -Branch main -DryRun
#>
param(
    [string]$Branch = "",
    [switch]$DryRun
)

$ErrorActionPreference = "Continue"
$env:GIT_TERMINAL_PROMPT = "0"

if ([string]::IsNullOrWhiteSpace($Branch)) {
    $Branch = (& git rev-parse --abbrev-ref HEAD 2>$null)
    if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace($Branch)) {
        Write-Host "无法确定当前分支，请用 -Branch 指定" -ForegroundColor Red
        exit 1
    }
    $Branch = $Branch.Trim()
}

$pushArgs = @()
if ($DryRun) { $pushArgs += "--dry-run" }

function Invoke-RemotePush {
    param([string]$Remote)

    $suffix = if ($DryRun) { "（空跑）" } else { "" }
    Write-Host "==> $Remote$suffix 推送 $Branch" -ForegroundColor Cyan
    & git push @pushArgs $Remote $Branch 2>&1 | ForEach-Object { Write-Host "    $_" }
    return $LASTEXITCODE
}

# Gitee 为国内主仓库，失败就没有继续的意义
$giteeCode = Invoke-RemotePush -Remote "gitee"
if ($giteeCode -ne 0) {
    Write-Host "Gitee 推送失败，已中止（GitCode / GitHub 未推送）" -ForegroundColor Red
    exit 1
}

$failed = @()
foreach ($remote in @("gitcode", "github")) {
    if ((Invoke-RemotePush -Remote $remote) -ne 0) { $failed += $remote }
}

if ($failed -contains "gitcode") {
    Write-Host "GitCode 同步失败，请检查网络后重试：git push gitcode $Branch" -ForegroundColor Yellow
}
if ($failed -contains "github") {
    Write-Host "GitHub 同步失败（多为网络问题，已忽略）：git push github $Branch" -ForegroundColor Yellow
}

$synced = @("Gitee")
foreach ($name in @("GitCode", "GitHub")) {
    if ($failed -notcontains ($name.ToLower())) { $synced += $name }
}

if ($failed.Count -eq 0) {
    Write-Host ("完成：已同步 " + ($synced -join " / ")) -ForegroundColor Green
} else {
    $missing = ($failed | ForEach-Object { $_.ToUpper() }) -join "、"
    Write-Host ("完成：已同步 " + ($synced -join " / ") + "，未同步 " + $missing) -ForegroundColor Yellow
}

if ($failed -contains "gitcode") {
    exit 2
}
exit 0
