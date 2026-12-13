//go:build windows

// Command edge checks that aos drives a background browser without ever
// taking focus: a local page in Edge (or Chrome: edge.cmd chrome) with a
// throwaway profile, driven by aos.exe while real key presses stream into the
// window in front. A step passes only when the page received the action (the
// page reports its own events over HTTP), the foreground never changed, and
// every key press reached the front window. Run edge.cmd with aos.exe next to
// it.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/muthuishere/aos/internal/engine"
	h "github.com/muthuishere/aos/test/windows/harness"
)

const page = `<!doctype html><title>TITLE</title><body>
<h1>aos edge test</h1>
<label>Message <input id=msg aria-label=Message></label>
<textarea id=ta aria-label=Notes>old notes</textarea>
<button id=send>Send</button> <p id=out>nothing sent</p>
<div id=ed contenteditable role=textbox aria-label=Editor style="border:1px solid;height:40px"></div>
<form id=f><input id=q aria-label=Search></form>
<label><input type=checkbox id=cb aria-label=Agree>agree</label>
<script>
const say=m=>fetch('/ev',{method:'POST',body:m});
send.onclick=e=>{out.textContent='sent: '+msg.value;say('click '+msg.value+' trusted='+e.isTrusted+' on '+location.pathname)};
cb.onchange=()=>say('agree '+cb.checked);
ta.oninput=()=>say('notes '+ta.value);
ed.oninput=()=>say('editor '+ed.textContent);
f.onsubmit=e=>{e.preventDefault();say('submit '+q.value)};
say('loaded '+location.pathname+location.search);
addEventListener('pagehide',()=>navigator.sendBeacon('/ev','bye '+location.pathname+location.search));
</script>`

type result struct {
	Step, Result, Report string
	Landed, Undisturbed  bool
}

func verdict(step string, landed bool, report string) result {
	r := result{Step: step, Report: strings.TrimSpace(report), Landed: landed, Undisturbed: true, Result: "PASS"}
	if !landed {
		r.Result = "FAIL"
	}
	fmt.Printf("[%s] %s\n    %s\n", r.Result, step, r.Report)
	return r
}

// idsOf lists the ids of the tabs with exactly this title.
func idsOf(title, app string) (ids []string) {
	out, _ := h.Aos("tab", "list", "--app="+app)
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); strings.HasSuffix(line, "  "+title) {
			ids = append(ids, strings.Fields(strings.TrimPrefix(line, "* "))[0])
		}
	}
	return ids
}

// startBehind opens a browser window the way `tab open` does when there is no
// window to put a tab in. Called directly, because the command would use the
// person's own profile.
func startBehind(args []string) {
	ids, err := engine.StartBrowserBehind(args[0], args[1:])
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	fmt.Println(strings.Join(ids, " "))
}

func main() {
	if len(os.Args) > 2 && os.Args[1] == "start-behind" {
		startBehind(os.Args[2:])
		return
	}
	h.BePerson()
	h.Setup("edge")
	if !h.AwaitIdle(20*time.Second, 3*time.Minute) {
		fmt.Println("someone is using this desktop; try again later")
		os.Exit(2)
	}
	browser, app := filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"), "msedge"
	if len(os.Args) > 1 && os.Args[1] == "chrome" {
		browser, app = filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"), "chrome"
	}
	tag := h.Tag("edge")

	var mu sync.Mutex
	var events []string
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	go func() {
		_ = http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ev" {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				events = append(events, string(b))
				mu.Unlock()
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if r.URL.Path == "/long" {
				defer io.WriteString(w, `<button role=tab>drawn by the page</button>`+strings.Repeat("<p>some <a href=#>link</a> text", 3000))
			}
			_, _ = io.WriteString(w, strings.Replace(page, "TITLE", tag+strings.ReplaceAll(r.URL.Path, "/", " "), 1))
		}))
	}()
	base := "http://" + ln.Addr().String() + "/"
	saw := func(want string) bool {
		for i := 0; i < 20; i++ {
			mu.Lock()
			all := strings.Join(events, "\n") + "\n"
			mu.Unlock()
			if strings.Contains(all, want) {
				return true
			}
			time.Sleep(100 * time.Millisecond)
		}
		return false
	}

	profile := filepath.Join(os.TempDir(), tag)
	person := h.NewPerson("person " + tag)
	self, _ := os.Executable()

	var results []result
	run := func(name string, want func(out string, code int) bool, program string, args ...string) string {
		var out string
		var code int
		ok, report := person.Undisturbed(func() {
			if person.Reading {
				// As from a terminal in front: nothing but aos keeps the
				// browser from coming forward then.
				out, code = person.Starts(append([]string{program}, args...)...)
			} else {
				out, code = h.Run(program, args...)
			}
		})
		r := result{Step: name, Landed: want(out, code), Undisturbed: ok, Report: report}
		r.Result = map[bool]string{true: "PASS", false: "FAIL"}[r.Landed && r.Undisturbed]
		results = append(results, r)
		if r.Result != "PASS" {
			again, _ := h.Aos("tab", "list")
			fmt.Printf("    tabs now: %s\n", strings.ReplaceAll(again, "\n", " | "))
			mu.Lock()
			fmt.Printf("    page events: %q\n", events[max(0, len(events)-6):])
			mu.Unlock()
			person.Front() // so one step that took the front does not fail the rest
		}
		fmt.Printf("[%s] %s  landed=%v undisturbed=%v (%s) exit=%d\n    %s\n", r.Result, name, r.Landed, r.Undisturbed, report, code,
			strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(out), "\r", ""), "\n", " | "))
		return out
	}
	step := func(name string, want func(out string, code int) bool, args ...string) string {
		return run(name, want, h.AOS, args...)
	}
	has := func(s string) func(string, int) bool {
		return func(out string, code int) bool { return code == 0 && strings.Contains(out, s) }
	}
	event := func(s string) func(string, int) bool {
		return func(_ string, code int) bool { return code == 0 && saw(s) }
	}
	tab := func(verb string, more ...string) []string {
		return append([]string{"tab", verb, "--title=" + tag + " first"}, more...)
	}

	// The browser starts, and later opens windows, behind the person's window.
	window := func(name, path string) (mine h.Window) {
		out := run(name, event("loaded /"+path+"\n"), self, "start-behind", browser, "--user-data-dir="+profile, "--no-first-run",
			"--no-default-browser-check", "--window-position=80,80", "--window-size=900,700", "--new-window", "--", base+path)
		for _, w := range h.Find("*"+tag+" "+path+"*", "") {
			if w.ID == strings.TrimSpace(out) {
				mine = w
			}
		}
		return mine
	}
	person.Reading = true
	if !person.Front() {
		fmt.Println("the person's window did not come to the front; nothing to measure")
		os.Exit(1)
	}
	mine := window("nobody typing: start the browser", "first")
	if mine.ID == "" {
		fmt.Println("the test browser did not open")
		os.Exit(1)
	}
	app = mine.App
	// The person may have this browser open too: tabs go into the test's own
	// window, and only the test's windows are ever closed.
	ours := "--window=uia:" + mine.ID + ":1"
	shows := func(title string) bool { return strings.HasPrefix(h.Title(mine.H()), title+" ") }

	for _, place := range []string{"nobody typing", "partly covered", "fully covered"} {
		// The person was in the browser a moment ago, then went back to work.
		h.Front(mine.H())
		if place == "fully covered" {
			person.Place(0, 0, 1900, 1000)
		}
		person.Reading = place == "nobody typing"
		if !person.Front() {
			fmt.Println("the person's window did not come to the front; nothing to measure")
			break
		}
		time.Sleep(3 * time.Second)
		v := strings.Fields(place)[0]
		step(place+": read", has("aos edge test"), tab("read")...)
		step(place+": type into a field", has("typed into"), tab("type", "--into=Message", "--text="+v)...)
		step(place+": click a button", event("click "+v+" trusted=true on /first\n"), tab("click", "--find=Send", "--role=button")...)
		step(place+": read what the click changed", has("sent: "+v), tab("read")...)
		step(place+": click a checkbox", event(map[string]string{"partly": "agree true", "fully": "agree false", "nobody": "agree true"}[v]), tab("click", "--find=Agree")...)
		step(place+": type and press Enter", event("submit "+v+" வணக்கம் 😀"), tab("type", "--into=Search", "--text="+v+" வணக்கம் 😀", "--enter")...)
		step(place+": type into a rich editor", event("editor "+v), tab("type", "--into=Editor", "--text="+v+" ")...)
		step(place+": replace a textarea's text", event("notes "+v+"\n"), tab("type", "--into=Notes", "--text="+v)...)
		// Visit a longer URL first: the address bar must not complete to it.
		step(place+": open a background tab", event("loaded /"+v+"-long"), "tab", "open", "--app="+app, ours, base+v+"-long")
		step(place+": open a URL that history could complete", event("loaded /"+v+"\n"), "tab", "open", "--app="+app, ours, base+v)
		step(place+": close a tab that is not shown", func(out string, code int) bool {
			return has("closed")(out, code) && saw("bye /"+v+"-long\n") && shows(tag+" "+v)
		}, "tab", "close", "--title="+tag+" "+v+"-long")
		step(place+": read the new tab", has("aos edge test"), "tab", "read", "--title="+tag+" "+v)
		// Two tabs with one title, the second showing: close the first.
		dup := v + "-dup"
		h.Aos("tab", "open", "--app="+app, ours, base+dup+"?1")
		h.Aos("tab", "open", "--app="+app, ours, base+dup+"?2")
		if saw("loaded /"+dup+"?1\n") && saw("loaded /"+dup+"?2\n") {
			ids := idsOf(tag+" "+dup, app)
			if len(ids) == 2 {
				step(place+": close the first of two tabs with one title", func(_ string, code int) bool {
					return code == 0 && saw("bye /"+dup+"?1\n") && !saw("bye /"+dup+"?2\n")
				}, "tab", "close", "--id="+ids[0])
			} else {
				step(place+": list two tabs with one title", func(string, int) bool { return false }, "tab", "list", "--app="+app)
			}
		}
		step(place+": switch back to the first tab", has("aos edge test"), tab("read", "--focus")...)
		if w := window(place+": open a window", v+"-window"); w.ID != "" {
			step(place+": close a window's only tab", event("bye /"+v+"-window\n"), "tab", "close", "--title="+tag+" "+v+"-window")
			h.Post(w.H(), h.WMClose, 0, 0)
			time.Sleep(time.Second)
		}
	}

	person.Reading = false

	// A watch sees the page change while the window is completely covered.
	go func() {
		time.Sleep(4 * time.Second)
		h.Aos(tab("type", "--into=Message", "--text=watched")...)
		h.Aos(tab("click", "--find=Send", "--role=button")...)
	}()
	step("fully covered: watch tab", has("sent: watched"), "watch", "tab", "--title="+tag+" first", "--match=sent: watched", "--timeout=30s")

	step("fully covered: that click went to the tab the window shows", event("click watched trusted=true on /first\n"), tab("read")...)

	step("fully covered: watch tab --reload presses the browser's Reload", has("gone"), "watch", "tab", "--title="+tag+" first", "--reload=10s", "--gone=sent: watched", "--timeout=40s")

	step("fully covered: key type into the window", has("LegacyIAccessible"), "key", "type", "--app="+app, "--title="+tag+" first", "typed", "--json")

	// A page far bigger than the browser's own interface.
	step("long page: open it", event("loaded /long\n"), "tab", "open", "--app="+app, ours, base+"long")
	step("long page: list the browser's tabs, not the page's", func(out string, code int) bool {
		return code == 0 && strings.Contains(out, tag+" long") && !strings.Contains(out, "drawn by the page")
	}, "tab", "list", "--app="+app)
	step("long page: close it", event("bye /long\n"), "tab", "close", "--title="+tag+" long", "--app="+app)
	step("long page: back to the first tab", has("aos edge test"), tab("read", "--focus")...)

	// Tabs too narrow for a close button.
	(&h.Person{H: mine.H()}).Place(80, 80, 500, 500)
	person.Front()
	time.Sleep(2 * time.Second)
	step("narrow tabs: close a tab that is not shown", func(_ string, code int) bool { return code == 0 && saw("bye /partly\n") },
		"tab", "close", "--title="+tag+" partly", "--exact")
	step("narrow tabs: switch back to the first tab", has("aos edge test"), tab("read", "--focus")...)

	(&h.Person{H: mine.H()}).Place(80, 80, 900, 700)
	// The person is in the browser itself.
	ownPerson := person
	(&h.Person{H: mine.H()}).Place(80, 80, 900, 700)
	person = &h.Person{H: mine.H(), Reading: true}
	person.Front()
	time.Sleep(time.Second)
	refused := func(_ string, code int) bool { return code != 0 }
	ok, report := person.Undisturbed(func() {
		out, code := h.Aos("tab", "close", "--title="+tag+" partly-dup")
		results = append(results, verdict("browser in front: close a tab that is not shown", code == 0 && saw("bye /partly-dup?2\n") && shows(tag+" first"), out))
		out, code = h.Aos("tab", "open", "--app="+app, ours, base+"never")
		results = append(results, verdict("browser in front: opening a tab is refused", refused(out, code) && shows(tag+" first"), out))
	})
	results = append(results, verdict("browser in front: the person keeps the page they were on", ok, report))
	person = ownPerson

	// Minimised: it stays so. Edge's tabs are out of reach then, Chrome's can be
	// listed and closed.
	for _, reading := range []bool{true, false} {
		h.Minimise(mine.H())
		person.Reading = reading
		person.Front()
		time.Sleep(1500 * time.Millisecond)
		v := map[bool]string{true: "nobody", false: "fully"}[reading]
		how := "minimised, " + map[bool]string{true: "nobody typing", false: "typing"}[reading]
		const missing = "minimised, so its tabs are missing"
		step(how+": list its tabs, or say they are missing", func(out string, code int) bool {
			return has(tag+" first")(out, code) || strings.Contains(out, missing)
		}, "tab", "list", "--app="+app, "--window="+mine.ID)
		step(how+": close a tab that is not shown, or say why not", func(out string, code int) bool {
			return code == 0 && saw("bye /"+v+"\n") || code == 3 && strings.Contains(out, missing)
		}, "tab", "close", "--title="+tag+" "+v, "--exact")
		minimised := func(out string, code int) bool { return code != 0 && strings.Contains(out, "minimised") }
		step(how+": reading the page is refused", minimised, tab("read")...)
		step(how+": opening a tab in that window is refused", minimised, "tab", "open", "--app="+app, ours, base+"never")
		step(how+": it is still minimised", func(string, int) bool { return h.Minimised(mine.H()) }, "tab", "list", "--app="+app)
	}

	h.Post(mine.H(), h.WMClose, 0, 0)
	time.Sleep(2 * time.Second)
	_ = os.RemoveAll(profile)
	fail := 0
	if len(results) == 0 {
		fail++
	}
	fmt.Println()
	for _, r := range results {
		fmt.Printf("%-5s %s\n", r.Result, r.Step)
		if r.Result != "PASS" {
			fail++
		}
	}
	b, _ := json.MarshalIndent(results, "", "  ")
	_ = os.WriteFile(filepath.Join(h.Dir, "shot-edge-results.json"), b, 0o644)
	if fail > 0 {
		os.Exit(1)
	}
}
