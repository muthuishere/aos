package show

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

// The copy of the program that shows a window is started with childEnv set to "<protocol>:<parent pid>",
// gets a request on stdin, and answers with lines that start with mark on stdout.
const (
	childEnv  = "AOS_SHOW_CHILD"
	protocol  = "1"
	mark      = "\x01aos-show "
	startWait = 15 * time.Second
)

type request struct {
	Notice *Notice `json:"notice,omitempty"`
}

type reply struct {
	Shown   bool   `json:"shown,omitempty"`
	Answer  string `json:"answer,omitempty"`
	AfterMS int64  `json:"after_ms,omitempty"`
	Error   string `json:"error,omitempty"`
}

// window is showWindow; tests put another one here.
var window = showWindow

// init turns this process into the window when Open started it. It runs before main and on the main
// thread, which is the only one AppKit works on.
func init() {
	proto, parent, ok := strings.Cut(os.Getenv(childEnv), ":")
	if !ok {
		return
	}
	os.Unsetenv(childEnv)
	if pid, err := strconv.Atoi(parent); err != nil || pid != os.Getppid() {
		return // left over in somebody's environment: not for this process
	}
	runtime.LockOSThread()
	send := func(r reply) {
		b, _ := json.Marshal(r)
		fmt.Printf("\n%s%s\n", mark, b) // on a line of its own, whatever was printed before
	}
	if proto != protocol {
		send(reply{Error: "the program was replaced by another version while it was running; start it again"})
		os.Exit(1)
	}
	debug.SetGCPercent(25) // every redraw makes a new picture
	var at time.Time
	answer, err := serve(os.Stdin, func() {
		at = time.Now()
		send(reply{Shown: true})
		// Fonts and the shadow leave several times what the window needs from here on.
		go debug.FreeOSMemory()
	})
	after := time.Since(at)
	if err != nil {
		send(reply{Error: err.Error()})
		os.Exit(1)
	}
	send(reply{Answer: answer, AfterMS: after.Milliseconds()})
	os.Exit(0)
}

func serve(in io.Reader, shown func()) (string, error) {
	r := bufio.NewReader(in)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return "", errors.New("no request")
	}
	var q request
	if err := json.Unmarshal(line, &q); err != nil || q.Notice == nil {
		return "", fmt.Errorf("a request that is not understood: %v", err)
	}
	quit := make(chan struct{})
	go func() { // the end of stdin is Close, or the end of the caller
		_, _ = io.Copy(io.Discard, r)
		close(quit)
	}()
	s, err := prepare()
	if err != nil {
		return "", err
	}
	v, err := layoutNotice(*q.Notice, s)
	if err != nil {
		return "", err
	}
	return window(v, shown, quit)
}

// start runs the copy and returns when its window is on screen.
func start(ctx context.Context, q request, on func(Answer)) (*Window, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("show: %w", err)
	}
	body, err := json.Marshal(q)
	if err != nil {
		return nil, fmt.Errorf("show: %w", err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), childEnv+"="+protocol+":"+strconv.Itoa(os.Getpid()))
	hideConsole(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("show: %w", err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("show: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("show: %w", err)
	}
	replies := make(chan reply, 4)
	go func() {
		defer close(replies)
		sc := bufio.NewScanner(out)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			if s, ok := strings.CutPrefix(sc.Text(), mark); ok {
				var r reply
				if json.Unmarshal([]byte(s), &r) == nil {
					replies <- r
				}
			}
		}
		_, _ = io.Copy(io.Discard, out)
		_ = cmd.Wait()
	}()
	go func() { _, _ = in.Write(append(body, '\n')) }()

	broke := func(r reply, open bool) error {
		if r.Error != "" {
			return fmt.Errorf("show: %s", r.Error)
		}
		if msg := strings.TrimSpace(stderr.String()); !open && msg != "" {
			return fmt.Errorf("show: the window broke: %.500s", msg)
		}
		return errors.New("show: the window broke")
	}
	kill := func() {
		in.Close()
		// It ends by itself when stdin closes; this is for one that hangs.
		t := time.AfterFunc(3*time.Second, func() { _ = cmd.Process.Kill() })
		for range replies {
		}
		t.Stop()
	}
	late := time.NewTimer(startWait)
	defer late.Stop()
	select {
	case r, open := <-replies:
		if !r.Shown {
			err := broke(r, open)
			go kill()
			return nil, err
		}
	case <-ctx.Done():
		go kill()
		return nil, ctx.Err()
	case <-late.C:
		go kill()
		return nil, errors.New("show: the window did not open in time")
	}
	raw := make([]byte, 4)
	_, _ = rand.Read(raw)
	w := &Window{id: "n-" + hex.EncodeToString(raw), shown: time.Now(), done: make(chan struct{}), on: on}
	w.stop = func() { go kill() }
	go func() {
		select {
		case r, open := <-replies:
			if r.Answer == "" {
				w.finish(Closed, broke(r, open))
				return
			}
			w.finishAt(r.Answer, time.Duration(r.AfterMS)*time.Millisecond, nil)
		case <-ctx.Done():
			w.finish(Closed, nil)
		case <-w.done:
		}
	}()
	return w, nil
}
