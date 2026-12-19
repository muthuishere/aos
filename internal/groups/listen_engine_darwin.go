package groups

// UNTESTED: written without a Mac to compile or run it on.
//
// The built-in macOS recogniser: SFSpeechRecognizer fed by AVAudioEngine, on
// the device when the language supports it. The C side keeps the latest
// transcription; Go polls it (start, poll, stop: no callbacks into Go).
//
// macOS only lets a program ask for Speech Recognition and the microphone when
// its bundle declares NSSpeechRecognitionUsageDescription and
// NSMicrophoneUsageDescription; a program that asks without them is killed.
// So aos asks only when the program it runs in has those strings (aos started
// by an app such as Spot, or an aos packaged with an Info.plist). Otherwise
// it uses the engine only when permission is already granted, and reports
// itself unavailable so `aos listen` moves on to Whisper.
// AOS_LISTEN_OS_ASK=1 asks anyway.

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Foundation -framework Speech -framework AVFoundation
#import <Foundation/Foundation.h>
#import <Speech/Speech.h>
#import <AVFoundation/AVFoundation.h>
#include <stdlib.h>
#include <string.h>

static SFSpeechRecognizer *aosSRRec;
static AVAudioEngine *aosSREngine;
static SFSpeechAudioBufferRecognitionRequest *aosSRReq;
static SFSpeechRecognitionTask *aosSRTask;
static NSOperationQueue *aosSRQueue;
static NSLock *aosSRLock;
static NSString *aosSRText;
static NSString *aosSRErr;
static int aosSRFinal;

static char *aosSRDup(NSString *s) { return strdup(s ? [s UTF8String] : ""); }

static SFSpeechRecognizer *aosSRMake(const char *lang) {
	if (lang && lang[0]) {
		NSLocale *loc = [NSLocale localeWithLocaleIdentifier:[NSString stringWithUTF8String:lang]];
		return [[SFSpeechRecognizer alloc] initWithLocale:loc];
	}
	return [[SFSpeechRecognizer alloc] init];
}

static int aosSRCanAsk(int force) {
	if (force) return 1;
	NSDictionary *info = [[NSBundle mainBundle] infoDictionary];
	return info[@"NSSpeechRecognitionUsageDescription"] != nil && info[@"NSMicrophoneUsageDescription"] != nil;
}

// 0: can be used. 1: cannot; *msg says why. ask!=0 shows the permission
// prompts when they have not been answered yet (and waits for the answer).
static int aosSRCheck(const char *lang, int ask, int force, char **msg) {
	@autoreleasepool {
		SFSpeechRecognizer *rec = aosSRMake(lang);
		if (!rec) { *msg = strdup("macOS has no speech recognition for this language"); return 1; }
		if (![rec isAvailable]) { [rec release]; *msg = strdup("macOS speech recognition is switched off or not downloaded (System Settings > Keyboard > Dictation)"); return 1; }
		[rec release];

		SFSpeechRecognizerAuthorizationStatus st = [SFSpeechRecognizer authorizationStatus];
		AVAuthorizationStatus mic = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
		int undecided = st == SFSpeechRecognizerAuthorizationStatusNotDetermined || mic == AVAuthorizationStatusNotDetermined;
		if (undecided && !aosSRCanAsk(force)) {
			*msg = strdup("macOS has not been asked for Speech Recognition and Microphone permission, and this aos cannot ask (it runs outside an app that declares them)");
			return 1;
		}
		if (undecided && ask) {
			if (st == SFSpeechRecognizerAuthorizationStatusNotDetermined) {
				dispatch_semaphore_t sem = dispatch_semaphore_create(0);
				[SFSpeechRecognizer requestAuthorization:^(SFSpeechRecognizerAuthorizationStatus s) { dispatch_semaphore_signal(sem); }];
				dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 120 * NSEC_PER_SEC));
				st = [SFSpeechRecognizer authorizationStatus];
			}
			if (mic == AVAuthorizationStatusNotDetermined) {
				dispatch_semaphore_t sem = dispatch_semaphore_create(0);
				[AVCaptureDevice requestAccessForMediaType:AVMediaTypeAudio completionHandler:^(BOOL ok) { dispatch_semaphore_signal(sem); }];
				dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 120 * NSEC_PER_SEC));
				mic = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
			}
		}
		if (st == SFSpeechRecognizerAuthorizationStatusDenied || st == SFSpeechRecognizerAuthorizationStatusRestricted) {
			*msg = strdup("Speech Recognition is not allowed for this program (System Settings > Privacy & Security > Speech Recognition)");
			return 1;
		}
		if (mic == AVAuthorizationStatusDenied || mic == AVAuthorizationStatusRestricted) {
			*msg = strdup("the microphone is not allowed for this program (System Settings > Privacy & Security > Microphone)");
			return 1;
		}
		if (ask && (st != SFSpeechRecognizerAuthorizationStatusAuthorized || mic != AVAuthorizationStatusAuthorized)) {
			*msg = strdup("the permission question was not answered");
			return 1;
		}
		return 0;
	}
}

static void aosSRStop(void) {
	@autoreleasepool {
		if (aosSREngine) {
			[[aosSREngine inputNode] removeTapOnBus:0];
			[aosSREngine stop];
		}
		if (aosSRReq) [aosSRReq endAudio];
	}
}

// Called after the final text was read: lets go of the recogniser.
static void aosSRClose(void) {
	@autoreleasepool {
		aosSRStop();
		if (aosSRTask) { [aosSRTask cancel]; [aosSRTask release]; aosSRTask = nil; }
		if (aosSRReq) { [aosSRReq release]; aosSRReq = nil; }
		if (aosSREngine) { [aosSREngine release]; aosSREngine = nil; }
		if (aosSRRec) { [aosSRRec release]; aosSRRec = nil; }
	}
}

// 0 started; 1 failed, *msg says why.
static int aosSRStart(const char *lang, char **msg) {
	@autoreleasepool {
		if (!aosSRLock) { aosSRLock = [[NSLock alloc] init]; aosSRQueue = [[NSOperationQueue alloc] init]; }
		aosSRClose();
		[aosSRLock lock];
		[aosSRText release]; aosSRText = nil;
		[aosSRErr release]; aosSRErr = nil;
		aosSRFinal = 0;
		[aosSRLock unlock];

		aosSRRec = aosSRMake(lang);
		if (!aosSRRec || ![aosSRRec isAvailable]) { *msg = strdup("macOS speech recognition is not available"); return 1; }
		// Results arrive on our own queue: this program runs no main run loop.
		aosSRRec.queue = aosSRQueue;
		aosSRReq = [[SFSpeechAudioBufferRecognitionRequest alloc] init];
		aosSRReq.shouldReportPartialResults = YES;
		if (@available(macOS 10.15, *)) {
			if (aosSRRec.supportsOnDeviceRecognition) aosSRReq.requiresOnDeviceRecognition = YES;
		}
		aosSREngine = [[AVAudioEngine alloc] init];
		AVAudioInputNode *input = [aosSREngine inputNode];
		AVAudioFormat *fmt = [input outputFormatForBus:0];
		if (!fmt || fmt.sampleRate == 0 || fmt.channelCount == 0) { *msg = strdup("no microphone"); aosSRClose(); return 1; }
		SFSpeechAudioBufferRecognitionRequest *req = aosSRReq;
		[input installTapOnBus:0 bufferSize:1024 format:fmt block:^(AVAudioPCMBuffer *buf, AVAudioTime *when) {
			[req appendAudioPCMBuffer:buf];
		}];
		aosSRTask = [[aosSRRec recognitionTaskWithRequest:aosSRReq resultHandler:^(SFSpeechRecognitionResult *result, NSError *error) {
			[aosSRLock lock];
			if (result) {
				[aosSRText release];
				aosSRText = [result.bestTranscription.formattedString copy];
				if (result.isFinal) aosSRFinal = 1;
			}
			if (error) {
				[aosSRErr release];
				aosSRErr = [[error localizedDescription] copy];
				aosSRFinal = 1;
			}
			[aosSRLock unlock];
		}] retain];
		[aosSREngine prepare];
		NSError *err = nil;
		if (![aosSREngine startAndReturnError:&err]) {
			*msg = aosSRDup([NSString stringWithFormat:@"the microphone did not start: %@", [err localizedDescription]]);
			aosSRClose();
			return 1;
		}
		return 0;
	}
}

// Returns 1 when the recogniser has finished. *text is everything heard so
// far, *err its error ("" for none); both are for the caller to free.
static int aosSRPoll(char **text, char **err) {
	@autoreleasepool {
		[aosSRLock lock];
		*text = aosSRDup(aosSRText);
		*err = aosSRDup(aosSRErr);
		int final = aosSRFinal;
		[aosSRLock unlock];
		return final;
	}
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"
)

type darwinSpeech struct{ force bool }

var darwinSpeechBusy sync.Mutex // one recogniser at a time in this process

func darwinSpeechCheck(lang string, ask, force bool) string {
	cl := C.CString(lang)
	defer C.free(unsafe.Pointer(cl))
	var msg *C.char
	b := func(v bool) C.int {
		if v {
			return 1
		}
		return 0
	}
	if C.aosSRCheck(cl, b(ask), b(force), &msg) == 0 {
		return ""
	}
	defer C.free(unsafe.Pointer(msg))
	return C.GoString(msg)
}

// osSpeech reports the built-in recogniser without showing any prompt.
func osSpeech(env func(string) string) (speechEngine, string) {
	force := env != nil && env("AOS_LISTEN_OS_ASK") == "1"
	if why := darwinSpeechCheck("", false, force); why != "" {
		return nil, why
	}
	return darwinSpeech{force}, "macOS speech recognition (on this Mac when the language allows it)"
}

func (d darwinSpeech) Listen(ctx context.Context, o listenOpts, emit func(listenEvent)) (string, error) {
	darwinSpeechBusy.Lock()
	defer darwinSpeechBusy.Unlock()
	lang := o.Language
	if lang == "auto" {
		lang = ""
	}
	if why := darwinSpeechCheck(lang, true, d.force); why != "" {
		return "", fmt.Errorf("%w: %s", errSpeechUnavailable, why)
	}
	cl := C.CString(lang)
	defer C.free(unsafe.Pointer(cl))
	var msg *C.char
	if C.aosSRStart(cl, &msg) != 0 {
		defer C.free(unsafe.Pointer(msg))
		return "", fmt.Errorf("%w: %s", errSpeechUnavailable, C.GoString(msg))
	}
	defer C.aosSRClose()
	return runOSSession(ctx, o, osSession{
		poll: func() (string, bool, error) {
			var text, cerr *C.char
			final := C.aosSRPoll(&text, &cerr) != 0
			defer C.free(unsafe.Pointer(text))
			defer C.free(unsafe.Pointer(cerr))
			var err error
			if e := C.GoString(cerr); e != "" {
				err = errors.New(e)
			}
			return strings.TrimSpace(C.GoString(text)), final, err
		},
		stop: func() { C.aosSRStop() },
	}, emit, 100*time.Millisecond)
}
