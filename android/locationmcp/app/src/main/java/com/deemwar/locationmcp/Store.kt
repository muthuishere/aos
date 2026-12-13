package com.deemwar.locationmcp

import android.content.Context
import com.deemwar.locationmcp.core.AuditLog
import com.deemwar.locationmcp.core.CapabilityStore
import com.deemwar.locationmcp.core.KV
import com.deemwar.locationmcp.core.PairStore
import com.deemwar.locationmcp.core.RelayStore

object Store {
    @Volatile private var p: PairStore? = null
    @Volatile private var cap: CapabilityStore? = null
    @Volatile private var rel: RelayStore? = null
    private val auditLog = AuditLog()

    fun pairs(c: Context): PairStore = p ?: synchronized(this) {
        p ?: PairStore(prefsKV(c, "pairing")).also { p = it }
    }

    fun capabilities(c: Context): CapabilityStore = cap ?: synchronized(this) {
        cap ?: CapabilityStore(prefsKV(c, "capabilities")).also { cap = it }
    }

    fun relay(c: Context): RelayStore = rel ?: synchronized(this) {
        rel ?: RelayStore(prefsKV(c, "cloud_relay")).also { rel = it }
    }

    fun audit(): AuditLog = auditLog

    private fun prefsKV(c: Context, name: String) = object : KV {
        private val sp = c.applicationContext.getSharedPreferences(name, Context.MODE_PRIVATE)
        override fun get(key: String) = sp.getString(key, null)
        // Synchronous commit() ensures rotated dmrr_ refresh tokens are durably persisted before returning.
        override fun put(key: String, value: String) { sp.edit().putString(key, value).commit() }
    }
}
