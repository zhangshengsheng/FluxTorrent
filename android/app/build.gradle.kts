plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

// Set by CI from the release tag; a local build just says 0.0.0.
val ftVersion = (project.findProperty("ftVersion") as String?) ?: "0.0.0"

android {
    namespace = "dev.fluxtorrent.app"
    compileSdk = 34

    defaultConfig {
        applicationId = "dev.fluxtorrent.app"
        minSdk = 26
        targetSdk = 34
        versionCode = 1
        versionName = ftVersion
        // arm64 only: the server binary is built for arm64, and every device
        // since Android 6 that can run this is arm64.
        ndk {
            abiFilters += "arm64-v8a"
        }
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

    kotlinOptions {
        jvmTarget = "17"
    }

    packaging {
        jniLibs {
            // Android refuses to exec a binary inside the app's data directory
            // (W^X), so the server ships as lib*.so and is unpacked into the
            // native library directory, which stays executable.
            useLegacyPackaging = true
            keepDebugSymbols += "**/libfluxtorrent.so"
        }
    }
}
