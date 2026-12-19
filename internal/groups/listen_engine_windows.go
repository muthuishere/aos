package groups

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// osSpeech on Windows: SAPI 5.4 dictation (listen_sapi_windows.go), the
// recogniser that ships with desktop Windows for the languages that have one.
// It needs nothing installed and no network. It is not the newer online
// "voice typing" recogniser, so Whisper usually hears better; AOS_LISTEN_ENGINE
// chooses.

type windowsSpeech struct{}

var (
	windowsSpeechBusy  sync.Mutex // one recogniser at a time in this process
	windowsSpeechOnce  sync.Once
	windowsSpeechNames []string
	windowsSpeechErr   error
)

// osSpeech reports the built-in recogniser without opening the microphone.
func osSpeech(func(string) string) (speechEngine, string) {
	windowsSpeechOnce.Do(func() { windowsSpeechNames, windowsSpeechErr = sapiProbe() })
	if windowsSpeechErr != nil {
		return nil, "Windows speech recognition is not installed for any language on this machine (" + windowsSpeechErr.Error() + ")"
	}
	return windowsSpeech{}, "Windows speech recognition (SAPI): " + strings.Join(windowsSpeechNames, "; ")
}

func (windowsSpeech) Listen(ctx context.Context, o listenOpts, emit func(listenEvent)) (string, error) {
	windowsSpeechBusy.Lock()
	defer windowsSpeechBusy.Unlock()
	lang := o.Language
	if lang == "auto" {
		lang = ""
	}
	s, err := sapiStart(lang, nil)
	if err != nil {
		return "", fmt.Errorf("%w: %v", errSpeechUnavailable, err)
	}
	defer s.close()
	return runOSSession(ctx, o, osSession{poll: s.poll, stop: s.stop}, emit, 100*time.Millisecond)
}
