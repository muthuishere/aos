package groups

import "testing"

func TestSapiSlotTable(t *testing.T) {
	// Totals and indices counted from the Vtbl structs of mingw-w64 sapi51.h.
	counts := map[string]int{
		"IUnknown": 3, "ISpNotifySource": 10, "ISpEventSource": 13, "ISpRecoContext": 31,
		"ISpProperties": 7, "ISpRecognizer": 23, "ISpGrammarBuilder": 11, "ISpRecoGrammar": 29,
		"ISpPhrase": 7, "ISpRecoResult": 14, "ISpDataKey": 15, "ISpObjectToken": 25,
		"ISpObjectTokenCategory": 21, "IEnumSpObjectTokens": 9,
	}
	if len(counts) != len(sapiIfaces) {
		t.Fatalf("table has %d interfaces, test knows %d", len(sapiIfaces), len(counts))
	}
	for _, f := range sapiIfaces {
		if got := sapiSlotCount(f.name); got != counts[f.name] {
			t.Errorf("%s has %d slots, header has %d", f.name, got, counts[f.name])
		}
		if f.parent != "" && sapiIfaceByName(f.parent) == nil {
			t.Errorf("%s: parent %s is not in the table", f.name, f.parent)
		}
		// Every method, own and inherited, has its own slot and the slots are 0..n-1.
		seen := map[int]string{}
		for g := sapiIfaceByName(f.name); g != nil; g = sapiIfaceByName(g.parent) {
			for _, m := range g.methods {
				i := sapiSlot(f.name, m)
				if prev, dup := seen[i]; dup && prev != m {
					t.Errorf("%s: slot %d is both %s and %s", f.name, i, prev, m)
				}
				seen[i] = m
			}
		}
		if len(seen) != sapiSlotCount(f.name) {
			t.Errorf("%s: %d distinct slots for %d methods", f.name, len(seen), sapiSlotCount(f.name))
		}
		if f.parent != "" && sapiSlot(f.name, f.methods[0]) != sapiSlotCount(f.parent) {
			t.Errorf("%s: first own method does not follow %s", f.name, f.parent)
		}
	}
	slots := []struct {
		iface, method string
		want          int
	}{
		{"ISpRecoContext", "SetNotifyWin32Event", 7},
		{"ISpRecoContext", "GetNotifyEventHandle", 9},
		{"ISpRecoContext", "SetInterest", 10},
		{"ISpRecoContext", "GetEvents", 11},
		{"ISpRecoContext", "CreateGrammar", 14},
		{"ISpRecognizer", "SetRecognizer", 7},
		{"ISpRecognizer", "SetInput", 9},
		{"ISpRecognizer", "CreateRecoContext", 12},
		{"ISpRecognizer", "SetRecoState", 17},
		{"ISpRecoGrammar", "LoadDictation", 20},
		{"ISpRecoGrammar", "SetDictationState", 22},
		{"ISpRecoResult", "GetText", 5},
		{"ISpObjectToken", "SetId", 15},
		{"ISpObjectToken", "OpenKey", 9},
		{"ISpObjectTokenCategory", "GetDefaultTokenId", 20},
		// The ones `aos say` already uses on real machines (say_windows.go).
		{"ISpObjectTokenCategory", "GetStringValue", 6},
		{"ISpObjectTokenCategory", "SetId", 15},
		{"ISpObjectTokenCategory", "EnumTokens", 18},
		{"IEnumSpObjectTokens", "Item", 7},
		{"IEnumSpObjectTokens", "GetCount", 8},
	}
	for _, s := range slots {
		if got := sapiSlot(s.iface, s.method); got != s.want {
			t.Errorf("%s::%s is slot %d, want %d", s.iface, s.method, got, s.want)
		}
	}
	if sapiSlot("ISpRecoResult", "Nope") != -1 {
		t.Error("an unknown method must be -1")
	}
}

func TestSapiInterest(t *testing.T) {
	// SPFEI(SPEI_RECOGNITION) | SPFEI(SPEI_HYPOTHESIS) from the header's macro.
	want := uint64(1)<<38 | uint64(1)<<39 | uint64(1)<<30 | uint64(1)<<33
	if got := sapiInterest(speiRecognition, speiHypothesis); got != want {
		t.Fatalf("interest %#x, want %#x", got, want)
	}
	if m := sapiListenInterest(); m&(1<<43) == 0 || m&(1<<34) == 0 {
		t.Fatalf("false recognition and end of stream must be asked for: %#x", m)
	}
}

func TestSapiTranscript(t *testing.T) {
	var tr sapiTranscript
	step := func(id uint16, text, want string, changed bool) {
		t.Helper()
		if got := tr.event(id, text); got != changed {
			t.Errorf("event %d %q: changed=%v, want %v", id, text, got, changed)
		}
		if tr.text() != want {
			t.Errorf("after %d %q: %q, want %q", id, text, tr.text(), want)
		}
	}
	step(speiHypothesis, "open", "open", true)
	step(speiHypothesis, "open the", "open the", true)
	step(speiHypothesis, "open the", "open the", false)
	step(speiRecognition, " Open the mail. ", "Open the mail.", true)
	step(speiHypothesis, "and", "Open the mail. and", true)
	step(speiFalseRecognition, "", "Open the mail.", true)
	step(speiRecognition, "", "Open the mail.", false)
	step(speiHypothesis, "send it", "Open the mail. send it", true)
	if tr.ended {
		t.Error("the stream has not ended")
	}
	step(speiEndSRStream, "", "Open the mail. send it", false)
	if !tr.ended {
		t.Error("end of stream was not kept")
	}
	tr.settle()
	if tr.text() != "Open the mail. send it" || tr.hyp != "" || len(tr.done) != 2 {
		t.Errorf("settle: %+v", tr)
	}
}

func TestSapiLCIDs(t *testing.T) {
	got := sapiLCIDs("409;9")
	if len(got) != 2 || got[0] != 0x409 || got[1] != 9 {
		t.Fatalf("%v", got)
	}
	if got := sapiLCIDs(" 809 ; ;zz"); len(got) != 1 || got[0] != 0x809 {
		t.Fatalf("%v", got)
	}
	if len(sapiLCIDs("")) != 0 {
		t.Fatal("empty")
	}
}

func TestSapiPickRecognizer(t *testing.T) {
	recs := []sapiRecognizer{
		{"Microsoft Speech Recognizer 8.0 for Windows (English - US)", []string{"en-US", "en"}},
		{"Microsoft Speech Recognizer 8.0 for Windows (English - UK)", []string{"en-GB"}},
		{"Microsoft Speech Recognizer 8.0 for Windows (German - Germany)", []string{"de-DE"}},
	}
	for want, idx := range map[string]int{
		"": -1, "auto": -1, "en-US": 0, "en_us": 0, "en-GB": 1, "en": 0, "EN-AU": 0,
		"de": 2, "de-AT": 2, "de-DE": 2, "ta": -1, "ta-IN": -1,
	} {
		if got := sapiPickRecognizer(want, recs); got != idx {
			t.Errorf("language %q picked %d, want %d", want, got, idx)
		}
	}
	if sapiPickRecognizer("en", nil) != -1 {
		t.Error("no recognisers")
	}
}
