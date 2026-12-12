import java.time.LocalDate
import java.time.LocalDateTime
import java.time.format.DateTimeFormatter
import org.gradle.testing.jacoco.tasks.JacocoReport

plugins {
    id("com.android.application")
    jacoco
}

// 单元测试覆盖率：build.ps1 -Mode test 会执行 jacocoTestReport。
// 无测试用例时不会产生 .exec 执行数据，报告任务自动跳过。
jacoco {
    toolVersion = "0.8.13"
}

// APK 内置的是原生界面实际会用到的本地资源（头像图标 / 壁纸 / 悬浮窗图集）。
// 这些资源由 Harness 与安卓共用，统一维护在 subsystem/assets_embed/assets，
// 本工程只读引用，避免同一份资源在两处各存一份而失同步。
val assetsRoot = rootProject.projectDir.parentFile.resolve("assets_embed/assets")
require(assetsRoot.isDirectory) {
    "未找到统一内嵌资源目录: $assetsRoot（subsystem/lunar_android 需与 subsystem/assets_embed 同仓库）"
}

// app 构建输出与测试报告统一放到 subsystem/lunar_build/out/android-app。
layout.buildDirectory.set(rootProject.projectDir.parentFile.resolve("lunar_build/out/android-app"))

// 版本号：build.ps1 通过 -PappVersionName 传入同一次构建的值；
// 单独执行 Gradle 时按当前编译时间生成。
val appVersionName = (findProperty("appVersionName") as String?)
    ?.trim()
    ?.takeIf { it.isNotEmpty() }
    ?: LocalDateTime.now().format(DateTimeFormatter.ofPattern("yy.MMdd.HHmm"))

// versionCode = yy*10_000_000 + 当年第几天*10_000 + hhmm，保证分钟级版本号单调递增。
fun androidVersionCode(name: String): Int {
    val parts = name.trim().removePrefix("v").split(".")
    require(parts.size == 3 && parts[0].length == 2 && parts[1].length == 4 && parts[2].length == 4) {
        "版本号必须为 YY.MMDD.HHmm：$name"
    }
    val yy = parts[0].toInt()
    val mmdd = parts[1].toInt()
    val hhmm = parts[2].toInt()
    val dayOfYear = LocalDate.of(2000 + yy, mmdd / 100, mmdd % 100).dayOfYear
    return yy * 10_000_000 + dayOfYear * 10_000 + hhmm
}

val appVersionCode = androidVersionCode(appVersionName)

android {
    namespace = "com.lunarharness.mobile"
    compileSdk = 34

    defaultConfig {
        applicationId = "com.lunarharness.mobile"
        // Android 9（API 28）起步：动图解码、缓存与悬浮窗都建立在 28+ 的系统能力上
        minSdk = 28
        targetSdk = 34
        versionCode = appVersionCode
        versionName = appVersionName
    }

    buildTypes {
        release {
            isMinifyEnabled = false
        }
        debug {
            // 单元测试覆盖率采集（JaCoCo）；只影响测试执行，不改变 APK 运行行为
            enableUnitTestCoverage = true
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    sourceSets["main"].assets.srcDir(layout.buildDirectory.dir("generated/webuiAssets"))
}

dependencies {
    // 仅接入二维码解码核心，不引入 Android 端的相机/UI 组件
    implementation("com.google.zxing:core:3.5.3")
}

/**
 * 同步本地资源：
 * - webapp/                                  → web/app/（安卓自己的 Web 前端，随 APK 分发）
 * - frontend/core、styles 与第三方依赖       → web/assets/（与桌面端共用同一份消息渲染）
 * - icons/                                   → web/assets/icon/（月华 / 琉璃头像）
 * - frontend/background/tree-water.webp      → 安卓默认壁纸
 * - frontend/lunar.atlas_engine/atlas        → 悬浮窗人物的动作贴图
 * 用户自选壁纸保存在应用私有目录。
 */
val syncWebUI = tasks.register<Sync>("syncWebUI") {
    from(rootProject.projectDir.resolve("webapp")) {
        into("web/app")
    }
    from(assetsRoot.resolve("frontend/core")) {
        into("web/assets/core")
    }
    from(assetsRoot.resolve("frontend/styles")) {
        into("web/assets/styles")
    }
    from(assetsRoot.resolve("frontend/fontAwesome")) {
        into("web/assets/fontAwesome")
    }
    from(assetsRoot.resolve("frontend/highlight")) {
        into("web/assets/highlight")
    }
    from(assetsRoot.resolve("frontend/multimedia_preview")) {
        into("web/assets/multimedia_preview")
    }
    from(assetsRoot.resolve("frontend/music_player")) {
        into("web/assets/music_player")
    }
    from(assetsRoot.resolve("frontend/marked.min.js")) {
        into("web/assets")
    }
    from(assetsRoot.resolve("icons")) {
        into("web/assets/icon")
    }
    from(assetsRoot.resolve("frontend/background/tree-water.webp")) {
        into("web/assets/background")
    }
    from(assetsRoot.resolve("frontend/lunar.atlas_engine/atlas")) {
        into("web/assets/lunar.atlas_engine/atlas")
    }
    into(layout.buildDirectory.dir("generated/webuiAssets"))
}

tasks.named("preBuild") {
    dependsOn(syncWebUI)
}

// 单元测试覆盖率报告：读取 testDebugUnitTest 的执行数据，输出 XML/HTML。
tasks.register<JacocoReport>("jacocoTestReport") {
    group = "verification"
    description = "生成 JVM 单元测试覆盖率报告"
    dependsOn("testDebugUnitTest")

    val execData = fileTree(layout.buildDirectory) {
        include("outputs/unit_test_code_coverage/debugUnitTest/testDebugUnitTest.exec")
    }
    executionData.setFrom(execData)
    classDirectories.setFrom(
        fileTree(layout.buildDirectory) {
            include("intermediates/javac/debug/**/classes/**")
            exclude("**/R.class", "**/R$*.class", "**/BuildConfig.*", "**/Manifest*.*")
        }
    )
    sourceDirectories.setFrom(files("src/main/java"))
    reports {
        xml.required.set(true)
        html.required.set(true)
        csv.required.set(false)
    }
    // 没有测试用例时 Gradle 不生成 .exec，直接跳过而不是让构建失败
    onlyIf { execData.files.any { it.exists() } }
}
