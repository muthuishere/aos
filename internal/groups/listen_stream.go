package groups

import (
	"context"
	"io"
	"math"
	"strings"
	"sync"
	"time"
)

// Streaming speech: the words appear while the person speaks, and the wait
// after they stop is one short request.
//
// The sound is cut at short pauses into segments. A finished segment is sent
// to the speech server once and its text is committed; it is never sent
// again. Only the segment still being spoken is sent again for partials, so a
// request carries at most the current phrase, however long the recording is.
// It works with any plain transcription API: no websocket, no special server.
//
// One request is in flight at a time. A partial that comes back after its
// segment was finished is dropped. A partial that already heard a whole
// segment is its text: no second request for the same sound.

const (
	segPause        = 360 * time.Millisecond // a pause this long ends a segment
	segPreRoll      = 150 * time.Millisecond // quiet kept around a segment
	segFirstPartial = 450 * time.Millisecond // speech before the first partial of a segment
	segHardCap      = 12 * time.Second       // the longest one request ever carries
	segMerge        = 25 * time.Second       // finished segments that wait are sent as one, up to this
	promptMax       = 300                    // bytes of earlier text given to the server as context
)

type promptKey struct{}

// withPrompt carries what was said before a segment to the transcription call.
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

// segSoftCap is how long a segment may grow before it is cut at the next gap
// between words: three partials' worth, so the sound sent stays about three
// times the sound recorded whatever the partial interval is.
func segSoftCap(partial time.Duration) time.Duration {
	return min(max(3*partial, 1500*time.Millisecond), 6*time.Second)
}

func framesOf(d time.Duration) int { return int(d / (frameMS * time.Millisecond)) }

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

// finish ends the open segment. speechEnd is how much of the segment a
// partial must have carried to have heard all of it (0: no partial can
// stand in for it).
func (s *speechStream) finish(pcm []byte, speechEnd int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seg := s.open
	s.open++
	s.partial = nil
	job := streamJob{seg: seg, pcm: pcm, commit: true}
	switch {
	case speechEnd > 0 && s.last.seg == seg && s.last.n >= speechEnd:
		s.commit(s.last.text) // a partial already heard all of it
	case speechEnd > 0 && s.flying != nil && !s.flying.commit && s.flying.seg == seg && len(s.flying.pcm) >= speechEnd:
		s.promote = &job // the request in flight carries all of it
	case len(s.queue) > 0 && len(s.queue[len(s.queue)-1].pcm)+len(pcm) <= listenRate*2*int(segMerge/time.Second):
		last := &s.queue[len(s.queue)-1] // the server is behind: what waits goes as one request
		last.pcm = append(last.pcm, pcm...)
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

		text, err := s.say(withPrompt(ctx, said), wavBytes(j.pcm))
		done()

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
	softCap := framesOf(segSoftCap(o.Partial)) * fb
	pauseFrames, preRoll := framesOf(segPause), framesOf(segPreRoll)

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

	// The open segment: its samples, and whether each of its frames was speech.
	var open []byte
	var loud []bool
	total, heard, still := 0, false, 0  // still: quiet frames in a row, whatever the segments
	speech, speechEnd, quiet := 0, 0, 0 // speech frames; bytes up to the last of them; quiet frames since
	nextPartial, lastSnap := 0, 0
	// drop forgets the first n frames of the open segment and counts the rest again.
	drop := func(n int) {
		open = append(open[:0], open[n*fb:]...)
		loud = append(loud[:0], loud[n:]...)
		speech, speechEnd, quiet, lastSnap = 0, 0, 0, 0
		nextPartial = math.MaxInt
		for i, l := range loud {
			if l {
				if speech == 0 {
					nextPartial = i*fb + framesOf(segFirstPartial)*fb
				}
				speech++
				speechEnd, quiet = (i+1)*fb, 0
			} else {
				quiet++
			}
		}
	}
	// cut finishes the open segment after its first n frames.
	cut := func(n, cover int) {
		st.finish(append([]byte(nil), open[:n*fb]...), cover)
		drop(n)
	}
loop:
	for {
		var ch chunk
		select {
		case <-ctx.Done():
			break loop
		case ch = <-reads:
		}
		if ch.n > 0 {
			total += ch.n
			open = append(open, frame[:ch.n]...)
			if frameRMS(frame[:ch.n]) >= speechRMS {
				if speech == 0 {
					nextPartial = len(open) - ch.n + framesOf(segFirstPartial)*fb
				}
				speech++
				speechEnd, quiet, still = len(open), 0, 0
				loud = append(loud, true)
				if speech >= minSpeechFrames {
					if !heard && o.onSpeech != nil {
						o.onSpeech()
					}
					heard = true
				}
			} else {
				quiet++
				still++
				loud = append(loud, false)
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
		case speech < minSpeechFrames:
			if quiet >= pauseFrames { // a click, not speech
				drop(len(loud) - preRoll)
			}
		case quiet >= pauseFrames, len(open) >= softCap && quiet >= 2:
			// a pause; or a gap between words once the segment is long enough
			cut(speechEnd/fb+min(quiet/2, preRoll), speechEnd)
		case len(open) >= framesOf(segHardCap)*fb:
			at := len(loud) // speech with no gap at all: cut at the last quiet frame, or here
			for i := len(loud) - 1; i >= len(loud)-100; i-- {
				if !loud[i] {
					at = i + 1
					break
				}
			}
			cut(at, 0)
		}
		// A partial: soon after a segment starts, then at the interval; only
		// when there is new speech, and not when the segment is about to be cut.
		if speech >= minSpeechFrames && len(open) >= nextPartial && speechEnd > lastSnap &&
			!(len(open) >= softCap && len(open) < softCap+partialBytes) {
			nextPartial, lastSnap = len(open)+partialBytes, len(open)
			st.wantPartial(append([]byte(nil), open...))
		}
	}
	if total == 0 {
		cancel()
		return "", errNoAudio
	}
	if speech >= minSpeechFrames {
		n := min(len(open), speechEnd+preRoll*fb)
		st.finish(append([]byte(nil), open[:n]...), speechEnd)
	}
	return st.end() // "" when nobody spoke: nothing was sent anywhere
}
