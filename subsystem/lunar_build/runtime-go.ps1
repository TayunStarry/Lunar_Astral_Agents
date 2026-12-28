# 月枢统一推理运行时 - 编译脚本（独立 Go 模块）
#
# 本目录是独立 Go 模块（module LunarSubsystem/SelenodeRuntime），只允许被
# subsystem/lunar_harness 单向依赖；它自身不依赖仓库内任何其他模块。
#
# 两种模式（全仓库统一约定，见 subsystem\build_common.ps1 顶部说明）：
#   build  模块编译检查：go build ./...（CGO 需要 GCC）。原生库不在这里构建：
#          内核与主库分别由 lunar_build/runtime-kernel.ps1 / runtime-native.ps1 产出并部署到
#          local_data\engine，主程序的 build.ps1 会按需调用它们。
#          纯 AI 服务运行由主程序配置项 system.developer（开发者模式）运行期热开关控制，不再单独产出服务端 exe。
#   test   单元测试：go test ./...（重模型的集成 / 基准用例由 HT_* 环境变量单独开启，
#          默认只跑不装载模型的单元用例）
#
# 用法: .\runtime-go.ps1 [-Mode build|test] [-TargetOS windows|linux|darwin] [-TargetArch amd64|arm64]
#
# -TargetOS / -TargetArch 由仓库根的统一构建传入，这里只为满足调用契约：
# 运行时含 CGO 原生装载代码，只能在宿主平台编译，交叉目标会被明确跳过编译检查。

param(
    [ValidateSet("build", "test")]
    [string]$Mode = "build",

    [ValidateSet("windows", "linux", "darwin")]
    [string]$TargetOS = "windows",

    [ValidateSet("amd64", "arm64")]
    [string]$TargetArch = "amd64"
)

$ErrorActionPreference = "Stop"
$BuildDir = $PSScriptRoot

# 载入共享构建辅助（仓库根定位、Go 工具链定位与统一控制台编码）
$repoRoot = $BuildDir
while ($repoRoot -and -not (Test-Path (Join-Path $repoRoot "subsystem\build_common.ps1"))) {
    $repoRoot = Split-Path -Parent $repoRoot
}
if (-not $repoRoot) { throw "未找到仓库根目录（subsystem\build_common.ps1）" }
. (Join-Path $repoRoot "subsystem\build_common.ps1")
$ProjectDir = Join-Path $repoRoot "subsystem\selenode_runtime"

Invoke-BuildScript -Name "Selenode Runtime" -Body {
    Write-Banner -Title "Selenode Runtime" -Detail "模式: $Mode"
    $Go = Resolve-Go -Purpose "构建月枢统一推理运行时"

    if ($Mode -eq "test") {
        # 运行时含 CGO 原生装载代码：测试必须开启 CGO 才能在宿主平台编译。
        Invoke-GoTests -Go $Go -ProjectDir $ProjectDir -Name "Selenode Runtime" -CGO
        return
    }

    # CGO 原生装载只能在宿主平台编译：交叉目标不做假装成功的编译检查。
    if ($TargetOS -ne "windows" -or $TargetArch -ne "amd64") {
        Write-Warn "统一推理运行时只支持宿主平台（windows/amd64）编译，已跳过 $TargetOS-$TargetArch 的编译检查"
        return
    }

    Write-Stage "模块编译检查"
    Push-Location $ProjectDir
    try {
        $env:CGO_ENABLED = "1"
        $exitCode = Invoke-NativeCommand { & $Go build ./... }
        if ($exitCode -ne 0) { throw "go build 失败 (exit code: $exitCode)" }
    }
    finally {
        Pop-Location
    }

    Write-Ok "月枢统一推理运行时编译通过（原生库请用 runtime-kernel.ps1 / runtime-native.ps1 单独构建）"
}
