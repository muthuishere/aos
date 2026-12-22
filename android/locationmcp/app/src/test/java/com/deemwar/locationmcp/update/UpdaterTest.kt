package com.deemwar.locationmcp.update

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.security.KeyPairGenerator
import java.security.MessageDigest
import java.security.Signature
import java.util.Base64
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream

class UpdaterTest {
    @get:Rule val tmp = TemporaryFolder()

    private val kp = KeyPairGenerator.getInstance("EC").apply { initialize(256) }.generateKeyPair()
    private val pub = Base64.getEncoder().encodeToString(kp.public.encoded)
    private val otherPub = Base64.getEncoder().encodeToString(KeyPairGenerator.getInstance("EC").apply { initialize(256) }.generateKeyPair().public.encoded)

    private fun sign(b: ByteArray): String = Base64.getEncoder().encodeToString(Signature.getInstance("SHA256withECDSA").apply { initSign(kp.private); update(b) }.sign())
    private fun sha(b: ByteArray) = MessageDigest.getInstance("SHA-256").digest(b).joinToString("") { "%02x".format(it) }
    private fun wasm(tag: String = "x") = byteArrayOf(0, 'a'.code.toByte(), 's'.code.toByte(), 'm'.code.toByte(), 1, 0, 0, 0) + tag.toByteArray()
    private fun zip(code: Int, files: Map<String, String> = emptyMap(), bundleCode: Int = code, minBridge: Int = 1, index: Boolean = true): ByteArray {
        val bo = ByteArrayOutputStream()
        ZipOutputStream(bo).use { z ->
            val all = LinkedHashMap<String, String>()
            if (index) all["index.html"] = "<html>ui $code</html>"
            all["bundle.json"] = JSONObject().put("code", bundleCode).put("version", "v$code").put("min_bridge_api", minBridge).toString()
            all.putAll(files)
            for ((n, c) in all) { z.putNextEntry(ZipEntry(n)); z.write(c.toByteArray()); z.closeEntry() }
        }
        return bo.toByteArray()
    }

    private class Server { val files = HashMap<String, ByteArray>(); var offline = false
        val fetcher = Fetcher { n, max -> if (offline) throw IOException("offline"); val b = files[n] ?: throw IOException("404 $n"); if (b.size > max) throw IOException("too big"); b } }
    private val srv = Server()

    private class H(var logic: Boolean = true, var ui: Boolean = true) : Health {
        val seen = ArrayList<String>()
        override fun logicOk(wasm: File, expectCode: Int): Boolean { seen.add("logic$expectCode"); return logic }
        override fun uiOk(dir: File): Boolean { seen.add("ui" + dir.name); return ui }
    }
    private var health = H()
    private lateinit var root: File
    @Before fun setUp() { root = tmp.newFolder("updates") }
    private fun updater(h: Health = health, hostApi: Int = 1, keys: List<String> = listOf(pub)) =
        Updater(root, srv.fetcher, Verifier(keys), hostApi, mapOf("ui" to 1, "logic" to 1), h)

    /** Publish: files + manifest + signature. Returns the artifacts for assertions. */
    private fun publish(seq: Long, logicCode: Int? = null, uiCode: Int? = null, wasmBytes: ByteArray = wasm("l$logicCode"), uiBytes: ByteArray? = null,
                        mutate: (JSONObject) -> Unit = {}, signWith: ((ByteArray) -> String)? = null) {
        val arts = org.json.JSONArray()
        if (uiCode != null) { val b = uiBytes ?: zip(uiCode); srv.files["ui-$uiCode.zip"] = b
            arts.put(JSONObject().put("kind", "ui").put("version", "u$uiCode").put("code", uiCode).put("file", "ui-$uiCode.zip").put("sha256", sha(b)).put("size", b.size).put("min_host_api", 1)) }
        if (logicCode != null) { srv.files["logic-$logicCode.wasm"] = wasmBytes
            arts.put(JSONObject().put("kind", "logic").put("version", "l$logicCode").put("code", logicCode).put("file", "logic-$logicCode.wasm").put("sha256", sha(wasmBytes)).put("size", wasmBytes.size).put("min_host_api", 1)) }
        val m = JSONObject().put("schema", 1).put("channel", "stable").put("sequence", seq).put("min_host_api", 1).put("notes", "n").put("artifacts", arts)
        mutate(m)
        val bytes = m.toString(2).toByteArray()
        srv.files["manifest.json"] = bytes; srv.files["manifest.json.sig"] = (signWith ?: ::sign)(bytes).toByteArray()
    }

    @Test fun happy_path_applies_both_and_activates_atomically() {
        publish(1, logicCode = 2, uiCode = 2)
        val u = updater()
        val c = u.check(); assertEquals(Status.AVAILABLE, c.status); assertEquals(2, c.offers.size)
        val r = u.apply(c.offers)
        assertEquals(2, r.applied.size); assertTrue(r.failed.isEmpty())
        assertEquals(2, u.currentCode("logic")); assertEquals(2, u.currentCode("ui"))
        assertNotNull(u.activeLogicWasm()); assertTrue(File(u.activeUiDir()!!, "index.html").exists())
        assertFalse("no temp state left behind", File(root, "state.json.tmp").exists())
        assertEquals(Status.UP_TO_DATE, updater().check().status)
    }

    @Test fun logic_and_ui_update_independently() {
        publish(1, logicCode = 2)
        updater().let { it.apply(it.check().offers) }
        assertEquals(2, updater().currentCode("logic")); assertEquals(1, updater().currentCode("ui")); assertNull(updater().activeUiDir())
        publish(2, logicCode = 2, uiCode = 2)
        val u = updater(); val c = u.check(); assertEquals(listOf("ui"), c.offers.map { it.kind })
        u.apply(c.offers); assertEquals(2, u.currentCode("ui")); assertEquals(2, u.currentCode("logic"))
    }

    @Test fun nothing_newer_is_up_to_date() { publish(1, logicCode = 1, uiCode = 1); assertEquals(Status.UP_TO_DATE, updater().check().status) }

    @Test fun a_manifest_signed_by_the_wrong_key_is_rejected_and_changes_nothing() {
        publish(5, logicCode = 2)
        val c = updater(keys = listOf(otherPub)).check()
        assertEquals(Status.REJECTED, c.status); assertEquals(0L, updater().sequence())
    }

    @Test fun the_backup_key_is_accepted_when_pinned_alongside_the_primary() {
        publish(1, logicCode = 2); assertEquals(Status.AVAILABLE, updater(keys = listOf(otherPub, pub)).check().status)
    }

    @Test fun a_tampered_manifest_is_rejected() {
        publish(1, logicCode = 2)
        srv.files["manifest.json"] = String(srv.files["manifest.json"]!!).replace("\"code\": 2", "\"code\": 3").toByteArray()
        assertEquals(Status.REJECTED, updater().check().status)
    }

    @Test fun a_missing_or_garbage_signature_is_rejected() {
        publish(1, logicCode = 2); srv.files["manifest.json.sig"] = "AAAA".toByteArray(); assertEquals(Status.REJECTED, updater().check().status)
        srv.files["manifest.json.sig"] = ByteArray(0); assertEquals(Status.REJECTED, updater().check().status)
    }

    @Test fun a_tampered_artifact_is_rejected_and_never_activated() {
        publish(1, logicCode = 2)
        val u = updater(); val c = u.check()
        srv.files["logic-2.wasm"] = srv.files["logic-2.wasm"]!!.copyOf().also { it[it.size - 1] = (it[it.size - 1] + 1).toByte() } // same length, one byte flipped
        val r = u.apply(c.offers)
        assertTrue(r.failed.single().contains("hash mismatch")); assertEquals(1, u.currentCode("logic")); assertNull(u.activeLogicWasm())
        assertFalse(File(root, "logic/2").exists())
    }

    @Test fun a_wrong_size_is_rejected() {
        publish(1, logicCode = 2, mutate = { it.getJSONArray("artifacts").getJSONObject(0).put("size", 3) })
        val u = updater(); val r = u.apply(u.check().offers)
        assertEquals("a body larger than the declared size must be refused", 1, r.failed.size)
        assertEquals(1, u.currentCode("logic")); assertFalse(File(root, "logic/2").exists())
    }

    @Test fun replaying_an_older_signed_manifest_is_refused() {
        publish(5, logicCode = 2); val u = updater(); u.apply(u.check().offers)
        publish(4, logicCode = 3)    // validly signed, but older: a rollback attack
        val c = u.check(); assertEquals(Status.REJECTED, c.status); assertTrue(c.reason.contains("older"))
        assertEquals(2, u.currentCode("logic")); assertEquals(5L, u.sequence())
        publish(5, logicCode = 2); assertEquals(Status.UP_TO_DATE, u.check().status) // same sequence is fine
    }

    @Test fun a_lower_code_is_never_offered_even_with_a_newer_sequence() {
        publish(1, logicCode = 3); val u = updater(); u.apply(u.check().offers)
        publish(2, logicCode = 2)
        assertEquals(Status.UP_TO_DATE, u.check().status); assertEquals(3, u.currentCode("logic"))
    }

    @Test fun a_garbage_manifest_does_not_move_the_sequence() {
        publish(9, logicCode = 2, mutate = { it.put("schema", 7) })
        assertEquals(Status.REJECTED, updater().check().status); assertEquals(0L, updater().sequence())
    }

    @Test fun a_release_needing_a_newer_host_says_apk_update_needed_and_offers_nothing() {
        publish(1, logicCode = 2, mutate = { it.getJSONArray("artifacts").getJSONObject(0).put("min_host_api", 2) })
        val c = updater().check(); assertEquals(Status.APK_UPDATE_NEEDED, c.status); assertTrue(c.offers.isEmpty())
    }

    @Test fun a_failed_health_check_rolls_back_and_is_never_offered_again() {
        publish(1, logicCode = 2)
        val u = updater(H(logic = false)); val r = u.apply(u.check().offers)
        assertEquals(1, r.rolledBack.size); assertEquals(1, u.currentCode("logic")); assertNull(u.activeLogicWasm())
        assertTrue(u.isBad("logic", 2)); assertFalse(File(root, "logic/2").exists())
        assertEquals(Status.UP_TO_DATE, updater().check().status)
    }

    @Test fun a_bad_update_keeps_the_previous_good_one() {
        publish(1, logicCode = 2); updater().let { it.apply(it.check().offers) }
        publish(2, logicCode = 3); val u = updater(H(logic = false)); u.apply(u.check().offers)
        assertEquals(2, u.currentCode("logic")); assertNotNull(u.activeLogicWasm())
    }

    @Test fun a_runtime_failure_goes_back_one_step() {
        publish(1, logicCode = 2); updater().let { it.apply(it.check().offers) }
        publish(2, logicCode = 3); val u = updater(); u.apply(u.check().offers)
        assertEquals(3, u.currentCode("logic")); assertEquals(2, u.previousCode("logic"))
        assertTrue(u.reportBad("logic")); assertEquals(2, u.currentCode("logic")); assertTrue(u.isBad("logic", 3))
        assertTrue(u.reportBad("logic")); assertEquals(1, u.currentCode("logic"))   // back to the APK baseline
        assertFalse("the baseline is the floor", u.reportBad("logic"))
    }

    @Test fun a_crash_between_activation_and_the_health_result_rolls_back_on_next_start() {
        publish(1, logicCode = 2)
        val crashing = object : Health {
            override fun logicOk(wasm: File, expectCode: Int): Boolean = throw Error("process killed")
            override fun uiOk(dir: File) = true
        }
        // simulate death: write the state the way activate() does, then "restart"
        File(root, "logic/2").mkdirs(); File(root, "logic/2/logic.wasm").writeBytes(wasm())
        File(root, "state.json").writeText(JSONObject().put("logic", JSONObject().put("current", 2).put("previous", 0))
            .put("pending", JSONObject().put("kind", "logic").put("code", 2).put("before", 0)).toString())
        val u = updater(crashing)
        assertEquals(1, u.currentCode("logic")); assertTrue(u.isBad("logic", 2)); assertFalse(File(root, "logic/2").exists())
    }

    @Test fun versions_are_pruned_to_current_and_previous() {
        for (c in 2..4) { publish(c.toLong(), logicCode = c); updater().let { it.apply(it.check().offers) } }
        assertEquals(setOf("3", "4"), File(root, "logic").list()!!.toSet()); assertFalse(File(root, "staging").exists())
    }

    @Test fun zip_slip_absolute_paths_and_dot_dot_are_rejected() {
        for (bad in listOf("../evil.txt", "/abs.txt", "a/../../b.txt", "c:evil.txt")) {
            publish(1, uiCode = 2, uiBytes = zip(2, mapOf(bad to "x")))
            val u = updater(); val r = u.apply(u.check().offers)
            assertTrue("$bad: ${r.failed}", r.failed.single().contains("unsafe path")); assertEquals(1, u.currentCode("ui"))
            assertFalse(File(tmp.root, "evil.txt").exists())
        }
    }

    @Test fun a_bundle_must_have_index_matching_bundle_json_and_a_supported_bridge() {
        publish(1, uiCode = 2, uiBytes = zip(2, index = false)); updater().let { assertTrue(it.apply(it.check().offers).failed.single().contains("index.html")) }
        publish(2, uiCode = 3, uiBytes = zip(3, bundleCode = 9)); updater().let { assertTrue(it.apply(it.check().offers).failed.single().contains("code does not match")) }
        publish(3, uiCode = 4, uiBytes = zip(4, minBridge = 2)); updater().let { assertTrue(it.apply(it.check().offers).failed.single().contains("bridge")) }
    }

    @Test fun too_many_files_in_a_bundle_is_rejected() {
        publish(1, uiCode = 2, uiBytes = zip(2, (1..600).associate { "f$it.txt" to "x" }))
        updater().let { assertTrue(it.apply(it.check().offers).failed.single().contains("too many")) }
    }

    @Test fun a_logic_artifact_that_is_not_wasm_is_rejected() {
        publish(1, logicCode = 2, wasmBytes = "MZ not wasm at all".toByteArray())
        updater().let { assertTrue(it.apply(it.check().offers).failed.single().contains("not a WebAssembly")) }
    }

    @Test fun manifest_files_must_be_plain_names_known_kinds_and_valid_hashes() {
        for (mutator in listOf<(JSONObject) -> Unit>(
            { it.getJSONArray("artifacts").getJSONObject(0).put("file", "../x.wasm") },
            { it.getJSONArray("artifacts").getJSONObject(0).put("file", "a/b.wasm") },
            { it.getJSONArray("artifacts").getJSONObject(0).put("kind", "native") },
            { it.getJSONArray("artifacts").getJSONObject(0).put("sha256", "xyz") },
            { it.getJSONArray("artifacts").getJSONObject(0).put("size", 999_999_999L) },
            { it.put("artifacts", org.json.JSONArray().put(it.getJSONArray("artifacts").getJSONObject(0)).put(it.getJSONArray("artifacts").getJSONObject(0))) },
        )) { publish(1, logicCode = 2, mutate = mutator); assertEquals(Status.REJECTED, updater().check().status) }
    }

    @Test fun an_unreachable_channel_is_offline_not_an_error_and_changes_nothing() {
        publish(1, logicCode = 2); srv.offline = true
        assertEquals(Status.OFFLINE, updater().check().status); assertEquals(0L, updater().sequence())
    }

    @Test fun reset_to_baseline_drops_downloads_and_remembers_them_as_bad() {
        publish(1, logicCode = 2, uiCode = 2); updater().let { it.apply(it.check().offers) }
        val u = updater(); u.resetToBaseline("logic"); u.resetToBaseline("ui")
        assertEquals(1, u.currentCode("logic")); assertNull(u.activeLogicWasm()); assertNull(u.activeUiDir())
        assertEquals(Status.UP_TO_DATE, u.check().status)
    }

    @Test fun a_manifest_signed_by_the_go_tool_verifies_with_the_kotlin_verifier() {
        val dir = File(javaClass.classLoader!!.getResource("go-signed/manifest.json")!!.toURI()).parentFile
        val m = File(dir, "manifest.json").readBytes(); val sig = File(dir, "manifest.json.sig").readText()
        val testPub = File(dir, "test.pub").readText().trim()
        assertTrue(Verifier(listOf(testPub)).verify(m, sig))
        assertFalse(Verifier(listOf(pub)).verify(m, sig))
        assertFalse(Verifier(listOf(testPub)).verify(m + " ".toByteArray(), sig))
        val parsed = ManifestParser.parse(m)
        assertEquals(7L, parsed.sequence); assertEquals("logic", parsed.artifacts.single().kind)
        assertEquals(sha(File(dir, "logic-2.wasm").readBytes()), parsed.artifacts.single().sha256)
    }
}
