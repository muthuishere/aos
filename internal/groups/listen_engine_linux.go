package groups

// osSpeech: Linux has no speech recognition of its own.
func osSpeech(func(string) string) (speechEngine, string) {
	return nil, "no built-in speech on Linux; use Whisper"
}
