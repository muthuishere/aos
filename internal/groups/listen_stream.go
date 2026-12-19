package groups

import (
	"context"
	"io"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Streaming speech: the words appear while the person speaks, and the final
// text is as good as the whole recording sent at once.
//
// The final text of an utterance is ONE request over all of it (the quiet
// before and after cut away), as long as it fits the window a Whisper model
// hears at once. Whisper needs the whole sentence to hear it right: short
// pieces lose words at the cuts. Only a longer utterance is split, and only
// at a real pause.
//
// Partials are for the eye only: the sound so far is sent again at the
// --partial interval, one request in flight, a late answer dropped. A partial
// that heard exactly the sound of the final text is the final text: no second
// request for the same sound.
//
// Sound with almost no speech in it is never sent, and what a model writes
// for sound that is not speech ("(upbeat music)", "[BLANK_AUDIO]") is taken out.
// It works with any plain transcription API: no websocket, no special server.

const (
	segPause        = 360 * time.Millisecond  // a real pause: a long utterance is split only here, and the words so far are asked for
	segPreRoll      = 150 * time.Millisecond  // quiet kept around the speech
	segFirstPartial = 1000 * time.Millisecond // speech before the first partial: a shorter clip is heard wrong
	segWindow       = 28 * time.Second        // the longest one request carries (a Whisper model hears 30 s at once)
	segMinPiece     = 5 * time.Second         // a long utterance is not split before this
	segKeepQuiet    = 2 * time.Second         // a longer quiet inside an utterance is not kept
	segTailSpeech   = 300 * time.Millisecond  // a last piece with less speech than this is not sent
	promptMax       = 300                     // bytes of earlier text given to the server as context
)

type promptKey struct{}

// withPrompt carries what was said before a piece to the transcription call.
func withPrompt(ctx context.Context, said string) context.Context {
	if said == "" {
		return ctx
	}
	if len(said) > promptMax {
		said = said[len(said)-promptMax:]
		if i := strings.IndexByte(said, ' '); i >= 0 {
			said = said[i+1:]
		}
	}
	return context.WithValue(ctx, promptKey{}, said)
}

func promptOf(ctx context.Context) string {
	s, _ := ctx.Value(promptKey{}).(string)
	return s
}

func framesOf(d time.Duration) int { return int(d / (frameMS * time.Millisecond)) }

// cleanSpeech takes out what a speech model writes for sound that is not
// speech: "(upbeat music)", "[BLANK_AUDIO]", "[Music]", a cut-off "(upbeat" at
// the end, and the music note. Brackets around anything but plain words (a
// phone number) stay.
func cleanSpeech(text string) string {
	text = strings.ReplaceAll(text, "♪", " ")
	var out strings.Builder
	for i := 0; i < len(text); {
		c := text[i]
		if c != '(' && c != '[' || i > 0 && text[i-1] != ' ' { // "f(x)" is not a note
			out.WriteByte(c)
			i++
			continue
		}
		closer := byte(')')
		if c == '[' {
			closer = ']'
		}
		j := i + 1
		for j < len(text) && text[j] != closer && text[j] != '(' && text[j] != '[' {
			j++
		}
		note := j > i+1 || j == len(text) // "(…)" and "(… cut off at the end"
		for _, r := range text[i+1 : j] {
			if !unicode.IsLetter(r) && r != ' ' && r != '_' && r != '-' && r != '.' && r != '\'' {
				note = false
			}
		}
		switch {
		case note && j < len(text) && text[j] == closer:
			i = j + 1
		case note && j == len(text):
			i = j
		default:
			out.WriteByte(c)
			i++
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

type streamJob struct {
	seg    int // which segment
	pcm    []byte
	commit bool // a finished segment (else a partial of the open one)
}

// speechStream turns segments into text, one request at a time.
type speechStream struct {
	say    func(context.Context, []byte) (string, error)
	emit   func(listenEvent)
	base   context.Context    // never ends with the recording: finished segments are always heard
	pctx   context.Context    // partials: ends when the recording does
	cancel context.CancelFunc // ends pctx

	mu        sync.Mutex
	wg        sync.WaitGroup
	busy      bool
	open      int         // the segment being spoken
	committed []string    // text of the finished segments, in order
	queue     []streamJob // finished segments waiting to be heard
	partial   *streamJob  // the newest partial wanted
	flying    *streamJob  // the request in flight
	stop      func()      // ends the request in flight
	promote   *streamJob  // a finished segment whose whole speech is in the partial in flight
	last      struct {    // the newest partial that came back
		seg, n int
		text   string
	}
	shown string
	err   error
}

func (s *speechStream) text(more string) string {
	all := s.committed
	if more != "" {
		all = append(all[:len(all):len(all)], more)
	}
	return strings.Join(all, " ")
}

// kick starts the worker when there is work and none runs. s.mu is held.
func (s *speechStream) kick() {
	if !s.busy {
		s.busy = true
		s.wg.Add(1)
		go s.run()
	}
}

func (s *speechStream) show(text string) {
	if text != "" && text != s.shown {
		s.shown = text
		s.emit(listenEvent{Event: "partial", Text: text})
	}
}

func (s *speechStream) commit(text string) {
	if text == "" {
		return
	}
	s.committed = append(s.committed, text)
	s.emit(listenEvent{Event: "segment", Text: text})
	s.show(s.text(""))
}

// wantPartial asks for the words of the open segment so far. An older
// partial that has not been sent yet is replaced: a slow server is never
// sent a queue of them.
func (s *speechStream) wantPartial(pcm []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partial = &streamJob{seg: s.open, pcm: pcm}
	s.kick()
}

// finish ends the open segment. whole: this is all the speech of the
// utterance so far, so a partial that carried exactly this sound is its text.
func (s *speechStream) finish(pcm []byte, whole bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seg := s.open
	s.open++
	s.partial = nil
	job := streamJob{seg: seg, pcm: pcm, commit: true}
	switch {
	case whole && s.last.seg == seg && s.last.n == len(pcm):
		s.commit(s.last.text) // a partial already heard all of it
	case whole && s.flying != nil && !s.flying.commit && s.flying.seg == seg && len(s.flying.pcm) == len(pcm):
		s.promote = &job // the request in flight carries all of it
	default:
		s.queue = append(s.queue, job)
	}
	if s.flying != nil && !s.flying.commit && s.promote == nil {
		s.stop() // a partial of a finished segment is of no use: do not wait for it
	}
	s.kick()
}

// end waits for every finished segment and gives the whole text.
func (s *speechStream) end() (string, error) {
	s.mu.Lock()
	if s.promote == nil {
		s.cancel() // a partial still in flight is of no use now
	}
	s.mu.Unlock()
	s.wg.Wait()
	s.cancel()
	if s.err != nil {
		return "", s.err
	}
	return s.text(""), nil
}

func (s *speechStream) run() {
	defer s.wg.Done()
	for {
		s.mu.Lock()
		var j streamJob
		switch {
		case len(s.queue) > 0:
			j, s.queue = s.queue[0], s.queue[1:]
		case s.partial != nil:
			j, s.partial = *s.partial, nil
		default:
			s.busy = false
			s.mu.Unlock()
			return
		}
		ctx, done := context.WithCancel(s.pctx)
		if j.commit {
			ctx, done = context.WithTimeout(s.base, 60*time.Second)
		}
		s.flying, s.stop = &j, done
		said := s.text("")
		s.mu.Unlock()

		if !j.commit {
			said = "" // a partial is the sound so far: it needs no context
		}
		text, err := s.say(withPrompt(ctx, said), wavBytes(j.pcm))
		done()
		text = cleanSpeech(text)

		s.mu.Lock()
		s.flying = nil
		if p := s.promote; p != nil && !j.commit && p.seg == j.seg {
			s.promote = nil
			if err != nil { // the partial failed: hear the segment itself, before anything later
				s.queue = append([]streamJob{*p}, s.queue...)
				s.mu.Unlock()
				continue
			}
			j.commit = true
		}
		switch {
		case j.commit && err != nil:
			if s.err == nil {
				s.err = err
			}
		case j.commit:
			s.commit(text)
		case err == nil && j.seg == s.open: // else stale: its segment is finished
			s.last.seg, s.last.n, s.last.text = j.seg, len(j.pcm), text
			s.show(s.text(text))
		}
		s.mu.Unlock()
	}
}

// listenStream is listenLoop with streaming speech: partials as the person
// speaks, and the final text. Nothing is sent when nobody spoke.
func listenStream(ctx context.Context, pcm io.Reader, o listenOpts, say func(context.Context, []byte) (string, error), emit func(listenEvent)) (string, error) {
	const fb = listenRate * 2 * frameMS / 1000 // bytes in a frame
	frame := make([]byte, fb)
	maxBytes := int(o.Max.Seconds() * listenRate * 2)
	forBytes := int(o.For.Seconds() * listenRate * 2)
	partialBytes := framesOf(o.Partial) * fb
	pauseFrames, preRoll, keepQuiet := framesOf(segPause), framesOf(segPreRoll), framesOf(segKeepQuiet)
	window, minPiece := framesOf(segWindow), framesOf(segMinPiece)

	base := context.WithoutCancel(ctx) // the stop signal that ends the recording must not end the hearing
	pctx, cancel := context.WithCancel(base)
	st := &speechStream{say: say, emit: emit, base: base, pctx: pctx, cancel: cancel}
	st.last.seg = -1

	type chunk struct {
		n   int
		err error
	}
	reads := make(chan chunk)
	quit := make(chan struct{})
	defer close(quit)
	next := make(chan struct{}, 1) // the reader fills frame again only after the loop has used it
	go func() {
		for {
			n, err := io.ReadFull(pcm, frame)
			select {
			case reads <- chunk{n, err}:
			case <-quit:
				return
			}
			if err != nil {
				return
			}
			select {
			case <-next:
			case <-quit:
				return
			}
		}
	}()

	// The open piece (the whole utterance, unless it is longer than the
	// window): its samples, and whether each of its frames was speech.
	var open []byte
	var loud []bool
	total, heard, still := 0, false, 0  // still: quiet frames in a row
	speech, speechEnd, quiet := 0, 0, 0 // speech frames in the open piece; bytes up to the last of them; quiet frames since
	pieces := 0                         // pieces of a long utterance already sent
	firstPartial, nextPartial := -1, 0  // on the clock of total
	snapLen, snapSpeech := 0, 0         // the last partial: its bytes, and the speech it had
	// drop forgets the first n frames of the open piece and counts the rest again.
	drop := func(n int) {
		open = append(open[:0], open[n*fb:]...)
		loud = append(loud[:0], loud[n:]...)
		speech, speechEnd, quiet, snapLen, snapSpeech = 0, 0, 0, 0, 0
		for i, l := range loud {
			if l {
				speech++
				speechEnd, quiet = (i+1)*fb, 0
			} else {
				quiet++
			}
		}
	}
	// ends is the open piece without the quiet after its speech.
	ends := func() int { return min(len(open), speechEnd+preRoll*fb) }
loop:
	for {
		var ch chunk
		select {
		case <-ctx.Done():
			break loop
		case ch = <-reads:
		}
		total += ch.n
		if ch.n == fb { // a last piece of a frame (under 30 ms) is not kept
			if frameRMS(frame) >= speechRMS {
				if speech == 0 && firstPartial < 0 {
					firstPartial = total + framesOf(segFirstPartial)*fb
				}
				speech++
				open, loud = append(open, frame...), append(loud, true)
				speechEnd, quiet, still = len(open), 0, 0
				if speech >= minSpeechFrames {
					if !heard && o.onSpeech != nil {
						o.onSpeech()
					}
					heard = true
				}
			} else {
				quiet++
				still++
				if speech == 0 || quiet <= keepQuiet { // a long quiet inside an utterance is not kept
					open, loud = append(open, frame...), append(loud, false)
				}
			}
		}
		if ch.err != nil {
			break
		}
		next <- struct{}{}
		switch {
		case maxBytes > 0 && total >= maxBytes:
			break loop
		case o.Until == "duration" && total >= forBytes:
			break loop
		case o.Until == "silence" && heard && time.Duration(still*frameMS)*time.Millisecond >= o.silenceFor():
			break loop
		}
		switch {
		case speech == 0:
			if len(loud) > preRoll { // quiet before anyone speaks is not kept
				drop(len(loud) - preRoll)
			}
		case speech < minSpeechFrames && pieces == 0:
			if quiet >= pauseFrames { // a click, not speech
				drop(len(loud) - preRoll)
				firstPartial = -1
			}
		case len(loud) >= window:
			// Longer than one request may carry: what was said up to the longest
			// pause is finished; speech with no gap at all is cut where it is.
			at, best := len(loud), 2
			for i := minPiece; i < len(loud); {
				j := i
				for j < len(loud) && !loud[j] {
					j++
				}
				if n := j - i; n >= best {
					at, best = i+n/2, n // the middle of the longest pause (the last of them): where a sentence ends
				}
				i = j + 1
			}
			st.finish(append([]byte(nil), open[:at*fb]...), false)
			pieces++
			drop(at)
			nextPartial = total
		}
		// A partial: after a second of speech, then at the interval when there
		// is new speech; and once at a pause, so the words catch up with the
		// speaker (and are the final text if nothing more is said).
		if partialBytes > 0 && speech >= minSpeechFrames && firstPartial >= 0 && total >= firstPartial {
			n := ends()
			if total >= nextPartial && speechEnd > snapSpeech || quiet == pauseFrames && n > snapLen {
				nextPartial, snapLen, snapSpeech = total+partialBytes, n, speechEnd
				st.wantPartial(append([]byte(nil), open[:n]...))
			}
		}
	}
	if total == 0 {
		cancel()
		return "", errNoAudio
	}
	// The last piece. After a split, a tail with almost no speech is not sent:
	// a model makes words up for it.
	if speech >= minSpeechFrames && (pieces == 0 || speech >= framesOf(segTailSpeech)) {
		st.finish(append([]byte(nil), open[:ends()]...), true)
	}
	return st.end() // "" when nobody spoke: nothing was sent anywhere
}
