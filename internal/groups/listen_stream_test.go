package groups

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

// The latency budget of streaming speech, measured against the old way
// (the whole recording sent again for every partial).
func TestListenStreamLatencyBudget(t *testing.T) {
	const speed, delay = 4.0, 150 * time.Millisecond
	hold := 50 * time.Millisecond // the key is let go right after the last word
	short, long := "open the report", manyWords(40)
	type res struct{ stream, old streamRun }
	out := map[string]*res{"3 words": {}, "40 words": {}}
	var wg sync.WaitGroup
	for name, phrase := range map[string]string{"3 words": short, "40 words": long} {
		wg.Add(2)
		go func() {
			defer wg.Done()
			out[name].stream = runStream(t, phrase, speed, delay, hold, listenOpts{Partial: 500 * time.Millisecond})
		}()
		go func() {
			defer wg.Done()
			out[name].old = runStream(t, phrase, speed, delay, hold, listenOpts{Partial: 500 * time.Millisecond, NoStream: true})
		}()
	}
	wg.Wait()
	for _, name := range []string{"3 words", "40 words"} {
		s, old := out[name].stream, out[name].old
		t.Logf("%-8s (%.1f s of sound, mic x%.0f, speech server %v + 40ms per second of sound): first partial %v after the first word began (old way %v); "+
			"final text %v after the key was let go (old way %v); %d requests, at most %d at once, biggest %.1f s (old way %d requests, biggest %.1f s)",
			name, s.recorded, speed, delay, s.firstPartial.Round(time.Millisecond), old.firstPartial.Round(time.Millisecond),
			s.finalWait.Round(time.Millisecond), old.finalWait.Round(time.Millisecond),
			s.m.requests, s.m.most.Load(), secs(s.m.biggest), old.m.requests, secs(old.m.biggest))
		want := simWords(map[string]string{"3 words": short, "40 words": long}[name])
		if s.text != want {
			t.Errorf("%s: final %q, want %q", name, s.text, want)
		}
		// (a) the first words: half a second of speech (at the mic's speed), one answer from the server, and some slack
		if budget := time.Duration(float64(500*time.Millisecond)/speed) + delay + 20*time.Millisecond + 100*time.Millisecond; s.firstPartial < 0 || s.firstPartial > budget {
			t.Errorf("%s: first partial after %v, budget %v", name, s.firstPartial, budget)
		}
		// (b) the final text: one answer from the server, however long the recording was
		// (the server here needs 150ms + 40ms per second of sound: a 2 s segment is 230ms)
		if budget := delay + 80*time.Millisecond + 100*time.Millisecond; s.finalWait > budget {
			t.Errorf("%s: the final text came %v after the key was let go, budget %v", name, s.finalWait, budget)
		}
		// (d) never two requests at once
		if s.m.most.Load() != 1 {
			t.Errorf("%s: %d requests in flight at once", name, s.m.most.Load())
		}
		for i, p := range s.partials {
			if !strings.HasPrefix(want, p) || i > 0 && len(p) < len(s.partials[i-1]) {
				t.Errorf("%s: partial %q is not the phrase growing", name, p)
			}
		}
	}
	if a, b := out["3 words"].stream.finalWait, out["40 words"].stream.finalWait; b > a+100*time.Millisecond {
		t.Errorf("the wait for the final text grew with the recording: %v for 3 words, %v for 40", a, b)
	}
	if b := secs(out["40 words"].stream.m.biggest); b > 6 {
		t.Errorf("one request carried %.1f s of sound", b)
	}
}

// (c) The sound sent grows with the recording, not with its square. A server
// that answers at once gets every partial, so this is the most that is sent.
func TestListenStreamSendsLinearSound(t *testing.T) {
	const speed = 20.0
	var lines []string
	for _, words := range []int{10, 40} {
		phrase := manyWords(words)
		s := runStream(t, phrase, speed, 0, 20*time.Millisecond, listenOpts{Partial: 500 * time.Millisecond})
		old := runStream(t, phrase, speed, 0, 20*time.Millisecond, listenOpts{Partial: 500 * time.Millisecond, NoStream: true})
		ratio, oldRatio := secs(s.m.sent)/s.recorded, secs(old.m.sent)/old.recorded
		lines = append(lines, fmt.Sprintf("%d words, %.1f s recorded, partial every 500ms: sent %.1f s in %d requests = %.1fx the recording (old way: %.1f s in %d requests = %.1fx)",
			words, s.recorded, secs(s.m.sent), s.m.requests, ratio, secs(old.m.sent), old.m.requests, oldRatio))
		if s.text != phrase {
			t.Errorf("final %q", s.text)
		}
		if ratio > 3.2 {
			t.Errorf("%d words: sent %.1fx the recording, budget about 3x", words, ratio)
		}
		if s.m.most.Load() != 1 {
			t.Errorf("%d requests at once", s.m.most.Load())
		}
	}
	for _, l := range lines {
		t.Log(l)
	}
}

// (e) Speech with pauses is several segments; the text is still the phrase,
// each segment is heard once, and what was said before goes along as context.
func TestListenStreamPausesMakeSegments(t *testing.T) {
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
	if strings.Join(segs, " | ") != "open slack | and reply to priya | then book a room for friday" {
		t.Fatalf("segments %q", segs)
	}
	if got := m.prompts[len(m.prompts)-1]; got != "open slack and reply to priya" {
		t.Fatalf("the last segment went with the context %q", got)
	}
	// the simulated speech server gives a piece of sound just that piece's words
	pcm := simSpeech(phrase)
	if got, ok := simTranscribe(wavBytes(pcm[len(pcm)/2&^1:])); !ok || !strings.HasSuffix(want, got) || got == want || got == "" {
		t.Fatalf("the second half of the sound gave %q", got)
	}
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
// after half a second of speech, not after the first interval.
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
	if budget := time.Duration(float64(500*time.Millisecond)/speed) + delay + 120*time.Millisecond; s.firstPartial < 0 || s.firstPartial > budget {
		t.Errorf("first partial after %v, budget %v", s.firstPartial, budget)
	}
	if s.text != phrase {
		t.Errorf("final %q", s.text)
	}
}
