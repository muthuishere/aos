package groups

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/muthuishere/aos/internal/engine"
)

// A browser that is busy during the first listing is asked again instead of
// being reported as having no such tab.
func TestPickTabAsksAgainWhenAnAppAnsweredLate(t *testing.T) {
	old := providerTimeout
	t.Cleanup(func() { providerTimeout = old })
	providerTimeout = 50 * time.Millisecond
	w := engine.Window{ID: "9", App: "msedge", PID: 1, Title: "Inbox - Microsoft Edge", Bounds: engine.Rect{W: 800, H: 600}}
	fakeTabs(t, []engine.Window{w}, nil)

	provider := func(busyFor int) (*axTabs, *int) {
		asked := new(int)
		a := newAXTabs("uia", windowsCloseChord, nil)
		a.windows = func() ([]engine.Window, error) { return []engine.Window{w}, nil }
		a.texts = func(string) ([]engine.TextItem, error) {
			*asked++
			if *asked <= busyFor {
				time.Sleep(200 * time.Millisecond)
			}
			return []engine.TextItem{{Role: "tab", Text: "Inbox", Bounds: engine.Rect{W: 100, H: 30}}}, nil
		}
		tabProviders = func() []tabProvider { return []tabProvider{a} }
		return a, asked
	}

	provider(1)
	if tab, err := pickTab(tabFilter{Title: "Inbox"}, true); err != nil || tab.ID != "uia:9:1" {
		t.Fatalf("tab %+v, err %v", tab, err)
	}
	a, _ := provider(1)
	if _, err := a.list(expired(t), tabFilter{}, []string{"msedge"}); err == nil || !strings.Contains(err.Error(), "msedge did not answer in time") {
		t.Fatalf("a late app must be named: %v", err)
	}
	_, asked := provider(0)
	if _, err := pickTab(tabFilter{Title: "Nope"}, true); exitCode(err) != exitNotFound || *asked != 1 {
		t.Fatalf("a tab that is not there: asked %d times, err %v", *asked, err)
	}
}

// Edge takes the tabs of a minimised window out of its tree: the list and a
// command that names a tab say so instead of "no such tab" alone.
func TestMinimisedWindowWithoutTabsIsNamed(t *testing.T) {
	w := engine.Window{ID: "9", App: "msedge", PID: 1, Title: "Inbox - Microsoft Edge", Bounds: engine.Rect{W: 800, H: 600}}
	fakeTabs(t, []engine.Window{w}, nil)
	a := newAXTabs("uia", windowsCloseChord, nil)
	a.windows = func() ([]engine.Window, error) { return []engine.Window{w}, nil }
	a.texts = func(string) ([]engine.TextItem, error) {
		return []engine.TextItem{{Role: "button", Text: "New Tab", Bounds: engine.Rect{X: -31469, Y: -32000, W: 32, H: 41}}}, nil
	}
	tabProviders = func() []tabProvider { return []tabProvider{a} }
	if _, err := pickTab(tabFilter{Title: "Inbox"}, true); exitCode(err) != exitNotFound || !strings.Contains(err.Error(), "msedge 9") {
		t.Fatalf("err %v", err)
	}
}

func expired(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}
