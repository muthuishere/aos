package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class CapabilitiesAndDiscoveryTest {
    private val fix = Fix(12.9716, 77.5946, 6f, 1_000_000_000L - 1000, "gps", false)
    private val loc = LocationService(FakeDevice(cached = fix))

    private class FakePhone : PhoneAutomation {
        val calls = ArrayList<String>()
        override fun osPermissions() = JSONObject()
            .put(CapabilityStore.SCREEN, JSONObject().put("granted", true).put("reason", "active"))
            .put(CapabilityStore.SMS, JSONObject().put("granted", true).put("reason", "granted"))
        override fun deviceStatus() = JSONObject().put("battery_pct", 88).put("network", "wifi")
        override fun clipboardGet() = JSONObject().put("ok", true).put("text", "hello")
        override fun clipboardSet(text: String) = JSONObject().put("ok", true).put("length", text.length)
        override fun appsList(query: String?, includeSystem: Boolean) = JSONObject().put("ok", true).put("count", 1)
        override fun appLaunch(packageName: String): JSONObject { calls.add("launch:$packageName"); return JSONObject().put("ok", true).put("launched", packageName) }
        override fun openUrl(url: String): JSONObject { calls.add("url:$url"); return JSONObject().put("ok", true).put("opened", url) }
        override fun notificationsList(limit: Int) = JSONObject().put("ok", true).put("count", 2)
        override fun notificationsRecent(limit: Int) = JSONObject().put("ok", true).put("count", 5)
        override fun notificationsDismiss(key: String) = JSONObject().put("ok", true).put("dismissed", key)
        override fun smsList(limit: Int, query: String?) = JSONObject().put("ok", true).put("count", 1)
        override fun smsSend(to: String, body: String): JSONObject { calls.add("sms:$to:$body"); return JSONObject().put("ok", true).put("to", to) }
        override fun contactsSearch(query: String, limit: Int) = JSONObject().put("ok", true).put("count", 1)
        override fun contactsList(limit: Int) = JSONObject().put("ok", true).put("count", 3)
        override fun screenTree(maxDepth: Int, compact: Boolean) = JSONObject().put("ok", true).put("mode", if (compact) "compact" else "raw").put("package", "com.android.chrome")
        override fun screenCapture() = JSONObject().put("ok", true).put("mime_type", "image/jpeg")
        override fun uiTap(x: Float, y: Float) = JSONObject().put("ok", true).put("x", x).put("y", y)
        override fun uiClickText(text: String, exact: Boolean): JSONObject { calls.add("click:$text"); return JSONObject().put("ok", true).put("matched", text) }
        override fun uiClickRef(ref: String): JSONObject { calls.add("ref:$ref"); return JSONObject().put("ok", true).put("ref", ref) }
        override fun uiType(text: String, submit: Boolean) = JSONObject().put("ok", true).put("length", text.length)
        override fun uiSwipe(x1: Float, y1: Float, x2: Float, y2: Float, durationMs: Long) = JSONObject().put("ok", true)
        override fun uiAction(action: String) = JSONObject().put("ok", true).put("action", action)
        var locked = false
        override fun brightnessGet() = JSONObject().put("ok", true).put("level_pct", 63).put("raw", 162).put("auto", true).put("can_write", true)
        override fun brightnessSet(levelPct: Int, auto: Boolean?): JSONObject { calls.add("brightness:$levelPct:$auto"); return JSONObject().put("ok", true).put("level_pct", levelPct).put("auto", auto ?: false) }
        override fun bluetoothStatus() = JSONObject().put("ok", true).put("enabled", false)
        override fun bluetoothSet(enabled: Boolean): JSONObject {
            if (locked) return JSONObject().put("ok", false).put("reason", "device_locked")
            calls.add("bt:$enabled"); return JSONObject().put("ok", true).put("enabled", enabled)
        }
        override fun appClose(packageName: String): JSONObject {
            if (locked) return JSONObject().put("ok", false).put("reason", "device_locked")
            calls.add("close:$packageName"); return JSONObject().put("ok", true).put("package", packageName)
        }
        override fun appRestart(packageName: String): JSONObject {
            if (locked) return JSONObject().put("ok", false).put("reason", "device_locked")
            calls.add("restart:$packageName"); return JSONObject().put("ok", true).put("package", packageName)
        }
        override fun callsList(limit: Int, query: String?) = JSONObject().put("ok", true).put("count", 2)
        override fun callDial(number: String, placeCall: Boolean): JSONObject { calls.add("dial:$number:$placeCall"); return JSONObject().put("ok", true).put("number", number).put("placed", placeCall) }
    }

    private class FakeAos : Upstream {
        override fun tools() = JSONArray().put(JSONObject().put("name", "system_info").put("description", "OS and CPU info"))
        override fun call(params: JSONObject) = JSONObject().put("jsonrpc", "2.0").put("id", 1)
            .put("result", JSONObject().put("content", JSONArray().put(JSONObject().put("type", "text").put("text", "arm64"))))
    }

    private fun rpc(m: String, p: String = "{}", id: Int = 1) = """{"jsonrpc":"2.0","id":$id,"method":"$m","params":$p}"""
    private fun allScopes() = setOf(PairStore.SCOPE, PairStore.STREAM, PairStore.AOS, PairStore.LOGIC, PairStore.AUTOMATION, PairStore.NOTIFICATIONS, PairStore.SMS, PairStore.CONTACTS, PairStore.CALLS)

    @Test fun sensitive_capabilities_default_off_and_kill_switch_blocks_calls() {
        val kv = MemoryKV()
        val caps = CapabilityStore(kv)
        val phone = FakePhone()
        val h = McpHandler(loc, "0.4.0", upstream = FakeAos(), phone = phone, caps = caps)

        // screen and sms default OFF -> hidden and refused with -32003
        assertFalse(caps.isEnabled(CapabilityStore.SCREEN))
        assertFalse(caps.isEnabled(CapabilityStore.SMS))
        val blocked = h.handle(rpc("tools/call", """{"name":"sms_send","arguments":{"to":"+911234","body":"hi"}}"""), allScopes())!!
        assertEquals(-32003, blocked.getJSONObject("error").getInt("code"))
        assertEquals(0, phone.calls.size)

        // Turn SMS ON -> works and records use
        caps.setEnabled(CapabilityStore.SMS, true)
        val ok = h.handle(rpc("tools/call", """{"name":"sms_send","arguments":{"to":"+911234","body":"hi"}}"""), allScopes())!!
        assertTrue(ok.getJSONObject("result").getJSONObject("structuredContent").getBoolean("ok"))
        assertEquals(1, caps.stats(CapabilityStore.SMS).first)

        // Turn AOS OFF -> blocks AOS forwarding immediately
        caps.setEnabled(CapabilityStore.AOS, false)
        val aosBlocked = h.handle(rpc("tools/call", """{"name":"system_info"}"""), allScopes())!!
        assertEquals(-32003, aosBlocked.getJSONObject("error").getInt("code"))
    }

    @Test fun progressive_discovery_aos_tools_tools_get_and_invoke() {
        val caps = CapabilityStore(MemoryKV())
        caps.setEnabled(CapabilityStore.SCREEN, true)
        val phone = FakePhone()
        val h = McpHandler(loc, "0.4.0", upstream = FakeAos(), phone = phone, caps = caps)

        // mobile_status
        val st = h.handle(rpc("tools/call", """{"name":"mobile_status"}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertTrue(st.getBoolean("online"))
        assertEquals(88, st.getJSONObject("device").getInt("battery_pct"))

        // mobile_capabilities filtered by group=screen
        val list = h.handle(rpc("tools/call", """{"name":"mobile_capabilities","arguments":{"group":"screen"}}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertTrue(list.getJSONObject("groups").getJSONArray("screen").length() >= 7)

        // mobile_tool_detail (via MCP tool) and direct JSON-RPC tools/get
        val got1 = h.handle(rpc("tools/call", """{"name":"mobile_tool_detail","arguments":{"name":"open_url"}}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertTrue(got1.getBoolean("ok"))
        assertEquals("apps", got1.getString("group"))
        val got2 = h.handle(rpc("tools/get", """{"name":"open_url"}"""), allScopes())!!.getJSONObject("result")
        assertTrue(got2.getBoolean("ok"))

        // mobile_invoke dispatches cleanly
        val inv = h.handle(rpc("tools/call", """{"name":"mobile_invoke","arguments":{"name":"open_url","arguments":{"url":"https://deemwar.com"}}}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertEquals("https://deemwar.com", inv.getString("opened"))
        assertEquals(listOf("url:https://deemwar.com"), phone.calls)

        // recursive mobile_invoke rejected
        val rec = h.handle(rpc("tools/call", """{"name":"mobile_invoke","arguments":{"name":"mobile_invoke"}}"""), allScopes())!!
        assertEquals(-32602, rec.getJSONObject("error").getInt("code"))
    }

    @Test fun always_on_flag_persists_in_capability_store() {
        val kv = MemoryKV()
        val caps = CapabilityStore(kv)
        assertFalse(caps.alwaysOn())
        caps.setAlwaysOn(true)
        assertTrue(CapabilityStore(kv).alwaysOn())
    }

    @Test fun pause_all_voice_guard_ask_mode_and_audit_log() {
        val caps = CapabilityStore(MemoryKV())
        caps.setMode(CapabilityStore.SMS, CapabilityMode.ASK)
        caps.setMode(CapabilityStore.SCREEN, CapabilityMode.AUTO)
        val audit = AuditLog()
        var allowNext = false
        val gate = object : ApprovalGate {
            override fun requestApproval(tool: String, capability: String, caller: String, summary: String) = allowNext
        }
        val phone = FakePhone()
        val h = McpHandler(loc, "0.4.0", upstream = FakeAos(), phone = phone, caps = caps, audit = audit, approval = gate)

        // ASK mode: denied -> -32003 and logged as denied
        val denied = h.handle(rpc("tools/call", """{"name":"sms_send","arguments":{"to":"+911","body":"hi"}}"""), allScopes(), caller = "muthu@deemwar.com", channel = "relay")!!
        assertEquals(-32003, denied.getJSONObject("error").getInt("code"))
        assertEquals("denied", audit.list(1).getJSONObject(0).getString("outcome"))

        // ASK mode: approved -> succeeds
        allowNext = true
        val ok = h.handle(rpc("tools/call", """{"name":"sms_send","arguments":{"to":"+911","body":"hi"}}"""), allScopes(), caller = "muthu@deemwar.com", channel = "relay")!!
        assertTrue(ok.getJSONObject("result").getJSONObject("structuredContent").getBoolean("ok"))
        assertEquals("ok", audit.list(1).getJSONObject(0).getString("outcome"))

        // Voice read-only guard blocks write tools (-32004), allows read tools
        val voiceWrite = h.handle(rpc("tools/call", """{"name":"ui_click_ref","arguments":{"ref":"e1"}}"""), allScopes(), caller = "voice", channel = "voice", voice = true)!!
        assertEquals(-32004, voiceWrite.getJSONObject("error").getInt("code"))
        val voiceRead = h.handle(rpc("tools/call", """{"name":"get_location"}"""), allScopes(), caller = "voice", channel = "voice", voice = true)!!
        assertEquals("ok", voiceRead.getJSONObject("result").getJSONObject("structuredContent").getString("status"))

        // ui_click_ref works when not voice
        val refOk = h.handle(rpc("tools/call", """{"name":"ui_click_ref","arguments":{"ref":"e3"}}"""), allScopes())!!
        assertEquals("e3", refOk.getJSONObject("result").getJSONObject("structuredContent").getString("ref"))

        // Emergency Pause All blocks non-meta tools, keeps mobile_status reporting paused_all=true
        caps.setPausedAll(true)
        val pausedErr = h.handle(rpc("tools/call", """{"name":"get_location"}"""), allScopes())!!
        assertEquals(-32003, pausedErr.getJSONObject("error").getInt("code"))
        val status = h.handle(rpc("tools/call", """{"name":"mobile_status"}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertTrue(status.getBoolean("paused_all"))
    }

    @Test fun brightness_bluetooth_app_restart_and_calls_enforce_scopes_ask_voice_and_lock() {
        val caps = CapabilityStore(MemoryKV())
        caps.setMode(CapabilityStore.SCREEN, CapabilityMode.AUTO)
        caps.setMode(CapabilityStore.CALLS, CapabilityMode.ASK)
        var approved = false
        val gate = object : ApprovalGate {
            override fun requestApproval(tool: String, capability: String, caller: String, summary: String) = approved
        }
        val phone = FakePhone()
        val h = McpHandler(loc, "0.4.1", phone = phone, caps = caps, approval = gate)

        // Brightness get/set work in background (settings defaults AUTO)
        val bg = h.handle(rpc("tools/call", """{"name":"brightness_get"}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertEquals(63, bg.getInt("level_pct"))
        val bs = h.handle(rpc("tools/call", """{"name":"brightness_set","arguments":{"level":20,"auto":false}}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertTrue(bs.getBoolean("ok"))

        // Bluetooth status works; bluetooth_set & app_restart honestly report device_locked when locked
        assertFalse(h.handle(rpc("tools/call", """{"name":"bluetooth_status"}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent").getBoolean("enabled"))
        phone.locked = true
        val btLocked = h.handle(rpc("tools/call", """{"name":"bluetooth_set","arguments":{"enabled":true}}"""), allScopes())!!
            .getJSONObject("result")
        assertTrue(btLocked.getBoolean("isError"))
        assertEquals("device_locked", btLocked.getJSONObject("structuredContent").getString("reason"))
        val appLocked = h.handle(rpc("tools/call", """{"name":"app_restart","arguments":{"package":"com.android.chrome"}}"""), allScopes())!!
            .getJSONObject("result")
        assertEquals("device_locked", appLocked.getJSONObject("structuredContent").getString("reason"))

        // Unlocked: app_restart succeeds
        phone.locked = false
        val appOk = h.handle(rpc("tools/call", """{"name":"app_restart","arguments":{"package":"com.android.chrome"}}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertTrue(appOk.getBoolean("ok"))

        // Calls: calls_list works even in ASK mode & over voice; call_dial requires explicit approval and is voice-blocked
        val callsOk = h.handle(rpc("tools/call", """{"name":"calls_list"}"""), allScopes(), voice = true)!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertEquals(2, callsOk.getInt("count"))
        val dialVoice = h.handle(rpc("tools/call", """{"name":"call_dial","arguments":{"number":"+911234","place_call":true}}"""), allScopes(), voice = true)!!
        assertEquals(-32004, dialVoice.getJSONObject("error").getInt("code"))
        val dialDenied = h.handle(rpc("tools/call", """{"name":"call_dial","arguments":{"number":"+911234","place_call":true}}"""), allScopes())!!
        assertEquals(-32003, dialDenied.getJSONObject("error").getInt("code"))
        approved = true
        val dialApproved = h.handle(rpc("tools/call", """{"name":"call_dial","arguments":{"number":"+911234","place_call":true}}"""), allScopes())!!
            .getJSONObject("result").getJSONObject("structuredContent")
        assertTrue(dialApproved.getBoolean("placed"))
    }

    @Test fun p0_1_write_detection_is_allowlist_based_and_blocks_batch_headless_trash_update_unknown() {
        val aos = object : Upstream {
            override fun tools() = JSONArray()
                .put(JSONObject().put("name", "system_info"))
                .put(JSONObject().put("name", "custom_readonly").put("annotations", JSONObject().put("readOnlyHint", true)))
                .put(JSONObject().put("name", "batch"))
                .put(JSONObject().put("name", "headless_run"))
                .put(JSONObject().put("name", "trash_empty"))
                .put(JSONObject().put("name", "update"))
                .put(JSONObject().put("name", "mystery_tool"))
            override fun call(params: JSONObject) = JSONObject().put("jsonrpc", "2.0").put("id", 1)
                .put("result", JSONObject().put("content", JSONArray().put(JSONObject().put("type", "text").put("text", "ok"))))
        }
        val caps = CapabilityStore(MemoryKV())
        caps.setMode(CapabilityStore.AOS, CapabilityMode.ASK)
        val askedTools = ArrayList<String>()
        val gate = object : ApprovalGate {
            override fun requestApproval(tool: String, capability: String, caller: String, summary: String): Boolean {
                askedTools.add(tool); return false
            }
        }
        val h = McpHandler(loc, "0.4.1", upstream = aos, phone = FakePhone(), caps = caps, approval = gate)

        // Allowlisted read-only and readOnlyHint=true tools pass over voice and without Ask prompt
        assertFalse(h.handle(rpc("tools/call", """{"name":"system_info"}"""), allScopes(), voice = true)!!.has("error"))
        assertFalse(h.handle(rpc("tools/call", """{"name":"custom_readonly"}"""), allScopes(), voice = true)!!.has("error"))
        assertEquals(0, askedTools.size)

        // Previously bypassed tools + unknown tools MUST be blocked over voice (-32004) and gated by Ask (-32003)
        for (tool in listOf("batch", "headless_run", "trash_empty", "update", "mystery_tool")) {
            val vErr = h.handle(rpc("tools/call", """{"name":"$tool"}"""), allScopes(), voice = true)!!
            assertEquals("$tool must be blocked over voice", -32004, vErr.getJSONObject("error").getInt("code"))
            val aErr = h.handle(rpc("tools/call", """{"name":"$tool"}"""), allScopes())!!
            assertEquals("$tool must require Ask approval", -32003, aErr.getJSONObject("error").getInt("code"))
        }
        assertEquals(listOf("batch", "headless_run", "trash_empty", "update", "mystery_tool"), askedTools)
    }

    @Test fun p1_145_spec_007_009_notRun_idempotency_relay_tools_and_skill_resource() {
        val caps = CapabilityStore(MemoryKV())
        caps.setMode(CapabilityStore.SMS, CapabilityMode.AUTO)
        val phone = FakePhone()
        val h = McpHandler(loc, "0.4.1", phone = phone, caps = caps)

        // 1. notRun:true on pre-run refusals (voice, unknown, paused, off)
        val voiceRefusal = h.handle(rpc("tools/call", """{"name":"sms_send","arguments":{"to":"+911","body":"hi"}}"""), allScopes(), channel = "voice", voice = true)!!
        assertTrue(voiceRefusal.getJSONObject("error").getJSONObject("data").getBoolean("notRun"))
        val unknownRefusal = h.handle(rpc("tools/call", """{"name":"no_such_tool"}"""), allScopes(), channel = "relay")!!
        assertTrue(unknownRefusal.getJSONObject("error").getJSONObject("data").getBoolean("notRun"))
        caps.setPausedAll(true)
        val pausedRefusal = h.handle(rpc("tools/call", """{"name":"get_location"}"""), allScopes(), channel = "relay")!!
        assertTrue(pausedRefusal.getJSONObject("error").getJSONObject("data").getBoolean("notRun"))
        caps.setPausedAll(false)

        // 2. _meta["com.deemwar/idempotencyKey"] deduplicates write execution
        val call1 = h.handle(rpc("tools/call", """{"name":"sms_send","arguments":{"to":"+919","body":"once"},"_meta":{"com.deemwar/idempotencyKey":"idem-abc"}}""", id = 10), allScopes(), channel = "relay")!!
        val call2 = h.handle(rpc("tools/call", """{"name":"sms_send","arguments":{"to":"+919","body":"once"},"_meta":{"com.deemwar/idempotencyKey":"idem-abc"}}""", id = 11), allScopes(), channel = "relay")!!
        assertEquals(10, call1.getInt("id"))
        assertEquals(11, call2.getInt("id"))
        assertEquals(1, phone.calls.count { it == "sms:+919:once" })

        // 3. Over relay: mobile_invoke omitted from tools/list and refused; real tools carry readOnlyHint + com.deemwar/skills
        val relayTools = h.handle(rpc("tools/list"), allScopes(), channel = "relay")!!.getJSONObject("result").getJSONArray("tools")
        val byName = (0 until relayTools.length()).associate { relayTools.getJSONObject(it).getString("name") to relayTools.getJSONObject(it) }
        assertFalse("mobile_invoke must not be listed over relay", byName.containsKey("mobile_invoke"))
        assertTrue(byName["brightness_get"]!!.getJSONObject("annotations").getBoolean("readOnlyHint"))
        assertFalse(byName["sms_send"]!!.getJSONObject("annotations").getBoolean("readOnlyHint"))
        assertEquals(McpHandler.SKILL_URI, byName["sms_send"]!!.getJSONObject("_meta").getJSONArray("com.deemwar/skills").getString(0))

        val invokeOverRelay = h.handle(rpc("tools/call", """{"name":"mobile_invoke","arguments":{"name":"get_location"}}"""), allScopes(), channel = "relay")!!
        assertEquals(-32602, invokeOverRelay.getJSONObject("error").getInt("code"))
        assertTrue(invokeOverRelay.getJSONObject("error").getJSONObject("data").getBoolean("notRun"))

        // 4. resources/list, skills/list, and resources/read serve skill://android/SKILL.md
        val resList = h.handle(rpc("resources/list"), allScopes(), channel = "relay")!!.getJSONObject("result").getJSONArray("resources")
        assertEquals(McpHandler.SKILL_URI, resList.getJSONObject(0).getString("uri"))
        val skillList = h.handle(rpc("skills/list"), allScopes(), channel = "relay")!!.getJSONObject("result").getJSONArray("resources")
        assertEquals(McpHandler.SKILL_URI, skillList.getJSONObject(0).getString("uri"))
        val skillDoc = h.handle(rpc("resources/read", """{"uri":"${McpHandler.SKILL_URI}"}"""), allScopes(), channel = "relay")!!
            .getJSONObject("result").getJSONArray("contents").getJSONObject(0).getString("text")
        assertTrue(skillDoc.contains("Agentic Mobile OS"))
    }
}
