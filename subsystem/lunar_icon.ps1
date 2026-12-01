# Lunar Icon - 统一图标生成脚本
#
# 把源 ico 编译成可直接作为 Go 应用内置图标的 icon.syso（Windows PE 资源段）。
# 内置变更检测：记录源图标 SHA256、目标架构与产物 SHA256，只有源文件内容、
# 架构或产物本身变化时才重新调用 rsrc；无变更时直接跳过。
#
# 用法:
#   .\lunar_icon.ps1 -SourceIcon ..\subsystem\lunar_harness\assets\icons\icon.ico `
#                    [-OutputPath ..\subsystem\lunar_harness\icon.syso] [-Arch amd64|arm64|386]
#
# 省略 -OutputPath 时输出到当前目录的 icon.syso。

param(
    # 源图标文件（.ico），必填
    [Parameter(Mandatory = $true)]
    [string]$SourceIcon,

    # 生成的 icon.syso 路径；省略时为当前目录下的 icon.syso
    [string]$OutputPath = "",

    # 目标架构，需与 Go 构建的 GOARCH 一致
    [ValidateSet("386", "amd64", "arm64")]
    [string]$Arch = "amd64"
)

$ErrorActionPreference = "Stop"

# 本脚本位于 subsystem 根目录，直接点源同目录的共享构建辅助
. (Join-Path $PSScriptRoot "build_common.ps1")

Invoke-BuildScript -Name "Lunar Icon" -Body {
    $repoRoot = Resolve-RepoRoot -ScriptDir $PSScriptRoot

    if (-not $OutputPath) { $OutputPath = Join-Path (Get-Location).Path "icon.syso" }
    $iconPath = $SourceIcon
    if (-not [System.IO.Path]::IsPathRooted($iconPath)) {
        $iconPath = Join-Path (Get-Location).Path $iconPath
    }

    Write-Banner -Title "Lunar Icon" -Detail "源: $iconPath / 目标: $OutputPath / 架构: $Arch"

    $Go = Resolve-Go -Purpose "生成 icon.syso"
    Update-IconSyso -IconPath $iconPath -SysoPath $OutputPath -Arch $Arch -GoPath $Go `
        -StateDir (Join-Path $repoRoot "local_data\cache\icon-syso") | Out-Null
}
