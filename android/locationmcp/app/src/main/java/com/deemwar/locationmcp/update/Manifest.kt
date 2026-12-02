package com.deemwar.locationmcp.update

import org.json.JSONObject
import java.security.KeyFactory
import java.security.Signature
import java.security.spec.X509EncodedKeySpec
import java.util.Base64

data class Artifact(val kind: String, val version: String, val code: Int, val file: String, val sha256: String, val size: Long, val minHostApi: Int)
data class Manifest(val channel: String, val sequence: Long, val minHostApi: Int, val notes: String, val artifacts: List<Artifact>)

class Rejected(msg: String) : Exception(msg)

object ManifestParser {
    const val MAX_UI_BYTES = 40L shl 20
    const val MAX_LOGIC_BYTES = 16L shl 20
    private val FILE = Regex("^[A-Za-z0-9._-]{1,80}$")
    private val HEX64 = Regex("^[0-9a-f]{64}$")

    /** Strict on purpose: anything unexpected is a rejection, never a guess. */
    fun parse(bytes: ByteArray): Manifest {
        val o = try { JSONObject(String(bytes, Charsets.UTF_8)) } catch (e: Exception) { throw Rejected("manifest is not valid JSON") }
        if (o.optInt("schema") != 1) throw Rejected("unknown manifest schema")
        val seq = o.optLong("sequence", 0)
        if (seq < 1) throw Rejected("manifest has no sequence")
        val arr = o.optJSONArray("artifacts") ?: throw Rejected("manifest has no artifacts")
        val seen = HashSet<String>()
        val list = (0 until arr.length()).map {
            val a = arr.getJSONObject(it)
            val kind = a.optString("kind")
            if (kind != "ui" && kind != "logic") throw Rejected("unknown artifact kind")
            if (!seen.add(kind)) throw Rejected("duplicate $kind artifact")
            val file = a.optString("file")
            if (!FILE.matches(file) || file.startsWith(".")) throw Rejected("unsafe artifact file name")
            val sha = a.optString("sha256")
            if (!HEX64.matches(sha)) throw Rejected("bad sha256")
            val size = a.optLong("size", -1)
            val cap = if (kind == "ui") MAX_UI_BYTES else MAX_LOGIC_BYTES
            if (size < 1 || size > cap) throw Rejected("artifact size out of range")
            val code = a.optInt("code", 0)
            if (code < 1) throw Rejected("artifact has no code")
            Artifact(kind, a.optString("version").take(40), code, file, sha, size, a.optInt("min_host_api", 1))
        }
        return Manifest(o.optString("channel", "stable"), seq, o.optInt("min_host_api", 1), o.optString("notes").take(2000), list)
    }
}

/** Detached ECDSA P-256 signature over the manifest's exact bytes, checked against the pinned public keys only. */
class Verifier(private val pinnedSpkiB64: List<String>) {
    fun verify(manifest: ByteArray, sigB64: String): Boolean {
        val sig = try { Base64.getDecoder().decode(sigB64.trim()) } catch (e: Exception) { return false }
        for (p in pinnedSpkiB64) {
            try {
                val key = KeyFactory.getInstance("EC").generatePublic(X509EncodedKeySpec(Base64.getDecoder().decode(p.trim())))
                val s = Signature.getInstance("SHA256withECDSA")
                s.initVerify(key); s.update(manifest)
                if (s.verify(sig)) return true
            } catch (e: Exception) { /* try the next pinned key */ }
        }
        return false
    }
}
