package com.deemwar.locationmcp

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Restarts ShareService after reboot or app upgrade when Always-On is enabled on the phone. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent?) {
        val action = intent?.action ?: return
        if (action != Intent.ACTION_BOOT_COMPLETED && action != Intent.ACTION_MY_PACKAGE_REPLACED) return
        val caps = Store.capabilities(context)
        if (!caps.alwaysOn()) return
        try {
            ShareService.start(context, minutes = 0, network = caps.alwaysOnNetwork(), fromBoot = true)
        } catch (_: Exception) {
            // Android may restrict foreground start if required permissions were revoked.
        }
    }
}
