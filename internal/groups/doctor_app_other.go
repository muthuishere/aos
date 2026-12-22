//go:build !darwin

package groups

// currentPermissionApp has an answer only on macOS, the one platform that
// gates screen and input access per app.
func currentPermissionApp() (permissionApp, bool) { return permissionApp{}, false }
