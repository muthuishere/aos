package groups

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/cli"
	showlib "github.com/muthuishere/aos/show"
)

func TestParseShowNotice(t *testing.T) {
	p, err := parseShowNotice([]string{"Run this?", "from an agent", "--code", "--out=/etc/x --json", "--button", "no=No",
		"--button=yes=Allow = once", "--needs-all=yes", "--warn=no", "--timeout=60", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	want := showlib.Notice{Title: "Run this?", Text: "from an agent", Code: "--out=/etc/x --json", NeedsAll: "yes", Timeout: time.Minute,
		Buttons: []showlib.Button{{ID: "no", Text: "No", Warn: true}, {ID: "yes", Text: "Allow = once"}}}
	if !reflect.DeepEqual(p.notice, want) || !p.json {
		t.Errorf("%+v", p.notice)
	}
	// What goes to another machine reads the same there, whatever the code looks like.
	again, err := parseShowNotice(p.args)
	if err != nil || !reflect.DeepEqual(again.notice, want) {
		t.Errorf("%v %+v", err, again)
	}
	for _, a := range p.args {
		if strings.HasPrefix(a, "--out") {
			t.Errorf("%q would be taken for a path", a)
		}
	}
	for _, bad := range [][]string{
		{}, {"a"}, {"a", "b", "c", "--button=x=X"}, {"a", "--button=x"}, {"a", "--button=x=X", "--warn=y"},
		{"a", "--button=x=X", "--code=1", "--code=2"}, {"a", "--button=x=X", "--colour=red"}, {"a", "--button=x=X", "--", "b"},
		{"a", "--button=x=X", "--handler=no-such-program-here"}, {"a", "--timeout=-3"}, {"a", "--button"},
	} {
		if _, err := parseShowNotice(bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

// showHandler is a script that writes down what it got and exits 7.
func showHandler(t *testing.T) string {
	if runtime.GOOS == "windows" {
		p := filepath.Join(t.TempDir(), "handler.cmd")
		if err := os.WriteFile(p, []byte("@echo off\r\necho [%1][%2][%3][%4] %AOS_ANSWER% %AOS_ID%\r\nfindstr after_ms\r\nexit /b 7\r\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := filepath.Join(t.TempDir(), "handler")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho \"[$1][$2][$3][$4] $AOS_ANSWER $AOS_ID\"\ncat\nexit 7\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestShowNoticeOutput(t *testing.T) {
	old := askNotice
	defer func() { askNotice = old }()
	answer := "ok"
	askNotice = func(context.Context, showlib.Notice) (showlib.Answer, error) {
		return showlib.Answer{ID: "n-1", Answer: answer, After: 2140 * time.Millisecond}, nil
	}
	run := func(args ...string) (string, int) {
		var out bytes.Buffer
		err := runShowNotice(&cli.Ctx{Stdout: &out, Stderr: &out}, append([]string{"a", "--button=ok=OK"}, args...))
		if err == nil {
			return out.String(), 0
		}
		return out.String(), exitCode(err)
	}
	if out, code := run(); out != "ok\n" || code != 0 {
		t.Errorf("%q %d", out, code)
	}
	if out, code := run("--json"); out != `{"id":"n-1","answer":"ok","after_ms":2140}`+"\n" || code != 0 {
		t.Errorf("%q %d", out, code)
	}
	handler := "--handler=" + showHandler(t)
	if out, code := run(handler, "--", "--env", "staging"); !strings.HasPrefix(out, "[--env][staging][ok][n-1] ok n-1") || !strings.Contains(out, `"after_ms":2140`) || code != 7 {
		t.Errorf("%q %d", out, code)
	}
	answer = showlib.Timeout
	if out, code := run(); out != "timeout\n" || code != exitNotFound {
		t.Errorf("%q %d", out, code)
	}
}

func TestShowNoticeForwarded(t *testing.T) {
	var out bytes.Buffer
	c := &cli.Ctx{Stdout: &out, Stderr: &out}
	var sent []string
	host := func(code int, say string) func(*cli.Ctx, []string) int {
		return func(there *cli.Ctx, args []string) int {
			sent = args
			there.Printf("%s", say)
			return code
		}
	}
	args := []string{"a", "--button=ok=OK", "--handler=" + showHandler(t), "--", "mine"}
	code := forwardShowNotice(c, args, host(0, `{"id":"n-1","answer":"ok","after_ms":5}`+"\r\n"))
	if code != 7 || !strings.HasPrefix(out.String(), "[mine][ok][n-1][] ok n-1") {
		t.Errorf("%d %q", code, out.String())
	}
	if want := []string{"a", "--button=ok=OK", "--json"}; !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %q", sent)
	}
	out.Reset()
	if code := forwardShowNotice(c, args[:2], host(exitNotFound, `{"id":"n-1","answer":"closed","after_ms":5}`)); code != exitNotFound || out.String() != "closed\n" {
		t.Errorf("%d %q", code, out.String())
	}
	out.Reset()
	if code := forwardShowNotice(c, args, host(2, "")); code != 2 || out.Len() != 0 {
		t.Errorf("%d %q", code, out.String())
	}
	if code := forwardShowNotice(c, args, host(0, "")); code != 1 {
		t.Errorf("no answer gave %d", code)
	}
}
