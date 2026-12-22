package com.deemwar.locationmcp.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test

class PairStoreTest {
    @Test fun a_code_is_single_use_and_the_token_works() {
        val s = PairStore(MemoryKV())
        val code = s.newCode()
        val tok = s.redeem(code, "terminal")
        assertTrue(tok.startsWith("dloc_"))
        assertNotNull(s.lookup(tok))
        try { s.redeem(code, "again"); fail("code reused") } catch (e: PairStore.BadCode) {}
    }

    @Test fun wrong_and_malformed_tokens_are_refused() {
        val s = PairStore(MemoryKV())
        s.redeem(s.newCode(), "t")
        assertNull(s.lookup("dloc_nope")); assertNull(s.lookup("")); assertNull(s.lookup("Bearer x"))
    }

    @Test fun code_expires() {
        var now = 0L
        val s = PairStore(MemoryKV()) { now }
        val code = s.newCode()
        now += PairStore.CODE_TTL_MS + 1
        try { s.redeem(code, "late"); fail("expired code accepted") } catch (e: PairStore.BadCode) {}
    }

    @Test fun brute_force_budget_burns_the_live_code() {
        val s = PairStore(MemoryKV())
        val live = s.newCode()
        repeat(PairStore.MAX_FAILURES) { try { s.redeem("WRONG123", "x") } catch (e: PairStore.BadCode) {} }
        try { s.redeem(live, "x"); fail("code survived brute force") } catch (e: PairStore.BadCode) {}
    }

    @Test fun revoke_stops_the_token() {
        val s = PairStore(MemoryKV())
        val tok = s.redeem(s.newCode(), "t")
        s.revoke(s.clients().single().id)
        assertNull(s.lookup(tok))
    }

    @Test fun the_token_itself_is_never_stored() {
        val kv = MemoryKV()
        val s = PairStore(kv)
        val tok = s.redeem(s.newCode(), "t")
        assertFalse(kv.get("clients")!!.contains(tok))
        assertFalse(kv.get("clients")!!.contains(tok.removePrefix("dloc_")))
    }

    @Test fun lookup_counts_use_and_survives_a_restart() {
        val kv = MemoryKV()
        val tok = PairStore(kv).let { it.redeem(it.newCode(), "mac") }
        val again = PairStore(kv)
        again.lookup(tok); again.lookup(tok)
        assertEquals(2, again.clients().single().uses)
    }

    @Test fun codes_are_8_unambiguous_characters() {
        val c = PairStore(MemoryKV()).newCode()
        assertEquals(8, c.length)
        assertTrue(c.none { it in "01OIL" })
    }
}
