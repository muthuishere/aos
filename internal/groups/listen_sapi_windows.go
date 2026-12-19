package groups

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The built-in Windows recogniser: SAPI 5.4 dictation over COM, with the COM
// plumbing of `aos say` (say_windows.go: sapiCall, sapiCreate, withCOM, the
// token category helpers). No helper process. An in-process
// recogniser reads the default microphone itself; its events (hypothesis,
// recognition) arrive through a Win32 event that one locked thread waits on.
// The slot numbers and constants are in listen_sapi.go.

var (
	clsidSpInprocRecognizer = windows.GUID{Data1: 0x41B89B6B, Data2: 0x9399, Data3: 0x11D2, Data4: [8]byte{0x96, 0x23, 0x00, 0xC0, 0x4F, 0x8E, 0xE6, 0x28}}
	iidISpRecognizer        = windows.GUID{Data1: 0xC2B5F241, Data2: 0xDAA0, Data3: 0x4507, Data4: [8]byte{0x9E, 0x16, 0x5A, 0x1E, 0xAA, 0x2B, 0x7A, 0x5C}}
	clsidSpObjectToken      = windows.GUID{Data1: 0xEF411752, Data2: 0x3736, Data3: 0x4CB4, Data4: [8]byte{0x9C, 0x8C, 0x8E, 0xF4, 0xCC, 0xB5, 0x8E, 0xFE}}
	iidISpObjectToken       = windows.GUID{Data1: 0x14056589, Data2: 0xE16C, Data3: 0x11D2, Data4: [8]byte{0xBB, 0x90, 0x00, 0xC0, 0x4F, 0x8E, 0xE6, 0xC0}}
	clsidSpMMAudioIn        = windows.GUID{Data1: 0xCF3D2E50, Data2: 0x53F2, Data3: 0x11D2, Data4: [8]byte{0x96, 0x0C, 0x00, 0xC0, 0x4F, 0x8E, 0xE6, 0x28}}
	iidIUnknown             = windows.GUID{Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}

	sapiUser32      = windows.NewLazySystemDLL("user32.dll")
	sapiPeekMessage = sapiUser32.NewProc("PeekMessageW")
	sapiTranslate   = sapiUser32.NewProc("TranslateMessage")
	sapiDispatch    = sapiUser32.NewProc("DispatchMessageW")
)

// sapiEvent is SPEVENT. lParam is an ISpRecoResult for hypothesis and
// recognition events.
type sapiEvent struct {
	id, lParamType uint16
	stream         uint32
	offset         uint64
	wParam, lParam uintptr
}

type sapiMsg struct {
	hwnd           uintptr
	message        uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
}

// sapiU64 is a ULONGLONG argument: one machine word on 64-bit Windows, two
// (low, high) on 32-bit.
func sapiU64(v uint64) []uintptr {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		return []uintptr{uintptr(v)}
	}
	return []uintptr{uintptr(uint32(v)), uintptr(uint32(v >> 32))}
}

// sapiRecognizerTokens lists the installed recognisers; the caller releases
// the tokens.
func sapiRecognizerTokens() ([]sapiToken, []sapiRecognizer, error) {
	toks, err := sapiTokens(sapiCatRecognizer, "sapi")
	if err != nil {
		return nil, nil, err
	}
	recs := make([]sapiRecognizer, len(toks))
	attrName := utf16p("Attributes")
	for i, t := range toks {
		recs[i].Name = t.voice.Name
		var attrs uintptr
		if hr := sapiCall(t.ptr, dkOpenKey, uintptr(unsafe.Pointer(attrName)), uintptr(unsafe.Pointer(&attrs))); sapiFailed(hr) || attrs == 0 {
			continue
		}
		for _, lcid := range sapiLCIDs(dataKeyString(attrs, "Language")) {
			buf := make([]uint16, 85)
			if n, _, _ := sapiLCIDToLocale.Call(uintptr(lcid), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0); n != 0 {
				recs[i].Langs = append(recs[i].Langs, windows.UTF16ToString(buf))
			}
		}
		sapiRelease(attrs)
	}
	runtime.KeepAlive(attrName)
	return toks, recs, nil
}

// sapiDefaultAudioIn is the object token of the default microphone
// (what SpGetDefaultTokenFromCategoryId does).
func sapiDefaultAudioIn() (uintptr, error) {
	cat, err := sapiCreate(&clsidSpObjectTokenCategory, &iidISpObjectTokenCategory, "SpObjectTokenCategory")
	if err != nil {
		return 0, err
	}
	defer sapiRelease(cat)
	catID := utf16p(sapiCatAudioIn)
	hr := sapiCall(cat, catSetID, uintptr(unsafe.Pointer(catID)), 0)
	runtime.KeepAlive(catID)
	if sapiFailed(hr) {
		return 0, sapiErr("ISpObjectTokenCategory::SetId(AudioInput)", hr)
	}
	var idPtr uintptr
	if hr := sapiCall(cat, slotCatGetDefaultTokenID, uintptr(unsafe.Pointer(&idPtr))); sapiFailed(hr) || idPtr == 0 {
		return 0, sapiErr("ISpObjectTokenCategory::GetDefaultTokenId(AudioInput)", hr)
	}
	defer sapiCoTaskFree.Call(idPtr)
	tok, err := sapiCreate(&clsidSpObjectToken, &iidISpObjectToken, "SpObjectToken")
	if err != nil {
		return 0, err
	}
	if hr := sapiCall(tok, slotTokenSetID, 0, idPtr, 0); sapiFailed(hr) {
		sapiRelease(tok)
		return 0, sapiErr("ISpObjectToken::SetId(default microphone)", hr)
	}
	return tok, nil
}

// sapiReco is an open recogniser listening for dictation.
type sapiReco struct {
	rec, ctx, grammar uintptr
	event             windows.Handle // owned by the context: not closed here
	name              string         // the recogniser chosen by language, "" for the default
}

func (r *sapiReco) close() {
	if r.grammar != 0 {
		sapiCall(r.grammar, slotGramSetDictationState, sprsInactive)
	}
	sapiRelease(r.grammar)
	sapiRelease(r.ctx)
	sapiRelease(r.rec)
	*r = sapiReco{}
}

// sapiOpen creates the recogniser for a language ("" = the default one), gives
// it the default microphone and starts dictation. Each error names the call
// that failed and its HRESULT.
func sapiOpen(lang string) (*sapiReco, error) {
	r := &sapiReco{}
	var err error
	if r.rec, err = sapiCreate(&clsidSpInprocRecognizer, &iidISpRecognizer, "SpInprocRecognizer"); err != nil {
		return nil, err
	}
	fail := func(what string, hr uintptr) (*sapiReco, error) {
		r.close()
		return nil, sapiErr(what, hr)
	}
	if toks, recs, terr := sapiRecognizerTokens(); terr == nil {
		if i := sapiPickRecognizer(lang, recs); i >= 0 {
			hr := sapiCall(r.rec, slotRecSetRecognizer, toks[i].ptr)
			if sapiFailed(hr) {
				releaseTokens(toks)
				return fail("ISpRecognizer::SetRecognizer("+recs[i].Name+")", hr)
			}
			r.name = recs[i].Name
		}
		releaseTokens(toks)
	}

	// The microphone: the default audio input token; when there is none, a
	// plain SpMMAudioIn object (the default wave-in device).
	mic, micErr := sapiDefaultAudioIn()
	hr := uintptr(0x80004005) // E_FAIL until a SetInput ran
	if micErr == nil {
		hr = sapiCall(r.rec, slotRecSetInput, mic, 1)
		sapiRelease(mic)
	}
	if sapiFailed(hr) {
		obj, cerr := sapiCreate(&clsidSpMMAudioIn, &iidIUnknown, "SpMMAudioIn")
		if cerr != nil {
			r.close()
			if micErr != nil {
				return nil, micErr
			}
			return nil, sapiErr("ISpRecognizer::SetInput(default microphone)", hr)
		}
		hr = sapiCall(r.rec, slotRecSetInput, obj, 1)
		sapiRelease(obj)
		if sapiFailed(hr) {
			return fail("ISpRecognizer::SetInput(SpMMAudioIn)", hr)
		}
	}

	if hr := sapiCall(r.rec, slotRecCreateRecoContext, uintptr(unsafe.Pointer(&r.ctx))); sapiFailed(hr) || r.ctx == 0 {
		return fail("ISpRecognizer::CreateRecoContext", hr)
	}
	if hr := sapiCall(r.ctx, slotCtxSetNotifyWin32Event); sapiFailed(hr) {
		return fail("ISpRecoContext::SetNotifyWin32Event", hr)
	}
	interest := sapiU64(sapiListenInterest())
	if hr := sapiCall(r.ctx, slotCtxSetInterest, append(append([]uintptr(nil), interest...), interest...)...); sapiFailed(hr) {
		return fail("ISpRecoContext::SetInterest", hr)
	}
	if hr := sapiCall(r.ctx, slotCtxCreateGrammar, append(sapiU64(0), uintptr(unsafe.Pointer(&r.grammar)))...); sapiFailed(hr) || r.grammar == 0 {
		return fail("ISpRecoContext::CreateGrammar", hr)
	}
	if hr := sapiCall(r.grammar, slotGramLoadDictation, 0, sploStatic); sapiFailed(hr) {
		return fail("ISpRecoGrammar::LoadDictation", hr)
	}
	if hr := sapiCall(r.grammar, slotGramSetDictationState, sprsActive); sapiFailed(hr) {
		return fail("ISpRecoGrammar::SetDictationState(active)", hr)
	}
	h := sapiCall(r.ctx, slotCtxGetNotifyEventHandle)
	if h == 0 || h == ^uintptr(0) {
		return fail("ISpRecoContext::GetNotifyEventHandle", 0x80004005)
	}
	r.event = windows.Handle(h)
	return r, nil
}

// resultText is the whole phrase of an ISpRecoResult.
func sapiResultText(result uintptr) string {
	if result == 0 {
		return ""
	}
	var text uintptr
	hr := sapiCall(result, slotResultGetText, spGetWholePhrase, spGetWholePhrase, 1, uintptr(unsafe.Pointer(&text)), 0)
	if sapiFailed(hr) || text == 0 {
		return ""
	}
	defer sapiCoTaskFree.Call(text)
	return windows.UTF16PtrToString((*uint16)(sapiPtr(text)))
}

// drain takes every queued event and gives each to fn.
func (r *sapiReco) drain(fn func(id uint16, text string)) {
	for {
		var ev sapiEvent
		var n uint32
		hr := sapiCall(r.ctx, slotCtxGetEvents, 1, uintptr(unsafe.Pointer(&ev)), uintptr(unsafe.Pointer(&n)))
		if sapiFailed(hr) || n == 0 {
			return
		}
		text := ""
		if (ev.id == speiHypothesis || ev.id == speiRecognition) && ev.lParamType == spetIsObject {
			text = sapiResultText(ev.lParam)
		}
		// What SpClearEvent does: the event owns what its lParam points at.
		if ev.lParam != 0 {
			switch ev.lParamType {
			case spetIsToken, spetIsObject:
				sapiRelease(ev.lParam)
			case spetIsPointer, spetIsString:
				sapiCoTaskFree.Call(ev.lParam)
			}
		}
		fn(ev.id, text)
	}
}

// wait blocks until the recogniser has events or d passed; window messages of
// this thread (COM uses them in an apartment) are passed on meanwhile.
func (r *sapiReco) wait(d time.Duration) {
	var m sapiMsg
	for {
		got, _, _ := sapiPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1 /* PM_REMOVE */)
		if got == 0 {
			break
		}
		sapiTranslate.Call(uintptr(unsafe.Pointer(&m)))
		sapiDispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
	_, _ = windows.WaitForSingleObject(r.event, uint32(d/time.Millisecond))
}

// sapiSession is a recogniser running on its own thread. poll and stop are
// what runOSSession needs; they may be called from any goroutine.
type sapiSession struct {
	mu       sync.Mutex
	tr       sapiTranscript
	final    bool
	stopCh   chan struct{}
	stopOnce sync.Once
	done     chan struct{}
	name     string
	onEvent  func(id uint16, text string) // the live check prints these
}

// sapiStart opens the recogniser and starts listening. The error, if any, is
// the one from sapiOpen.
func sapiStart(lang string, onEvent func(id uint16, text string)) (*sapiSession, error) {
	s := &sapiSession{stopCh: make(chan struct{}), done: make(chan struct{}), onEvent: onEvent}
	ready := make(chan error, 1)
	go func() {
		defer close(s.done)
		_ = withCOM(func() error {
			r, err := sapiOpen(lang)
			if err != nil {
				ready <- err
				return nil
			}
			defer r.close()
			s.name = r.name
			ready <- nil
			s.run(r)
			return nil
		})
	}()
	if err := <-ready; err != nil {
		<-s.done
		return nil, err
	}
	return s, nil
}

func (s *sapiSession) take(id uint16, text string) {
	s.mu.Lock()
	s.tr.event(id, text)
	s.mu.Unlock()
	if s.onEvent != nil {
		s.onEvent(id, text)
	}
}

func (s *sapiSession) run(r *sapiReco) {
	defer func() {
		s.mu.Lock()
		s.tr.settle()
		s.final = true
		s.mu.Unlock()
	}()
	for {
		select {
		case <-s.stopCh:
			// No more audio: the recogniser finishes what it has buffered and
			// reports the last phrase.
			sapiCall(r.rec, slotRecSetRecoState, sprstInactive)
			deadline := time.Now().Add(700 * time.Millisecond)
			for {
				r.drain(s.take)
				s.mu.Lock()
				pending := s.tr.hyp != ""
				s.mu.Unlock()
				if !pending || time.Now().After(deadline) {
					return
				}
				r.wait(50 * time.Millisecond)
			}
		default:
		}
		r.wait(50 * time.Millisecond)
		r.drain(s.take)
		s.mu.Lock()
		ended := s.tr.ended
		s.mu.Unlock()
		if ended {
			return // the microphone went away
		}
	}
}

func (s *sapiSession) poll() (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tr.text(), s.final, nil
}

func (s *sapiSession) stop() { s.stopOnce.Do(func() { close(s.stopCh) }) }

// close stops and waits for the recogniser's thread to let go of everything.
func (s *sapiSession) close() {
	s.stop()
	<-s.done
}

// sapiProbe: can a recogniser be created at all? It opens no microphone.
func sapiProbe() (names []string, err error) {
	cerr := withCOM(func() error {
		rec, e := sapiCreate(&clsidSpInprocRecognizer, &iidISpRecognizer, "SpInprocRecognizer")
		if e != nil {
			return e
		}
		sapiRelease(rec)
		toks, recs, e := sapiRecognizerTokens()
		if e != nil {
			return e
		}
		releaseTokens(toks)
		for _, r := range recs {
			names = append(names, r.Name)
		}
		return nil
	})
	if cerr != nil {
		return nil, cerr
	}
	if len(names) == 0 {
		return nil, errors.New("no speech recogniser is installed")
	}
	return names, nil
}

// SapiListenCheck is the live check behind test/windows/listen.cmd: it lists
// the installed recognisers, listens to the default microphone for d and
// prints every event and the final text. Its error names the call that failed
// and the HRESULT.
func SapiListenCheck(w io.Writer, lang string, d time.Duration) error {
	var recs []sapiRecognizer
	err := withCOM(func() error {
		toks, r, e := sapiRecognizerTokens()
		if e != nil {
			return e
		}
		releaseTokens(toks)
		recs = r
		return nil
	})
	if err != nil {
		return fmt.Errorf("listing recognisers: %w", err)
	}
	fmt.Fprintf(w, "installed recognisers: %d\n", len(recs))
	for _, r := range recs {
		fmt.Fprintf(w, "  %s [%s]\n", r.Name, strings.Join(r.Langs, ", "))
	}
	if i := sapiPickRecognizer(lang, recs); lang != "" && i < 0 {
		fmt.Fprintf(w, "no recogniser for language %q: the default one is used\n", lang)
	}
	start := time.Now()
	var mu sync.Mutex
	kinds := map[uint16]string{speiHypothesis: "hypothesis", speiRecognition: "recognition", speiFalseRecognition: "false recognition", speiEndSRStream: "end of stream"}
	counts := map[uint16]int{}
	s, err := sapiStart(lang, func(id uint16, text string) {
		mu.Lock()
		defer mu.Unlock()
		counts[id]++
		fmt.Fprintf(w, "  %5.2fs %-17s %q\n", time.Since(start).Seconds(), kinds[id], text)
	})
	if err != nil {
		return err
	}
	chosen := s.name
	if chosen == "" {
		chosen = "the default recogniser"
	}
	fmt.Fprintf(w, "started in %d ms with %s; speak now (%s)\n", time.Since(start).Milliseconds(), chosen, d)
	time.Sleep(d)
	stopAt := time.Now()
	s.close()
	text, _, _ := s.poll()
	mu.Lock()
	defer mu.Unlock()
	fmt.Fprintf(w, "stopped in %d ms; events: %d hypothesis, %d recognition, %d false recognition\n",
		time.Since(stopAt).Milliseconds(), counts[speiHypothesis], counts[speiRecognition], counts[speiFalseRecognition])
	fmt.Fprintf(w, "final text: %q\n", text)
	if text == "" {
		return errors.New("every call succeeded but nothing was heard (was anything said? is the microphone the default recording device and allowed for desktop apps?)")
	}
	return nil
}
