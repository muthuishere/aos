//go:build windows

// Command listen checks the speech recognition built into Windows that
// `aos listen --engine=os` uses (SAPI dictation over COM): it prints the
// installed recognisers, listens to the default microphone for 5 seconds and
// prints each hypothesis and the final text. When a call fails it prints the
// call's name and HRESULT and exits 1. Run listen.cmd and speak.
//
//	listen.cmd [language] [seconds]     e.g. listen.cmd en-US 8
package main

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/muthuishere/aos/internal/groups"
)

func main() {
	lang, secs := "", 5
	for _, a := range os.Args[1:] {
		if n, err := strconv.Atoi(a); err == nil && n > 0 {
			secs = n
		} else {
			lang = a
		}
	}
	fmt.Printf("aos built-in speech check (SAPI), windows/%s\n", runtime.GOARCH)
	if err := groups.SapiListenCheck(os.Stdout, lang, time.Duration(secs)*time.Second); err != nil {
		fmt.Println("FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("PASS")
}
