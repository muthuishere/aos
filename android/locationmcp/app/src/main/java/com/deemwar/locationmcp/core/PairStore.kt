package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64

/** Tiny persistence seam: SharedPreferences on the phone, a map in tests. */
interface KV {
    fun get(key: String): String?
    fun put(key: String, value: String)
}

class MemoryKV : KV {
    private val m = HashMap<String, String>()
    override fun get(key: String) = m[key]
    override fun put(key: String, value: String) { m[key] = value }
}

data class Client(val id: String, val name: String, val scope: String, val createdMs: Long, val lastUsedMs: Long, val uses: Int) {
    val scopes: Set<String> get() = scope.split(',').filter { it.isNotBlank() }.toSet()
}

/**
 * One-time pairing codes (memory only, single use, expire, brute-force budget) and scoped bearer tokens.
 * Only the SHA-256 of a token is stored: the phone cannot show a token again, and a leaked
 * preferences file does not hand out access. Design follows deemwarmobileos ADR 0005.
 */
class PairStore(private val kv: KV, private val clock: () -> Long = System::currentTimeMillis) {

    class BadCode : Exception("bad or expired pairing code")

    private data class Code(val code: String, val expiresMs: Long, val scopes: Set<String>)
    private val codes = ArrayList<Code>()
    private var failures = 0
    private val rng = SecureRandom()

    /** location.read is always granted; location.stream and aos are opt-in, chosen on the phone when the code is made. */
    @Synchronized fun newCode(extra: Set<String> = emptySet()): String {
        val chars = "ABCDEFGHJKMNPQRSTUVWXYZ23456789" // no 0/O/1/I/L
        val code = (1..CODE_LEN).map { chars[rng.nextInt(chars.length)] }.joinToString("")
        codes.removeAll { it.expiresMs < clock() }
        codes.add(Code(code, clock() + CODE_TTL_MS, (extra.filter { it in OPT_IN }.toSet() + SCOPE)))
        failures = 0
        return code
    }

    @Synchronized fun clearCodes() { codes.clear() }

    /** Trades a live code for a token. The token is returned once and never stored. */
    @Synchronized fun redeem(code: String, clientName: String): String {
        codes.removeAll { it.expiresMs < clock() }
        val hit = codes.firstOrNull { constantEq(it.code, code.trim().uppercase()) }
        if (hit == null) {
            failures++
            if (failures >= MAX_FAILURES) codes.clear()
            throw BadCode()
        }
        codes.remove(hit)
        failures = 0
        val raw = ByteArray(32).also { rng.nextBytes(it) }
        val token = "dloc_" + Base64.getUrlEncoder().withoutPadding().encodeToString(raw)
        val id = Base64.getUrlEncoder().withoutPadding().encodeToString(ByteArray(6).also { rng.nextBytes(it) })
        val list = load()
        list.put(JSONObject()
            .put("id", id).put("name", clientName.take(40).ifBlank { "client" })
            .put("hash", sha(token)).put("scope", hit.scopes.sorted().joinToString(","))
            .put("created", clock()).put("last", 0L).put("uses", 0))
        save(list)
        return token
    }

    @Synchronized fun lookup(token: String): Client? {
        if (!token.startsWith("dloc_")) return null
        val h = sha(token)
        val list = load()
        for (i in 0 until list.length()) {
            val o = list.getJSONObject(i)
            if (constantEq(o.getString("hash"), h)) {
                o.put("last", clock()).put("uses", o.getInt("uses") + 1)
                save(list)
                return toClient(o)
            }
        }
        return null
    }

    /** Scopes of a token without counting a use (for the pairing reply). */
    @Synchronized fun scopesOf(token: String): String {
        val h = sha(token); val list = load()
        for (i in 0 until list.length()) if (constantEq(list.getJSONObject(i).getString("hash"), h)) return list.getJSONObject(i).getString("scope")
        return ""
    }

    @Synchronized fun clients(): List<Client> {
        val list = load()
        return (0 until list.length()).map { toClient(list.getJSONObject(it)) }
    }

    @Synchronized fun revoke(id: String) {
        val list = load()
        val keep = JSONArray()
        for (i in 0 until list.length()) if (list.getJSONObject(i).getString("id") != id) keep.put(list.getJSONObject(i))
        save(keep)
    }

    private fun toClient(o: JSONObject) = Client(o.getString("id"), o.getString("name"), o.getString("scope"),
        o.getLong("created"), o.getLong("last"), o.getInt("uses"))

    private fun load(): JSONArray = JSONArray(kv.get("clients") ?: "[]")
    private fun save(a: JSONArray) = kv.put("clients", a.toString())
    private fun sha(s: String) = MessageDigest.getInstance("SHA-256").digest(s.toByteArray())
        .joinToString("") { "%02x".format(it) }
    private fun constantEq(a: String, b: String) =
        MessageDigest.isEqual(a.toByteArray(), b.toByteArray())

    companion object {
        const val SCOPE = "location.read"
        const val STREAM = "location.stream"
        const val AOS = "aos"
        const val LOGIC = "logic"
        const val AUTOMATION = "automation"
        const val NOTIFICATIONS = "notifications"
        const val SMS = "sms"
        const val CONTACTS = "contacts"
        const val CALLS = "calls"
        val OPT_IN = setOf(STREAM, AOS, LOGIC, AUTOMATION, NOTIFICATIONS, SMS, CONTACTS, CALLS)
        const val CODE_LEN = 8
        const val CODE_TTL_MS = 15 * 60 * 1000L
        const val MAX_FAILURES = 5
    }
}
