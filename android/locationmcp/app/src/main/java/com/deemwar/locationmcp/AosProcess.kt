package com.deemwar.locationmcp

import android.content.Context
import java.io.File
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.security.SecureRandom

/**
 * The existing AOS binary (the same Go program as on macOS and Windows, built for android/arm64) run as a child
 * of this app, serving its own MCP on loopback with a private token. The phone's paired endpoint forwards AOS tool
 * calls to it, so every AOS tool keeps its name and behaviour. It runs as this app's user, not as the adb shell
 * user: screen-control groups need that and are a known gap (docs/android-location-mcp.md).
 */
class AosProcess(private val ctx: Context) {
    private val bin = File(ctx.applicationInfo.nativeLibraryDir, "libaos.so")
    val port: Int = ServerSocket(0, 1, java.net.InetAddress.getByName("127.0.0.1")).use { it.localPort }
    val token: String = ByteArray(24).also { SecureRandom().nextBytes(it) }.joinToString("") { "%02x".format(it) }
    private var proc: Process? = null

    fun available() = bin.exists() && bin.canExecute()

    @Synchronized fun ensure(): Boolean {
        if (!available()) return false
        if (proc?.isAlive == true && ready()) return true
        stop()
        val home = File(ctx.filesDir, "aos").apply { mkdirs() }
        val pb = ProcessBuilder(bin.path, "serve", "mcp", "--addr=127.0.0.1:$port", "--token=$token", "--gui=off", "--quiet")
        pb.environment().apply {
            put("HOME", home.path); put("TMPDIR", ctx.cacheDir.path); put("AOS_NO_SKILL_AUTOINSTALL", "1")
        }
        pb.directory(home)
        pb.redirectErrorStream(true).redirectOutput(File("/dev/null"))
        proc = try { pb.start() } catch (e: Exception) { return false }
        repeat(50) { if (ready()) return true; Thread.sleep(100) }
        return false
    }

    @Synchronized fun stop() { proc?.destroy(); proc = null }

    private fun ready() = try { Socket().use { it.connect(InetSocketAddress("127.0.0.1", port), 200); true } } catch (e: Exception) { false }
}
