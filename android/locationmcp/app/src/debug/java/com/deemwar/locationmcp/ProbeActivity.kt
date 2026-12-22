package com.deemwar.locationmcp

import android.app.Activity
import android.os.Build
import android.os.Bundle
import org.json.JSONObject
import java.io.File

/**
 * Debug-only probe that answers, from INSIDE the app process (the real SELinux domain, not run-as), what this Android
 * version lets an app do with files it wrote itself. Input files are put in files/probe/ by the test script:
 *   elf  = a valid static ELF executable (logichost), dl.so = a valid shared library.
 * Output: files/probe.json.
 */
class ProbeActivity : Activity() {
    override fun onCreate(b: Bundle?) {
        super.onCreate(b)
        val out = JSONObject()
        out.put("sdk", Build.VERSION.SDK_INT).put("release", Build.VERSION.RELEASE).put("targetSdk", applicationInfo.targetSdkVersion)
            .put("model", Build.MODEL).put("abi", Build.SUPPORTED_ABIS.first())
        val dir = File(filesDir, "probe").apply { mkdirs() }
        // the debug APK carries the two inputs as assets; the app writes them into its own home, byte for byte,
        // exactly like a downloaded update would be written
        for (n in listOf("elf", "dl.so")) assets.open(n).use { i -> File(dir, n).outputStream().use { o -> i.copyTo(o) } }
        out.put("inputs_written_by_app", dir.list()?.sorted()?.joinToString(",") ?: "none")
        fun run(name: String, f: () -> String) = try { out.put(name, f()) } catch (e: Throwable) { out.put(name, "FAIL: " + e.javaClass.simpleName + ": " + (e.message ?: "").take(160)) }

        // 1. exec an ELF the APK shipped, from the native library directory (the supported place)
        run("exec_from_nativeLibraryDir") {
            val p = ProcessBuilder(File(applicationInfo.nativeLibraryDir, "libaos.so").path, "version").redirectErrorStream(true).start()
            "OK exit=" + p.waitFor() + " " + p.inputStream.bufferedReader().readText().take(40).trim()
        }
        // 2. exec the same bytes after copying them into the app's writable home
        val elf = File(dir, "elf")
        run("exec_from_filesDir") {
            elf.setExecutable(true, true)
            val p = ProcessBuilder(elf.path, "bench", "/nonexistent").redirectErrorStream(true).start()
            "OK (UNEXPECTED) exit=" + p.waitFor()
        }
        // 3. dlopen a shared library from the app's writable home
        val dl = File(dir, "dl.so")
        run("System.load_from_filesDir_writable") { System.load(dl.path); "OK loaded" }
        // 4. the same file made read-only first (the rule Android 14 added for dex)
        val dl2 = File(dir, "dl2.so")
        run("System.load_from_filesDir_readonly") { dl.copyTo(dl2, true); dl2.setReadOnly(); System.load(dl2.path); "OK loaded" }
        out.put("selinux_context", try { File("/proc/self/attr/current").readText().trim('\u0000', '\n', ' ') } catch (e: Throwable) { "unreadable" })
        File(filesDir, "probe.json").writeText(out.toString(2))
        finish()
    }
}
