﻿# YaraFlow - 编译脚本
# 用法: .\build.ps1 [-TargetOS windows|linux|darwin] [-TargetArch amd64|arm64] [-SkipExtension]
#
# 产物输出到仓库根目录（与 lunar_harness / update_applier 同层）：
#   <仓库根>\YaraFlow.exe
# 仓库根通过向上查找 subsystem\build_common.ps1 定位，可从任意目录调用本脚本。

param(
    [ValidateSet("windows", "linux", "darwin")] [string]$TargetOS = "windows",
    [ValidateSet("amd64", "arm64")] [string]$TargetArch = "amd64",
    [Alias('SkipExtensions', 'OnlyCore')] [switch]$SkipExtension
)

$ErrorActionPreference = "Stop"
$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$WebUIDir = Join-Path $ScriptDir "webui"

# 定位仓库根并载入共享构建辅助（Go 工具链定位）
$RepoRoot = $ScriptDir
while ($RepoRoot -and -not (Test-Path (Join-Path $RepoRoot "subsystem\build_common.ps1"))) {
    $RepoRoot = Split-Path -Parent $RepoRoot
}
if (-not $RepoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
. (Join-Path $RepoRoot "subsystem\build_common.ps1")
$GoExe = Resolve-Go -Purpose "YaraFlow 构建"

$BinaryName = if ($TargetOS -eq "windows") { "YaraFlow.exe" } else { "YaraFlow" }
$OutputPath = Join-Path $RepoRoot $BinaryName

function Test-CommandExists {
    param([string]$Command)
    $null -ne (Get-Command $Command -ErrorAction SilentlyContinue)
}

function Invoke-NativeCommand {
    param([scriptblock]$ScriptBlock)
    $originalEAP = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $output = & $ScriptBlock 2>&1
        $exitCode = $LASTEXITCODE
        if ($output) { $output | ForEach-Object { Write-Host $_ } }
        return $exitCode
    } finally {
        $ErrorActionPreference = $originalEAP
    }
}

try {
    Write-Host ""
    Write-Host "=========================================" -ForegroundColor Cyan
    Write-Host "       YaraFlow - 构建系统               " -ForegroundColor Cyan
    Write-Host "=========================================" -ForegroundColor Cyan
    Write-Host ""
    Write-Host "目标平台: $TargetOS / $TargetArch" -ForegroundColor Yellow
    Write-Host ""

    # 阶段 1: 环境检查
    Write-Host "--- 阶段 1: 环境检查 ---" -ForegroundColor Yellow

    $goVersion = & $GoExe version 2>&1
    Write-Host "  OK $goVersion" -ForegroundColor Green
    Write-Host "  Go 路径: $GoExe" -ForegroundColor DarkGray

    if ($TargetOS -eq "windows") {
        if (-not (Test-CommandExists "gcc")) { throw "未找到 GCC 编译器（CGO 需要），请安装 MinGW-w64" }
        $gccVersion = gcc --version 2>&1 | Select-Object -First 1
        Write-Host "  OK $gccVersion" -ForegroundColor Green
    }

    if (-not (Test-CommandExists "node")) { throw "未找到 Node.js，请安装 https://nodejs.org/" }
    $nodeVersion = node --version 2>&1
    Write-Host "  OK Node.js $nodeVersion" -ForegroundColor Green

    if (-not (Test-CommandExists "npm")) { throw "未找到 npm" }
    $npmVersion = npm --version 2>&1
    Write-Host "  OK npm $npmVersion" -ForegroundColor Green

    if ($TargetOS -eq "windows") {
        if (-not (Test-CommandExists "rsrc")) {
            Write-Host "  安装 rsrc 工具..." -ForegroundColor Gray
            & $GoExe install github.com/akavel/rsrc@latest 2>&1 | Out-Host
            if (-not (Test-CommandExists "rsrc")) { throw "rsrc 安装失败" }
        }
        Write-Host "  OK rsrc 已就绪" -ForegroundColor Green
    }

    Write-Host "`n[OK] 环境检查全部通过！`n" -ForegroundColor Green

    # 阶段 2: 前端构建
    Write-Host "--- 阶段 2: 前端构建 ---" -ForegroundColor Yellow

    $distDir = Join-Path $WebUIDir "dist"
    if (Test-Path $distDir) { Remove-Item -Recurse -Force $distDir }

    $exitCode = Invoke-NativeCommand { Set-Location $WebUIDir; npm install --no-audit --no-fund }
    if ($exitCode -ne 0) { throw "npm install 失败" }

    $exitCode = Invoke-NativeCommand { Set-Location $WebUIDir; npx tsc --noEmit }
    if ($exitCode -ne 0) { throw "TypeScript 类型检查失败" }

    $exitCode = Invoke-NativeCommand { Set-Location $WebUIDir; npx vite build }
    if ($exitCode -ne 0) { throw "Vite 构建失败" }

    $indexHtml = Join-Path $distDir "index.html"
    if (-not (Test-Path $indexHtml)) { throw "前端构建产物缺失: $indexHtml" }

    Write-Host "  OK 前端构建完成`n" -ForegroundColor Green

    # 阶段 3: Go 编译
    Write-Host "--- 阶段 3: Go 编译 ---" -ForegroundColor Yellow
    Set-Location $ScriptDir

    # .syso 必须与 main 包同目录才会被链接：主程序入口在 cmd/agent，图标资源也要放这里，
    # 放在模块根目录不参与 ./cmd/agent 的编译。
    $iconSyso = Join-Path $ScriptDir "cmd\agent\icon.syso"
    if ($TargetOS -eq "windows" -and (Test-Path "icon.ico")) {
        & rsrc -ico icon.ico -o $iconSyso
        if ($LASTEXITCODE -ne 0) { throw "rsrc 图标编译失败" }
        Write-Host "  OK cmd\agent\icon.syso 已生成" -ForegroundColor Green
    }

    $exitCode = Invoke-NativeCommand { & $GoExe mod download }
    if ($exitCode -ne 0) { throw "go mod download 失败" }

    $env:CGO_ENABLED = 1
    $env:GOOS = $TargetOS
    $env:GOARCH = $TargetArch

    $exitCode = Invoke-NativeCommand { & $GoExe vet ./... }
    if ($exitCode -ne 0) { throw "go vet 检查失败" }

    $ldflags = "-s -w"
    $buildArgs = @("build", "-tags", "sqlite_fts5", "-ldflags=$ldflags", "-trimpath", "-o", $OutputPath, "./cmd/agent")
    $exitCode = Invoke-NativeCommand { & $GoExe @buildArgs }
    if ($exitCode -ne 0) { throw "go build 失败" }

    if (-not (Test-Path $OutputPath)) { throw "构建产物未找到: $OutputPath" }

    $fileSize = (Get-Item $OutputPath).Length
    $sizeMB = [math]::Round($fileSize / 1MB, 2)

    Write-Host ""
    Write-Host "=========================================" -ForegroundColor Green
    Write-Host "       YaraFlow 构建成功！               " -ForegroundColor Green
    Write-Host "=========================================" -ForegroundColor Green
    Write-Host ""
    Write-Host "  输出: $OutputPath" -ForegroundColor Green
    Write-Host "  大小: ${sizeMB} MB" -ForegroundColor Green
    Write-Host "  平台: $TargetOS / $TargetArch" -ForegroundColor Green
    Write-Host ""

    # 阶段 4: 扩展模块编译
    if (-not $SkipExtension) {
        Write-Host "--- 阶段 4: 扩展模块编译 ---" -ForegroundColor Yellow

        $extDir = Join-Path $ScriptDir "extensions"
        if (-not (Test-Path $extDir)) {
            Write-Host "  未找到扩展模块目录，跳过`n" -ForegroundColor Gray
        } else {
            $extModules = Get-ChildItem -Path $extDir -Directory
            if (-not $extModules) {
                Write-Host "  无扩展模块，跳过`n" -ForegroundColor Gray
            } else {
                $extFailures = @()
                $extSkipped = @()
                foreach ($module in $extModules) {
                    $moduleID = $module.Name
                    $modulePath = $module.FullName
                    Write-Host ""
                    Write-Host "  处理扩展模块: $moduleID" -ForegroundColor Cyan

                    $extBuildScript = Join-Path $modulePath "build.ps1"
                    $extGoFiles = Get-ChildItem -Path $modulePath -Filter "*.go" -File

                    if (-not $extGoFiles) {
                        Write-Host "    跳过: 无 Go 源码文件（纯资源模块，不是编译目标）" -ForegroundColor Gray
                        continue
                    }

                    # 工具链缺失不静默跳过：打印 [跳过] 并计入最终结论。
                    # 带 wails.json 或 frontend/package.json 的模块需要前端工具链，其余只需 Go。
                    # Go 工具链已由 build_common 统一解析（$GoExe），无需再查 PATH。
                    $requiredTools = @()
                    if ((Test-Path (Join-Path $modulePath "wails.json")) -or
                        (Test-Path (Join-Path $modulePath "frontend\package.json"))) {
                        $requiredTools += @("node", "npm")
                    }
                    $missingTools = @()
                    foreach ($tool in $requiredTools) {
                        if (-not (Test-CommandExists $tool)) { $missingTools += $tool }
                    }
                    if ($missingTools.Count -gt 0) {
                        Write-Host "    [跳过] ${moduleID}：缺少 $($missingTools -join ', ')" -ForegroundColor Yellow
                        $extSkipped += $moduleID
                        continue
                    }

                    try {
                        if (Test-Path $extBuildScript) {
                            Write-Host "    运行扩展模块编译脚本..." -ForegroundColor Gray
                            $exitCode = Invoke-NativeCommand {
                                Set-Location $modulePath
                                & .\build.ps1 -TargetOS $TargetOS -TargetArch $TargetArch
                            }
                            if ($exitCode -ne 0) { throw "扩展模块编译脚本返回错误（退出码 $exitCode）" }

                            # 产物由模块自己的 build.ps1 生成，这里按 manifest entry 复核并报告大小。
                            $binaryName = "${moduleID}.exe"
                            $manifestPath = Join-Path $modulePath "manifest.json"
                            if (Test-Path $manifestPath) {
                                try {
                                    $manifest = Get-Content $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
                                    if ($manifest.entry) { $binaryName = [string]$manifest.entry }
                                } catch {
                                    Write-Host "    解析 manifest 失败，回落到目录名: $_" -ForegroundColor Yellow
                                }
                            }
                            if ($TargetOS -ne "windows" -and $binaryName.EndsWith(".exe")) {
                                $binaryName = $binaryName.Substring(0, $binaryName.Length - 4)
                            }
                            $outputPath = Join-Path $modulePath $binaryName
                            if (Test-Path $outputPath) {
                                $sizeMB = [math]::Round((Get-Item $outputPath).Length / 1MB, 2)
                                Write-Host "    OK $binaryName（${sizeMB} MB）" -ForegroundColor Green
                            }
                        } else {
                            Write-Host "    无编译脚本，执行内联编译..." -ForegroundColor Gray

                            # 扩展模块有独立 go.mod；仓库根目录存在 go.work 时必须关闭 workspace，
                            # 否则 go build 会因「当前模块不在 workspace 内」而失败。
                            # Wails 依赖 CGO，不能用 0。
                            $env:CGO_ENABLED = 1
                            $env:GOOS = $TargetOS
                            $env:GOARCH = $TargetArch
                            $env:GOWORK = "off"

                            $exitCode = Invoke-NativeCommand { Set-Location $modulePath; & $GoExe mod download }
                            if ($exitCode -ne 0) { throw "go mod download 失败" }

                            # 产物名按 manifest entry 命名，避免与旧的 ${moduleID}.exe 并存两个 exe。
                            $binaryName = ""
                            $manifestPath = Join-Path $modulePath "manifest.json"
                            if (Test-Path $manifestPath) {
                                try {
                                    $manifest = Get-Content $manifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
                                    if ($manifest.entry) { $binaryName = [string]$manifest.entry }
                                } catch {
                                    Write-Host "    解析 manifest 失败，回落到目录名: $_" -ForegroundColor Yellow
                                }
                            }
                            if ([string]::IsNullOrWhiteSpace($binaryName)) {
                                $binaryName = "${moduleID}.exe"
                            }
                            if ($TargetOS -ne "windows" -and $binaryName.EndsWith(".exe")) {
                                $binaryName = $binaryName.Substring(0, $binaryName.Length - 4)
                            }
                            $outputPath = Join-Path $modulePath $binaryName

                            $legacyName = "${moduleID}.exe"
                            if ($TargetOS -ne "windows") { $legacyName = $moduleID }
                            if ($legacyName -ne $binaryName -and (Test-Path (Join-Path $modulePath $legacyName))) {
                                Write-Host "    发现旧产物 $legacyName（manifest entry 已改为 $binaryName），建议手动删除" -ForegroundColor Yellow
                            }

                            $ldflags = "-s -w"
                            $buildArgs = @("build", "-ldflags=$ldflags", "-trimpath", "-o", $outputPath, ".")
                            $exitCode = Invoke-NativeCommand { & $GoExe @buildArgs }
                            if ($exitCode -ne 0) { throw "go build 失败（退出码 $exitCode）" }

                            if (-not (Test-Path $outputPath)) { throw "构建产物未找到: $outputPath" }

                            $fileSize = (Get-Item $outputPath).Length
                            $sizeMB = [math]::Round($fileSize / 1MB, 2)
                            Write-Host "    OK ${sizeMB} MB" -ForegroundColor Green
                        }
                    } catch {
                        Write-Host "    [ERROR] $moduleID 编译失败: $_" -ForegroundColor Red
                        $extFailures += $moduleID
                    }
                }

                $env:GOWORK = ""
                Write-Host ""
                if ($extSkipped.Count -gt 0) {
                    # 跳过不等于成功：主程序产物保留，但退出码必须非零。
                    throw ("扩展模块未全部构建，因缺少工具链被跳过: " + ($extSkipped -join ", "))
                }
                if ($extFailures.Count -gt 0) {
                    # 之前这里只打红字不中断，整个构建仍以退出码 0 结束，看起来像成功。
                    throw ("扩展模块编译失败: " + ($extFailures -join ", "))
                }
                Write-Host "  [OK] 扩展模块编译完成`n" -ForegroundColor Green
            }
        }
    } else {
        Write-Host "--- 阶段 4: 扩展模块编译 (按 -SkipExtension 跳过) ---" -ForegroundColor Gray
        $extDir = Join-Path $ScriptDir "extensions"
        if (Test-Path $extDir) {
            $skippedModules = @()
            Get-ChildItem -Path $extDir -Directory | ForEach-Object { $skippedModules += $_.Name }
            if ($skippedModules.Count -gt 0) {
                Write-Host ("  已跳过: " + ($skippedModules -join ", ")) -ForegroundColor Gray
            } else {
                Write-Host "  无扩展模块" -ForegroundColor Gray
            }
        }
        Write-Host ""
    }
}
catch {
    Write-Host "`n[ERROR] YaraFlow 构建失败: $_" -ForegroundColor Red
    exit 1
}
