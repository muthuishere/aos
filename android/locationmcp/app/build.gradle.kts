plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "com.deemwar.locationmcp"
    compileSdk = 35

    defaultConfig {
        applicationId = "com.deemwar.locationmcp"
        minSdk = 26
        targetSdk = 35
        versionCode = 5
        versionName = "0.4.0"

        // The stable host's bridge API. A bundle or module that needs a newer one is refused with "APK update needed".
        buildConfigField("int", "HOST_API", "2")
        // What is built into the APK: the updater only ever moves forward from these.
        buildConfigField("int", "BASELINE_UI_CODE", "1")
        buildConfigField("int", "BASELINE_LOGIC_CODE", "1")
    }

    signingConfigs {
        create("release") {
            // Key lives outside the repo; the publish script passes these (see docs/android-location-mcp.md).
            storeFile = file(System.getenv("KS_PATH") ?: "missing.jks")
            storePassword = System.getenv("KS_PASS")
            keyAlias = "deemwar-locationmcp"
            keyPassword = System.getenv("KS_PASS")
        }
    }

    buildFeatures { buildConfig = true }

    buildTypes {
        debug {
            // Debug builds read a local channel (adb reverse) and also pin the test key. Never in a release build.
            buildConfigField("String", "UPDATE_BASE_URL", "\"http://127.0.0.1:18791/locationmcp/\"")
        }
        release {
            buildConfigField("String", "UPDATE_BASE_URL", "\"https://downloads.deemwar.com/locationmcp/\"")
            isMinifyEnabled = false
            signingConfig = signingConfigs.getByName("release")
        }
    }

    // The AOS binary ships as libaos.so and is executed from the native library directory.
    packaging { jniLibs { useLegacyPackaging = true } }

    // F-Droid reproducible-build friendliness: no dependency metadata blob in the APK.
    dependenciesInfo {
        includeInApk = false
        includeInBundle = false
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }
    kotlinOptions { jvmTarget = "17" }
}

dependencies {
    // Only AndroidX core + WebKit + FOSS ZXing QR scanner. No Google Play Services, no Firebase: F-Droid rule.
    implementation("androidx.core:core-ktx:1.13.1")
    implementation("androidx.webkit:webkit:1.11.0")
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")

    testImplementation("junit:junit:4.13.2")
    // org.json is provided by Android at runtime; pull a real copy for JVM tests
    testImplementation("org.json:json:20240303")
}
