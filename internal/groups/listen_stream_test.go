package groups

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
)

// meter is a speech server that counts: requests, sound sent, how many at once.
type meter struct {
	mu       sync.Mutex
	requests int
	sent     int // bytes of sound
	biggest  int
	prompts  []string
	flying   atomic.Int32
	most     atomic.Int32
	delay    time.Duration // what every answer takes
	perSec   time.Duration // and more for each second of sound, as a real speech server
}

func (m *meter) say(ctx context.Context, wav []byte) (string, error) {
	n := m.flying.Add(1)
	defer m.flying.Add(-1)
	for {
		if most := m.most.Load(); n <= most || m.most.CompareAndSwap(most, n) {
			break
		}
	}
	m.mu.Lock()
	m.requests++
	m.sent += len(wav) - 44
	m.biggest = max(m.biggest, len(wav)-44)
	m.prompts = append(m.prompts, promptOf(ctx))
	m.mu.Unlock()
	text, ok := simTranscribe(wav)
	if !ok {
		return "", fmt.Errorf("sound with no simulated word in it was sent (%d bytes)", len(wav))
	}
	return text, simWait(ctx, m.delay+time.Duration(secs(len(wav)-44)*float64(m.perSec)))
}

func secs(pcmBytes int) float64 { return float64(pcmBytes) / (listenRate * 2) }

func manyWords(n int) string {
	pool := strings.Fields("please open the quarterly report and send a short summary to everyone on my team before lunch")
	w := make([]string, n)
	for i := range w {
		w[i] = pool[i%len(pool)]
	}
	return strings.Join(w, " ")
}

// streamRun is what one recording cost and how fast it was.
type streamRun struct {
	text         string
	partials     []string
	firstPartial time.Duration // after the first word began
	finalWait    time.Duration // after the key was let go
	recorded     float64       // seconds of sound
	m            *meter
}

// runStream says a phrase into listenLoop at speed, lets go of the key hold
// (real time) after the last word, and measures.
func runStream(t *testing.T, phrase string, speed float64, delay, hold time.Duration, o listenOpts) streamRun {
	t.Helper()
	m := &meter{delay: delay}
	if delay > 0 {
		m.perSec = 40 * time.Millisecond
	}
	mic := &simMic{Phrases: []string{phrase}, Speed: speed}
	spans, _ := simLayout(phrase)
	said := time.Duration(float64(simSpeechDuration(phrase)) / speed)
	ctx, release := context.WithCancel(context.Background())
	defer release()
	var mu sync.Mutex
	r := streamRun{m: m, firstPartial: -1}
	start := time.Now()
	firstWord := time.Duration(float64(spans[0].start) / listenRate / speed * float64(time.Second))
	emit := func(e listenEvent) {
		if e.Event != "partial" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.firstPartial < 0 {
			r.firstPartial = time.Since(start) - firstWord
		}
		r.partials = append(r.partials, e.Text)
	}
	var released time.Time
	time.AfterFunc(said+hold, func() { mu.Lock(); released = time.Now(); mu.Unlock(); release() })
	o.Until, o.Max = "signal", 10*time.Minute
	text, err := listenLoop(ctx, mic.reader(ctx), o, m.say, emit)
	done := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	r.text, r.finalWait = text, done.Sub(released)
	r.recorded = (said + hold).Seconds() * speed
	return r
}

// The budgets of streaming speech, with a speech server that takes 150 ms plus
// 40 ms per second of sound:
//
//	(a) first partial: one second of speech, then one answer
//	(b) final text: ONE answer over the whole utterance after the key is let go
//	(c) never two requests at once
//	(d) requests: no more than recording/interval + 2
//	(e) no request carries more than the window (28 s)
func TestListenStreamLatencyBudget(t *testing.T) {
	const speed, delay = 4.0, 150 * time.Millisecond
	const interval = 500 * time.Millisecond
	hold := 50 * time.Millisecond // the key is let go right after the last word
	phrases := map[string]string{"3 words": "open the report", "40 words": manyWords(40)}
	out := map[string]*streamRun{"3 words": {}, "40 words": {}}
	var wg sync.WaitGroup
	for name, phrase := range phrases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			*out[name] = runStream(t, phrase, speed, delay, hold, listenOpts{Partial: interval})
		}()
	}
	wg.Wait()
	for _, name := range []string{"3 words", "40 words"} {
		s := *out[name]
		whole := delay + time.Duration(s.recorded*float64(40*time.Millisecond)) // one answer over all of it
		t.Logf("%-8s (%.1f s of sound, mic x%.0f, speech server %v + 40ms per second of sound): first partial %v after the first word began; "+
			"final text %v after the key was let go (one answer over all of it: %v); %d requests, at most %d at once, biggest %.1f s, sent %.1f s",
			name, s.recorded, speed, delay, s.firstPartial.Round(time.Millisecond), s.finalWait.Round(time.Millisecond), whole,
			s.m.requests, s.m.most.Load(), secs(s.m.biggest), secs(s.m.sent))
		want := simWords(phrases[name])
		if s.text != want {
			t.Errorf("%s: final %q, want %q", name, s.text, want)
		}
		if name == "40 words" { // (a); 3 words are said in under a second at this speed: no partial is needed
			if budget := time.Duration(float64(segFirstPartial)/speed) + delay + 40*time.Millisecond + 120*time.Millisecond; s.firstPartial < 0 || s.firstPartial > budget {
				t.Errorf("%s: first partial after %v, budget %v", name, s.firstPartial, budget)
			}
		}
		if budget := whole + 120*time.Millisecond; s.finalWait > budget { // (b)
			t.Errorf("%s: the final text came %v after the key was let go, budget %v", name, s.finalWait, budget)
		}
		if s.m.most.Load() != 1 { // (c)
			t.Errorf("%s: %d requests in flight at once", name, s.m.most.Load())
		}
		if most := int(s.recorded/interval.Seconds()) + 2; s.m.requests > most { // (d)
			t.Errorf("%s: %d requests, budget %d", name, s.m.requests, most)
		}
		if secs(s.m.biggest) > segWindow.Seconds() { // (e)
			t.Errorf("%s: one request carried %.1f s of sound", name, secs(s.m.biggest))
		}
		for i, p := range s.partials {
			if !strings.HasPrefix(want, p) || i > 0 && len(p) < len(s.partials[i-1]) {
				t.Errorf("%s: partial %q is not the phrase growing", name, p)
			}
		}
	}
}

// The sound sent, at its most: a server that answers at once gets every
// partial. Each partial is the utterance so far, so the sound sent is about
// recording*recording/(2*interval) while the utterance fits the window; the
// number of requests stays recording/interval + 2 and none is over the window.
func TestListenStreamUploadBudget(t *testing.T) {
	const speed = 20.0
	const interval = 500 * time.Millisecond
	for _, words := range []int{10, 40} {
		phrase := manyWords(words)
		s := runStream(t, phrase, speed, 0, 20*time.Millisecond, listenOpts{Partial: interval})
		t.Logf("%d words, %.1f s recorded, partial every %v: %d requests, sent %.1f s, biggest %.1f s",
			words, s.recorded, interval, s.m.requests, secs(s.m.sent), secs(s.m.biggest))
		if s.text != phrase {
			t.Errorf("final %q", s.text)
		}
		if most := int(s.recorded/interval.Seconds()) + 2; s.m.requests > most {
			t.Errorf("%d words: %d requests, budget %d", words, s.m.requests, most)
		}
		if budget := s.recorded*s.recorded/(2*interval.Seconds()) + 2*s.recorded; secs(s.m.sent) > budget {
			t.Errorf("%d words: sent %.1f s, budget %.1f s", words, secs(s.m.sent), budget)
		}
		if s.m.most.Load() != 1 {
			t.Errorf("%d requests at once", s.m.most.Load())
		}
	}
}

// Pauses do not cut a short utterance: the final text is one request over all
// of it, with no context to go along.
func TestListenStreamPausesDoNotCutAShortUtterance(t *testing.T) {
	const phrase = "open slack ... and reply to priya ... then book a room for friday"
	want := simWords(phrase)
	m := &meter{}
	var evs []listenEvent
	text, err := listenLoop(context.Background(), bytes.NewReader(simSpeech(phrase)),
		listenOpts{Until: "silence", Max: time.Minute, Partial: time.Second}, m.say, events(&evs))
	if err != nil || text != want {
		t.Fatalf("text %q err %v", text, err)
	}
	var segs []string
	for _, e := range evs {
		if e.Event == "segment" {
			segs = append(segs, e.Text)
		}
	}
	if len(segs) != 1 || segs[0] != want {
		t.Fatalf("segments %q", segs)
	}
	for _, p := range m.prompts {
		if p != "" {
			t.Fatalf("a request went with the context %q", p)
		}
	}
	// the simulated speech server gives a piece of sound just that piece's words
	pcm := simSpeech(phrase)
	if got, ok := simTranscribe(wavBytes(pcm[len(pcm)/2&^1:])); !ok || !strings.HasSuffix(want, got) || got == want || got == "" {
		t.Fatalf("the second half of the sound gave %q", got)
	}
}

// An utterance longer than the window is split, and only at a real pause;
// with no pause at all, at a gap between words. No request is over the window.
func TestListenStreamLongUtteranceIsSplitAtPauses(t *testing.T) {
	block := manyWords(30) // about 13 s
	for name, phrase := range map[string]string{
		"pauses":    strings.Join([]string{block, block, block, block, block}, " ... "),
		"no pauses": manyWords(150),
	} {
		want := simWords(phrase)
		m := &meter{}
		var evs []listenEvent
		text, err := listenLoop(context.Background(), bytes.NewReader(simSpeech(phrase)),
			listenOpts{Until: "silence", Max: 10 * time.Minute, Partial: 2 * time.Second}, m.say, events(&evs))
		if err != nil || text != want {
			t.Fatalf("%s: err %v text %q", name, err, text)
		}
		var segs []string
		for _, e := range evs {
			if e.Event == "segment" {
				segs = append(segs, e.Text)
			}
		}
		t.Logf("%s: %.0f s of sound in %d pieces, %d requests, biggest %.1f s", name, secs(len(simSpeech(phrase))), len(segs), m.requests, secs(m.biggest))
		if len(segs) < 3 || secs(m.biggest) > segWindow.Seconds()+0.1 {
			t.Fatalf("%s: %d pieces, biggest request %.1f s", name, len(segs), secs(m.biggest))
		}
		if name == "pauses" {
			for _, sg := range segs { // every piece is whole blocks: the cuts were at the pauses
				if n := len(strings.Fields(sg)); n%30 != 0 {
					t.Fatalf("a piece of %d words: not cut at a pause", n)
				}
			}
		}
	}
}

func TestCleanSpeech(t *testing.T) {
	for in, want := range map[string]string{
		"(upbeat music)":                       "",
		"[BLANK_AUDIO]":                        "",
		"[Music]":                              "",
		"(silence)":                            "",
		" [ Silence ] ":                        "",
		"(upbeat":                              "",
		"[BLANK_":                              "",
		"♪♪":                                   "",
		"♪ la la ♪":                            "la la",
		"for your country. (upbeat":            "for your country.",
		"for your country. (upbeat music)":     "for your country.",
		"Hello [laughter] there.":              "Hello there.",
		"[Music] Open the report (applause)":   "Open the report",
		"Call (555) 123 4567":                  "Call (555) 123 4567",
		"the value f(x) is 3":                  "the value f(x) is 3",
		"an open bracket ( then 3 words":       "an open bracket ( then 3 words",
		"And so my fellow Americans, ask not.": "And so my fellow Americans, ask not.",
		"  two   spaces ":                      "two spaces",
		"":                                     "",
		"(wind blowing) [door closes] ♪ (music": "",
	} {
		if got := cleanSpeech(in); got != want {
			t.Errorf("cleanSpeech(%q) = %q, want %q", in, got, want)
		}
	}
}

// A model's words for sound that is not speech never reach the person, in
// partials or in the final text.
func TestListenStreamDropsNonSpeechNotes(t *testing.T) {
	n := 0
	say := func(ctx context.Context, wav []byte) (string, error) {
		n++
		text, _ := simTranscribe(wav)
		return text + " (upbeat", nil
	}
	var evs []listenEvent
	text, err := listenLoop(context.Background(), bytes.NewReader(simSpeech(manyWords(8))),
		listenOpts{Until: "silence", Max: time.Minute, Partial: 500 * time.Millisecond}, say, events(&evs))
	if err != nil || text != manyWords(8) {
		t.Fatalf("text %q err %v", text, err)
	}
	for _, e := range evs {
		if strings.ContainsAny(e.Text, "([") {
			t.Fatalf("event %+v", e)
		}
	}
}

// Against a real speech server, only when asked:
//
//	AOS_TEST_STT_URL=http://127.0.0.1:8178/v1 AOS_TEST_STT_WAV=/path/jfk.wav go test ./internal/groups/ -run RealServer -v
//
// The recording (16 kHz mono WAV) goes through the simulated microphone at
// real speed. The streamed final text must have the words of the whole file
// sent at once, and no partial may carry a note for sound that is not speech.
func TestListenStreamRealServer(t *testing.T) {
	base, file := os.Getenv("AOS_TEST_STT_URL"), os.Getenv("AOS_TEST_STT_WAV")
	if base == "" || file == "" {
		t.Skip("set AOS_TEST_STT_URL (…/v1) and AOS_TEST_STT_WAV (a 16 kHz mono WAV of speech) to run against a real speech server")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	pcm, err := wavToPCM(raw)
	if err != nil {
		t.Fatal(err)
	}
	o := listenOpts{BaseURL: base, Model: "whisper-1", Until: "silence", Max: 5 * time.Minute, Partial: 500 * time.Millisecond}
	if m := os.Getenv("AOS_TEST_STT_MODEL"); m != "" {
		o.Model = m
	}
	requests := 0
	say := func(ctx context.Context, wav []byte) (string, error) {
		requests++
		return transcribe(ctx, http.DefaultClient, o, wav)
	}
	want, err := say(context.Background(), wavBytes(pcm))
	if err != nil {
		t.Fatal(err)
	}
	requests = 0
	mic := &simMic{PCM: append(pcm, hush(2*time.Second)...), Speed: 1}
	var evs []listenEvent
	start := time.Now()
	got, err := listenLoop(context.Background(), mic.reader(context.Background()), o, say, events(&evs))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%.1f s of sound, %d requests, final after %v: %q", secs(len(pcm)), requests, time.Since(start).Round(time.Millisecond), got)
	for _, e := range evs {
		if e.Event == "partial" {
			t.Logf("partial %q", e.Text)
		}
		if strings.ContainsAny(e.Text, "([♪") {
			t.Errorf("a note for sound that is not speech got through: %q", e.Text)
		}
	}
	if got != want {
		t.Logf("not the same letter for letter (a small model writes a comma or not as the quiet at the end changes):\nstreamed   %q\nwhole file %q", got, want)
	}
	if words(got) != words(want) {
		t.Errorf("streamed %q\nwhole file %q", got, want)
	}
}

// words is a text's words alone: no capitals, no punctuation.
func words(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\''
	}), " ")
}

func TestListenStreamSilenceAndClicksSendNothing(t *testing.T) {
	h := &heard{}
	o := listenOpts{Until: "silence", Max: time.Minute, Partial: 300 * time.Millisecond}
	audio := append(append(hush(time.Second), tone(60*time.Millisecond)...), hush(2*time.Second)...)
	text, err := listenLoop(context.Background(), bytes.NewReader(audio), o, h.say("x"), func(listenEvent) {})
	if err != nil || text != "" || h.calls != 0 {
		t.Fatalf("text %q err %v calls %d: nobody spoke, so nothing may be sent", text, err, h.calls)
	}
	if _, err := listenLoop(context.Background(), bytes.NewReader(nil), o, h.say("x"), func(listenEvent) {}); err != errNoAudio {
		t.Fatalf("no samples at all should be errNoAudio, got %v", err)
	}
	// --until=silence still ends at the pause, and the long quiet is not sent
	audio = append(append(hush(3*time.Second), tone(time.Second)...), hush(1500*time.Millisecond)...)
	audio = append(audio, tone(5*time.Second)...)
	text, err = listenLoop(context.Background(), bytes.NewReader(audio), o, h.say("hello"), func(listenEvent) {})
	if err != nil || text != "hello" {
		t.Fatalf("text %q err %v", text, err)
	}
	for _, b := range h.bytes {
		if secs(b-44) > 1.5 {
			t.Fatalf("a request carried %.2f s for 1 s of speech", secs(b-44))
		}
	}
}

func TestListenStreamAFailedSegmentIsAnError(t *testing.T) {
	say := func(ctx context.Context, wav []byte) (string, error) { return "", fmt.Errorf("server down") }
	_, err := listenLoop(context.Background(), bytes.NewReader(simSpeech("hello there")), listenOpts{Until: "silence", Max: time.Minute, Partial: time.Second}, say, func(listenEvent) {})
	if err == nil || !strings.Contains(err.Error(), "server down") {
		t.Fatalf("err %v", err)
	}
}

func TestSimDelayAndPartialFlags(t *testing.T) {
	if d, err := simDelay(simEnv("AOS_SIM_STT_DELAY", "150ms")); err != nil || d != 150*time.Millisecond {
		t.Fatalf("%v %v", d, err)
	}
	if _, err := simDelay(simEnv("AOS_SIM_STT_DELAY", "slow")); err == nil {
		t.Fatal("a bad delay was accepted")
	}
}

// The talk shortcut asks for the words every 1.5 s. The first ones still come
// after a second of speech, not after the first interval.
func TestListenStreamFirstWordsDoNotWaitForTheInterval(t *testing.T) {
	const speed, delay = 4.0, 150 * time.Millisecond
	phrase := manyWords(12)
	var s, old streamRun
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		s = runStream(t, phrase, speed, delay, 50*time.Millisecond, listenOpts{Partial: 1500 * time.Millisecond})
	}()
	go func() {
		defer wg.Done()
		old = runStream(t, phrase, speed, delay, 50*time.Millisecond, listenOpts{Partial: 1500 * time.Millisecond, NoStream: true})
	}()
	wg.Wait()
	t.Logf("12 words, partial every 1.5 s, mic x%.0f: first partial %v after the first word began (old way %v); final text %v after the key was let go (old way %v)",
		speed, s.firstPartial.Round(time.Millisecond), old.firstPartial.Round(time.Millisecond), s.finalWait.Round(time.Millisecond), old.finalWait.Round(time.Millisecond))
	if budget := time.Duration(float64(segFirstPartial)/speed) + delay + 40*time.Millisecond + 120*time.Millisecond; s.firstPartial < 0 || s.firstPartial > budget {
		t.Errorf("first partial after %v, budget %v", s.firstPartial, budget)
	}
	if s.text != phrase {
		t.Errorf("final %q", s.text)
	}
}
