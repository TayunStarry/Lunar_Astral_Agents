plugins {
    id("com.android.application") version "8.4.2" apply false
}

// 根项目构建输出统一放到 subsystem/lunar_build/out/android。
layout.buildDirectory.set(rootProject.projectDir.parentFile.resolve("lunar_build/out/android"))
