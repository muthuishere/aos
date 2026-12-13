package groups

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/cli"
	"github.com/muthuishere/aos/internal/engine"
)

// withValueFields makes `tab type` try setting the value first, as on Windows.
func withValueFields(t *testing.T, set func(value string) error) {
	t.Helper()
	oldHas, oldSet := fieldsTakeValues, webSetValue
	t.Cleanup(func() { fieldsTakeValues, webSetValue = oldHas, oldSet })
	fieldsTakeValues = true
	webSetValue = func(_ engine.Window, _, _, _ int, _, _, value string) error { return set(value) }
}

func typeHi(t *testing.T, extra ...string) (string, error) {
	t.Helper()
	c, out := pageCtx()
	err := runTabType(c, append([]string{"--id=chrome:1:2", "--into=Message", "--text=hi"}, extra...))
	return out.String(), err
}

func TestTabTypeSetsTheValueWithoutKeys(t *testing.T) {
	var got []string
	typed := withFakePage(t, fakePage(), func(int, int, string, string) error { t.Fatal("focused the field"); return nil })
	withValueFields(t, func(v string) error { got = append(got, v); return nil })
	out, err := typeHi(t)
	if err != nil || !reflect.DeepEqual(got, []string{"hi"}) || len(*typed) != 0 {
		t.Fatalf("set %q, typed %q, err %v", got, *typed, err)
	}
	if !strings.Contains(out, "value set, no focus") {
		t.Fatalf("output %q", out)
	}
}

func TestTabTypeEnterAfterSettingTheValuePressesOnlyEnter(t *testing.T) {
	typed := withFakePage(t, fakePage(), func(int, int, string, string) error { return nil })
	withValueFields(t, func(string) error { return nil })
	if _, err := typeHi(t, "--enter"); err != nil || !reflect.DeepEqual(*typed, []string{"<enter>"}) {
		t.Fatalf("typed %q, err %v", *typed, err)
	}
}

func TestTabTypeFallsBackToKeysInARichEditor(t *testing.T) {
	typed := withFakePage(t, fakePage(), func(int, int, string, string) error { return nil })
	withValueFields(t, func(string) error { return engine.ErrWebValueIgnored })
	if _, err := typeHi(t, "--enter"); err != nil || !reflect.DeepEqual(*typed, []string{"hi", "<enter>"}) {
		t.Fatalf("typed %q, err %v", *typed, err)
	}
}

// Another window of the same browser in front: setting a value is fine,
// Enter would move the keyboard to the tab's window, so it is refused and the
// error says what did happen.
func TestTabTypeEnterRefusedWhenTheSameBrowserIsInFront(t *testing.T) {
	typed := withFakePage(t, fakePage(), func(int, int, string, string) error { return nil })
	withValueFields(t, func(string) error { return nil })
	frontPID = func() (int, error) { return 9, nil }
	if _, err := typeHi(t); err != nil {
		t.Fatalf("setting the value alone: %v", err)
	}
	_, err := typeHi(t, "--enter")
	var exit *cli.ExitError
	if !errors.As(err, &exit) || !strings.Contains(err.Error(), "the text is in the field, but Enter was not pressed") {
		t.Fatalf("err %v", err)
	}
	if len(*typed) != 0 {
		t.Fatalf("typed %q", *typed)
	}
}

func TestWindowsBackgroundWindows(t *testing.T) {
	edge1 := engine.Window{ID: "1", App: "msedge"}
	edge2 := engine.Window{ID: "2", App: "msedge"}
	front := engine.Window{ID: "3", App: "msedge", Focused: true}
	term := engine.Window{ID: "4", App: "WindowsTerminal", Focused: true}
	ids := func(ws []engine.Window) (s string) {
		for _, w := range ws {
			s += w.ID
		}
		return s
	}
	ok := func(req tabOpenRequest, want string, ws ...engine.Window) {
		t.Helper()
		if got, err := windowsBackgroundWindows(req, ws); err != nil || ids(got) != want {
			t.Errorf("%+v: windows %q, err %v; want %q", req, ids(got), err, want)
		}
	}
	refused := func(req tabOpenRequest, ws ...engine.Window) {
		t.Helper()
		got, err := windowsBackgroundWindows(req, ws)
		if err == nil || !strings.Contains(err.Error(), "--focus") {
			t.Errorf("%+v: windows %q, err %v; want a refusal naming --focus", req, ids(got), err)
		}
	}
	ok(tabOpenRequest{App: "msedge", URL: "https://a"}, "12", term, edge1, edge2)
	ok(tabOpenRequest{App: "Microsoft Edge", URL: "https://a"}, "1", term, edge1)
	ok(tabOpenRequest{App: "msedge", URL: "https://a"}, "1", engine.Window{ID: "5", App: "knowledge", Focused: true}, edge1)
	ok(tabOpenRequest{App: "msedge", URL: "https://a", Window: "2"}, "2", term, edge1, edge2)
	ok(tabOpenRequest{App: "chrome", URL: "https://a"}, "", term, edge1) // not running: a new window
	ok(tabOpenRequest{App: "msedge", NewWindow: true}, "", term, edge1)
	refused(tabOpenRequest{App: "msedge", URL: "https://a"}, front, edge1) // the person is in the browser
	refused(tabOpenRequest{App: "msedge", NewWindow: true}, front)
	refused(tabOpenRequest{App: "WindowsTerminal"}, term) // not a browser
	if _, err := windowsBackgroundWindows(tabOpenRequest{App: "msedge", Window: "77"}, []engine.Window{edge1}); err == nil {
		t.Error("a window that is not there")
	}
	if _, err := windowsBackgroundWindows(tabOpenRequest{App: "msedge", URL: "--gpu-launcher=x"}, []engine.Window{edge1}); err == nil {
		t.Error("a switch passed as a URL")
	}
}

// behindTabs is a two-tab Edge window whose selected tab follows
// selectBehind; switchWorks=false models a selection that did not land.
func behindTabs(switchWorks bool) (a *axTabs, closed *[]string, keys *int) {
	title, tabs := "a", []string{"a", "b"}
	closed, keys = &[]string{}, new(int)
	a = newAXTabs("uia", windowsCloseChord, nil)
	a.sleep = func(time.Duration) {}
	a.pressKey = func(string) error { *keys++; return nil }
	a.selectTab = func(context.Context, Tab) error { *keys++; return nil }
	a.windows = func() ([]engine.Window, error) {
		return []engine.Window{{ID: "9", App: "msedge", Title: title + " - Microsoft Edge", Bounds: engine.Rect{W: 800, H: 600}}}, nil
	}
	a.texts = func(string) ([]engine.TextItem, error) {
		var out []engine.TextItem
		for i, s := range tabs {
			out = append(out, engine.TextItem{Role: "tab", Text: s, Bounds: engine.Rect{X: i * 100, W: 100, H: 30}})
		}
		return out, nil
	}
	a.selectBehind = func(_ context.Context, t Tab) error {
		if switchWorks {
			title = t.Title
		}
		return nil
	}
	a.closeQuiet = func(engine.Window) error {
		*closed = append(*closed, title)
		var left []string
		for _, s := range tabs {
			if s != title {
				left = append(left, s)
			}
		}
		tabs, title = left, left[0]
		return nil
	}
	return a, closed, keys
}

func TestCloseBehindClosesOnlyTheTabItWasGiven(t *testing.T) {
	b := Tab{ID: "uia:9:2", App: "msedge", Window: "9", Title: "b"}
	a, closed, keys := behindTabs(true)
	if err := a.close(context.Background(), b); err != nil || !reflect.DeepEqual(*closed, []string{"b"}) || *keys != 0 {
		t.Fatalf("closed %q with %d keys or raises, err %v", *closed, *keys, err)
	}
	a, closed, _ = behindTabs(false)
	if err := a.close(context.Background(), b); err == nil || len(*closed) != 0 {
		t.Fatalf("the window still showed another tab: closed %q, err %v", *closed, err)
	}
}

// The close button of the right tab is pressed, by its place among the tabs with
// its title, and no tab is selected.
func TestCloseBehindPressesTheTabsOwnButton(t *testing.T) {
	a, closed, _ := behindTabs(true)
	tabs := []string{"x", "y", "x - Memory usage - 20.0 MB", "xx"}
	a.texts = func(string) ([]engine.TextItem, error) {
		var out []engine.TextItem
		for i, s := range tabs { // a minimised window's tabs are far off the desktop
			out = append(out, engine.TextItem{Role: "tab", Text: s, Bounds: engine.Rect{X: -32000 + i*100, Y: -32000, W: 100, H: 30}})
		}
		return out, nil
	}
	a.selectBehind = func(context.Context, Tab) error { t.Error("selected a tab"); return nil }
	pressed := -1
	a.pressClose = func(_ engine.Window, matches func(string) bool, nth int) (bool, error) {
		for i, s := range tabs {
			if matches(s) {
				if nth--; nth == 0 {
					pressed = i
					tabs = append(append([]string{}, tabs[:i]...), tabs[i+1:]...)
					return true, nil
				}
			}
		}
		return false, errors.New("gone")
	}
	second := Tab{ID: "uia:9:3", App: "msedge", Window: "9", Title: "x", Index: 3}
	if err := a.close(context.Background(), second); err != nil || pressed != 2 || len(*closed) != 0 {
		t.Fatalf("pressed %d, closed %q, err %v", pressed, *closed, err)
	}
	if err := a.close(context.Background(), second); err == nil || pressed != 2 {
		t.Fatalf("the third tab is another one now: pressed %d, err %v", pressed, err)
	}
}

// Two tabs with one title: Active is a guess from the window title, so the
// close must select the tab it was given even when that one looks active.
func TestCloseBehindSelectsAmongTabsWithOneTitle(t *testing.T) {
	a := newAXTabs("uia", windowsCloseChord, nil)
	a.sleep = func(time.Duration) {}
	a.windows = func() ([]engine.Window, error) {
		return []engine.Window{{ID: "9", App: "msedge", Title: "x - Microsoft Edge", Bounds: engine.Rect{W: 800, H: 600}}}, nil
	}
	open, showing, closed := 2, "uia:9:2", ""
	a.texts = func(string) ([]engine.TextItem, error) {
		var out []engine.TextItem
		for i := 0; i < open; i++ {
			out = append(out, engine.TextItem{Role: "tab", Text: "x", Bounds: engine.Rect{X: i * 100, W: 100, H: 30}})
		}
		return out, nil
	}
	a.selectBehind = func(_ context.Context, t Tab) error { showing = t.ID; return nil }
	a.closeQuiet = func(engine.Window) error { closed = showing; open--; return nil }
	first := Tab{ID: "uia:9:1", App: "msedge", Window: "9", Title: "x", Active: true}
	if err := a.close(context.Background(), first); err != nil || closed != first.ID {
		t.Fatalf("closed %q, want %q, err %v", closed, first.ID, err)
	}
}
