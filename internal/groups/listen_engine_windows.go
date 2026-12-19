package groups

// osSpeech on Windows: not built yet. Windows has a recogniser (SAPI 5.4
// dictation, and the newer WinRT one), but neither is wired in: the default
// falls to managed Whisper, which on Windows is a plain download of the
// official whisper.cpp build.
func osSpeech(func(string) string) (speechEngine, string) {
	return nil, "built-in Windows speech is not wired in yet; use Whisper (aos listen whisper install)"
}
