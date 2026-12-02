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
        versionCode = 2
        versionName = "0.2.0"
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

    buildTypes {
        release {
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
    // Only AndroidX core (LocationManagerCompat). No Google Play Services, no Firebase: F-Droid rule.
    implementation("androidx.core:core-ktx:1.13.1")

    testImplementation("junit:junit:4.13.2")
    // org.json is provided by Android at runtime; pull a real copy for JVM tests
    testImplementation("org.json:json:20240303")
}
