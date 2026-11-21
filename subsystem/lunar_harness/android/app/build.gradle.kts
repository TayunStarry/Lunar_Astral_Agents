plugins {
    id("com.android.application")
}

// APK 内置的是原生界面实际会用到的本地资源（头像图标 / 壁纸），
// 不再同步网页聊天页与人物渲染引擎：安卓端消息界面已改为纯原生实现。
val lunarRoot = rootProject.projectDir.parentFile

android {
    namespace = "com.lunarharness.mobile"
    compileSdk = 34

    defaultConfig {
        applicationId = "com.lunarharness.mobile"
        minSdk = 24
        targetSdk = 34
        versionCode = 1
        versionName = "1.0.0"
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
 * - assets/lunar.atlas_engine/atlas → 悬浮窗人物的动作贴图（只带图集，不带网页渲染引擎脚本）
 * 壁纸只带工程内置的默认图，用户自选壁纸保存在应用私有目录。
 */
val syncWebUI by tasks.registering(Sync::class) {
    from(lunarRoot.resolve("assets/icons")) {
        into("web/assets/icon")
    }
    from(lunarRoot.resolve("assets/lunar.atlas_engine/atlas")) {
        into("web/assets/lunar.atlas_engine/atlas")
    }
    into(layout.buildDirectory.dir("generated/webuiAssets"))
}

tasks.named("preBuild") {
    dependsOn(syncWebUI)
}
