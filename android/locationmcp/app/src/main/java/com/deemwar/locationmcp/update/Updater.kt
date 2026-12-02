package com.deemwar.locationmcp.update

import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayInputStream
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.security.MessageDigest
import java.util.zip.ZipInputStream

/** Fetches a file relative to the update channel. Throws IOException when the network or server fails. */
fun interface Fetcher { fun get(name: String, maxBytes: Long): ByteArray }

/** Decides whether a freshly installed artifact is healthy enough to keep. Runs BEFORE the swap is committed. */
interface Health {
    fun logicOk(wasm: File, expectCode: Int): Boolean
    fun uiOk(dir: File): Boolean
}

enum class Status { UP_TO_DATE, AVAILABLE, APK_UPDATE_NEEDED, REJECTED, OFFLINE }
data class CheckResult(val status: Status, val offers: List<Artifact>, val reason: String, val sequence: Long, val notes: String = "")
data class ApplyResult(val applied: List<Artifact>, val rolledBack: List<Artifact>, val failed: List<String>)

/**
 * Signed, hash-checked, atomically activated, roll-back-able updates for two kinds of artifact: the React UI bundle
 * and the WebAssembly logic module. Nothing here executes downloaded code: a module is data for the stable host.
 *
 * Layout under root:  state.json  ui/<code>/...  logic/<code>/logic.wasm  staging/
 * Code 0 means "the copy built into the APK" (the baseline), which is always there as the last fallback.
 */
class Updater(
    private val root: File,
    private val fetcher: Fetcher,
    private val verifier: Verifier,
    private val hostApi: Int,
    private val baseline: Map<String, Int>,
    private val health: Health,
    private val clock: () -> Long = System::currentTimeMillis,
) {
    private val lock = Any()
    init { root.mkdirs(); recoverPending() }

    // ---------- state ----------
    private fun stateFile() = File(root, "state.json")
    private fun load(): JSONObject = try { JSONObject(stateFile().readText()) } catch (e: Exception) { JSONObject() }

    /** Write-then-rename: a crash leaves either the old state or the new one, never half of one. */
    private fun save(s: JSONObject) {
        val tmp = File(root, "state.json.tmp")
        FileOutputStream(tmp).use { it.write(s.toString().toByteArray()); it.fd.sync() }
        if (!tmp.renameTo(stateFile())) throw IOException("cannot activate state")
    }

    private fun kindState(s: JSONObject, kind: String): JSONObject = s.optJSONObject(kind) ?: JSONObject().also { s.put(kind, it) }

    fun currentCode(kind: String): Int = synchronized(lock) { load().optJSONObject(kind)?.optInt("current", 0) ?: 0 }.let { if (it == 0) baseline.getValue(kind) else it }
    fun previousCode(kind: String): Int = synchronized(lock) { load().optJSONObject(kind)?.optInt("previous", 0) ?: 0 }
    fun sequence(): Long = synchronized(lock) { load().optLong("sequence", 0) }
    fun isBad(kind: String, code: Int): Boolean = synchronized(lock) { load().optJSONObject(kind)?.optJSONArray("bad")?.let { a -> (0 until a.length()).any { a.getInt(it) == code } } ?: false }

    /** The directory or file to use now, or null when the baseline inside the APK is the active one. */
    fun activeUiDir(): File? = synchronized(lock) { val c = load().optJSONObject("ui")?.optInt("current", 0) ?: 0; if (c == 0) null else File(root, "ui/$c").takeIf { File(it, "index.html").exists() } }
    fun activeLogicWasm(): File? = synchronized(lock) { val c = load().optJSONObject("logic")?.optInt("current", 0) ?: 0; if (c == 0) null else File(root, "logic/$c/logic.wasm").takeIf { it.exists() } }

    fun summary(): JSONObject = synchronized(lock) {
        val s = load()
        JSONObject().put("sequence", s.optLong("sequence", 0)).put("ui_code", currentCode("ui")).put("logic_code", currentCode("logic"))
            .put("last_check_ms", s.optLong("last_check_ms", 0)).put("last_error", s.optString("last_error", "").ifEmpty { JSONObject.NULL })
            .put("last_result", s.optString("last_result", "").ifEmpty { JSONObject.NULL })
    }

    private fun note(result: String?, error: String?) = synchronized(lock) {
        val s = load(); s.put("last_check_ms", clock())
        if (result != null) s.put("last_result", result)
        s.put("last_error", error ?: ""); save(s)
    }

    // ---------- check ----------
    fun check(): CheckResult {
        val mBytes: ByteArray; val sig: String
        try {
            mBytes = fetcher.get("manifest.json", 256 * 1024)
            sig = String(fetcher.get("manifest.json.sig", 4096)).trim()
        } catch (e: IOException) {
            note(null, "offline or unreachable"); return CheckResult(Status.OFFLINE, emptyList(), "could not reach the update channel", sequence())
        }
        // 1. the signature, before anything in the file is believed
        if (!verifier.verify(mBytes, sig)) { note(null, "signature rejected"); return CheckResult(Status.REJECTED, emptyList(), "signature does not match a pinned key", sequence()) }
        val m = try { ManifestParser.parse(mBytes) } catch (e: Rejected) { note(null, e.message); return CheckResult(Status.REJECTED, emptyList(), e.message ?: "bad manifest", sequence()) }
        // 2. never go back in time: an old, validly signed manifest replayed by a server or a network attacker is refused
        synchronized(lock) {
            val s = load()
            if (m.sequence < s.optLong("sequence", 0)) {
                val msg = "older than the newest seen (sequence ${m.sequence} < ${s.optLong("sequence", 0)})"
                note(null, msg); return CheckResult(Status.REJECTED, emptyList(), msg, s.optLong("sequence", 0))
            }
            s.put("sequence", m.sequence); save(s)
        }
        // 3. what is newer, not known-bad, and runnable by this host
        var needsApk = false
        val offers = ArrayList<Artifact>()
        for (a in m.artifacts) {
            if (a.minHostApi > hostApi || m.minHostApi > hostApi) { needsApk = true; continue }
            if (a.code <= currentCode(a.kind) || isBad(a.kind, a.code)) continue
            offers.add(a)
        }
        val res = when {
            offers.isNotEmpty() -> CheckResult(Status.AVAILABLE, offers, "${offers.size} update(s)", m.sequence, m.notes)
            needsApk -> CheckResult(Status.APK_UPDATE_NEEDED, emptyList(), "this release needs a newer app (APK) update", m.sequence, m.notes)
            else -> CheckResult(Status.UP_TO_DATE, emptyList(), "up to date", m.sequence, m.notes)
        }
        note(res.status.name.lowercase(), null)
        return res
    }

    // ---------- apply ----------
    fun apply(offers: List<Artifact>): ApplyResult {
        val applied = ArrayList<Artifact>(); val rolled = ArrayList<Artifact>(); val failed = ArrayList<String>()
        for (a in offers) {
            try {
                // never trust what check() returned across a restart: re-validate here
                if (a.code <= currentCode(a.kind)) { failed.add("${a.kind} ${a.code} is not newer"); continue }
                val bytes = fetcher.get(a.file, a.size + 1)
                if (bytes.size.toLong() != a.size) throw Rejected("size mismatch")
                if (sha256(bytes) != a.sha256) throw Rejected("hash mismatch: download rejected")
                val staged = stage(a, bytes)
                if (activate(a, staged)) applied.add(a) else rolled.add(a)
            } catch (e: Rejected) { failed.add("${a.kind} ${a.code}: ${e.message}") }
            catch (e: IOException) { failed.add("${a.kind} ${a.code}: download failed") }
        }
        note(if (failed.isEmpty()) "applied ${applied.size}, rolled back ${rolled.size}" else "failed: " + failed.joinToString("; "), failed.firstOrNull())
        return ApplyResult(applied, rolled, failed)
    }

    private fun sha256(b: ByteArray) = MessageDigest.getInstance("SHA-256").digest(b).joinToString("") { "%02x".format(it) }

    private fun stage(a: Artifact, bytes: ByteArray): File {
        val staging = File(root, "staging").apply { mkdirs() }
        return if (a.kind == "logic") {
            if (bytes.size < 8 || bytes[0] != 0.toByte() || bytes[1] != 'a'.code.toByte() || bytes[2] != 's'.code.toByte() || bytes[3] != 'm'.code.toByte()) throw Rejected("not a WebAssembly module")
            val f = File(staging, "logic-${a.code}.wasm"); f.writeBytes(bytes); f
        } else {
            val dir = File(staging, "ui-${a.code}"); dir.deleteRecursively(); dir.mkdirs()
            unzipSafely(bytes, dir)
            if (!File(dir, "index.html").isFile) throw Rejected("bundle has no index.html")
            val meta = try { JSONObject(File(dir, "bundle.json").readText()) } catch (e: Exception) { throw Rejected("bundle has no bundle.json") }
            if (meta.optInt("code") != a.code) throw Rejected("bundle code does not match the manifest")
            if (meta.optInt("min_bridge_api", 1) > hostApi) throw Rejected("bundle needs a newer bridge API")
            dir
        }
    }

    /** Zip-slip safe: only plain files, no absolute paths, no .., capped count and size. */
    private fun unzipSafely(bytes: ByteArray, dest: File) {
        var total = 0L; var n = 0
        ZipInputStream(ByteArrayInputStream(bytes)).use { z ->
            while (true) {
                val e = z.nextEntry ?: break
                if (e.isDirectory) continue
                if (++n > 500) throw Rejected("bundle has too many files")
                val name = e.name
                if (name.startsWith("/") || name.contains("..") || name.contains("\\") || name.contains(":")) throw Rejected("unsafe path in bundle")
                val out = File(dest, name).canonicalFile
                if (!out.path.startsWith(dest.canonicalPath + File.separator)) throw Rejected("unsafe path in bundle")
                out.parentFile?.mkdirs()
                FileOutputStream(out).use { o ->
                    val buf = ByteArray(16 * 1024)
                    while (true) { val r = z.read(buf); if (r < 0) break; total += r; if (total > ManifestParser.MAX_UI_BYTES) throw Rejected("bundle expands too large"); o.write(buf, 0, r) }
                }
            }
        }
    }

    /** Move into place, health-check, then commit the pointer. Any failure leaves the previous version active. */
    private fun activate(a: Artifact, staged: File): Boolean = synchronized(lock) {
        val finalDir = File(root, "${a.kind}/${a.code}")
        finalDir.parentFile!!.mkdirs(); finalDir.deleteRecursively()
        if (a.kind == "logic") { finalDir.mkdirs(); if (!staged.renameTo(File(finalDir, "logic.wasm"))) throw IOException("cannot place module") }
        else if (!staged.renameTo(finalDir)) throw IOException("cannot place bundle")

        // intent first: if the process dies between here and the health result, the next start rolls this back
        val s = load(); val ks = kindState(s, a.kind)
        val before = ks.optInt("current", 0)
        ks.put("previous", before); ks.put("current", a.code)
        s.put("pending", JSONObject().put("kind", a.kind).put("code", a.code).put("before", before))
        save(s)

        val ok = try {
            if (a.kind == "logic") health.logicOk(File(finalDir, "logic.wasm"), a.code) else health.uiOk(finalDir)
        } catch (e: Throwable) { false }

        val s2 = load(); s2.remove("pending")
        if (ok) {
            save(s2); prune(a.kind, s2); true
        } else {
            revert(s2, a.kind, a.code, before); false
        }
    }

    private fun revert(s: JSONObject, kind: String, badCode: Int, backTo: Int) {
        val ks = kindState(s, kind)
        ks.put("current", backTo); ks.put("previous", 0)
        val bad = ks.optJSONArray("bad") ?: JSONArray().also { ks.put("bad", it) }
        bad.put(badCode)
        s.remove("pending"); save(s)
        File(root, "$kind/$badCode").deleteRecursively()
    }

    private fun prune(kind: String, s: JSONObject) {
        val ks = s.optJSONObject(kind) ?: return
        val keep = setOf(ks.optInt("current", 0), ks.optInt("previous", 0)).map { it.toString() }
        File(root, kind).listFiles()?.filter { it.name !in keep }?.forEach { it.deleteRecursively() }
        File(root, "staging").deleteRecursively()
    }

    /** A process that died mid-activation never reached its health result: treat that artifact as failed. */
    private fun recoverPending() = synchronized(lock) {
        val s = load(); val p = s.optJSONObject("pending") ?: return@synchronized
        revert(s, p.getString("kind"), p.getInt("code"), p.optInt("before", 0))
    }

    // ---------- runtime failures ----------
    /** The running copy proved bad later (module crash loop, UI never became ready): go back one step, remember it. */
    fun reportBad(kind: String): Boolean = synchronized(lock) {
        val s = load(); val ks = kindState(s, kind)
        val cur = ks.optInt("current", 0)
        if (cur == 0) return false // the baseline in the APK is the floor; nothing below it
        val back = ks.optInt("previous", 0)
        revert(s, kind, cur, back)
        true
    }

    /** Safe mode: drop every downloaded version of this kind and use the baseline in the APK. */
    fun resetToBaseline(kind: String) = synchronized(lock) {
        val s = load(); val ks = kindState(s, kind)
        val cur = ks.optInt("current", 0)
        ks.put("current", 0); ks.put("previous", 0)
        if (cur != 0) (ks.optJSONArray("bad") ?: JSONArray().also { ks.put("bad", it) }).put(cur)
        s.remove("pending"); save(s)
        File(root, kind).deleteRecursively()
    }
}
