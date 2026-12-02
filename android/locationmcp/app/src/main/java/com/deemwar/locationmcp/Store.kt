package com.deemwar.locationmcp

import android.content.Context
import com.deemwar.locationmcp.core.KV
import com.deemwar.locationmcp.core.PairStore

object Store {
    @Volatile private var p: PairStore? = null

    fun pairs(c: Context): PairStore = p ?: synchronized(this) {
        p ?: PairStore(object : KV {
            private val sp = c.applicationContext.getSharedPreferences("pairing", Context.MODE_PRIVATE)
            override fun get(key: String) = sp.getString(key, null)
            override fun put(key: String, value: String) { sp.edit().putString(key, value).apply() }
        }).also { p = it }
    }
}
