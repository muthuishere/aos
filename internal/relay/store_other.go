//go:build !darwin && !windows

package relay

func newPlatformStore(env func(string) string) Store {
	return NewFileStore(env)
}
