package com.deemwar.locationmcp.update

/**
 * Public keys the app trusts for update manifests (base64 SPKI, ECDSA P-256). The matching private keys are not in this
 * repo: ~/upipay-release-local/locationmcp-updates/ and sec (LOCATIONMCP_UPDATE_KEY_PRIMARY / _BACKUP).
 * The backup is pinned now so a lost or leaked primary can be replaced without an APK that nobody can install.
 */
object UpdateKeys {
    const val PRIMARY = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEEr/bO0mXyv7PrA0i/CvKQjmQhLJwASncstcJIlH47vIjhUpgr9NHm76NxUw6Wfe7bFzZbjN4WRVYeVDDfP/moQ=="
    const val BACKUP = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEbyP8IZ+Vxb8Xtr9wlHMeMzwM3Y5foBGnLlsq6OvtpCMWMWrwKcuhIIfwa+2cx/S9nxrkIYBAHcahlYY2KUNQng=="
    /** Pinned in debug builds only (BuildConfig.DEBUG), so tests can sign local channels. A release build never trusts it. */
    const val TEST = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEEyemoX6iahEq1Izk8XMYqB+gpw+qT0T8JIfOxAO5a7gvb0qaqeZ5e+vxBYu4OYeS9zA6OFw8h78ckDpdN0jKtA=="
}
