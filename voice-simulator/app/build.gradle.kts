import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    id("com.android.application") version "8.13.0"
    id("org.jetbrains.kotlin.android") version "2.2.21"
}

android {
    namespace = "io.github.servertooling.voicesimulator"
    compileSdk = 36

    defaultConfig {
        applicationId = "io.github.servertooling.voicesimulator"
        minSdk = 26
        targetSdk = 36
        // CI sets the version of a release, such as 2027.01.12. The last number only ever goes up,
        // which Android needs to install over an older one.
        val version = System.getenv("VERSION") ?: "0.0.1"
        versionCode = version.substringAfterLast('.').toInt()
        versionName = version
    }

    // Releases are signed with a private key that only CI has. Other builds use this computer's debug
    // key, so they don't install over a release and don't look for updates.
    val keystore = System.getenv("ANDROID_KEYSTORE_FILE")
    signingConfigs {
        if (keystore != null) {
            create("release") {
                storeFile = file(keystore)
                storePassword = System.getenv("ANDROID_KEYSTORE_PASSWORD")
                keyAlias = "release"
                keyPassword = storePassword
            }
        }
    }

    buildFeatures { buildConfig = true }

    buildTypes {
        release { signingConfig = signingConfigs.getByName(if (keystore != null) "release" else "debug") }
        all { buildConfigField("boolean", "UPDATES", "${keystore != null}") }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    testOptions { unitTests.isIncludeAndroidResources = true }
}

kotlin {
    compilerOptions { jvmTarget.set(JvmTarget.JVM_17) }
}

dependencies {
    implementation(project(":engine"))
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.robolectric:robolectric:4.16")
}
