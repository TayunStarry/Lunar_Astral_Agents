import java.time.LocalDate
import java.time.LocalDateTime
import java.time.format.DateTimeFormatter

plugins {
    id("com.android.application")
}

// APK 内置的是原生界面实际会用到的本地资源（头像图标 / 壁纸 / 悬浮窗图集），
// 不再同步网页聊天页与人物渲染脚本：安卓端消息界面已改为纯原生实现。
val lunarRoot = rootProject.projectDir.parentFile

// 版本号：build.ps1 通过 -PappVersionName 传入同一次构建的值；
// 单独执行 Gradle 时按当前编译时间生成，不再依赖任何写死的版本文件。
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
        minSdk = 24
        targetSdk = 34
        versionCode = appVersionCode
        versionName = appVersionName
    }

    buildTypes {
        release {
            isMinifyEnabled = false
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
 * - assets/icons                 → /assets/icon/（月华 / 琉璃头像，PNG 负载直接从 .ico 提取）
 * - assets/background/tree-water → 安卓默认壁纸（与桌面端随机图库共用同一棵树）
 * - assets/lunar.atlas_engine/atlas → 悬浮窗人物的动作贴图（只带图集，不带网页渲染引擎脚本）
 * 用户自选壁纸保存在应用私有目录。
 */
val syncWebUI = tasks.register<Sync>("syncWebUI") {
    from(lunarRoot.resolve("assets/icons")) {
        into("web/assets/icon")
    }
    from(lunarRoot.resolve("assets/background/tree-water.webp")) {
        into("web/assets/background")
    }
    from(lunarRoot.resolve("assets/lunar.atlas_engine/atlas")) {
        into("web/assets/lunar.atlas_engine/atlas")
    }
    into(layout.buildDirectory.dir("generated/webuiAssets"))
}

tasks.named("preBuild") {
    dependsOn(syncWebUI)
}
