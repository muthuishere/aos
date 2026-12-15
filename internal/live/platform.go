package live

import (
	"encoding/json"
	"errors"
	"image"
	"runtime"
	"strconv"

	"github.com/muthuishere/aos/internal/engine"
	"github.com/muthuishere/aos/internal/engine/core"
)

// EnginePlatform is the real machine, through internal/engine.
type EnginePlatform struct {
	ID      string
	Monitor int        // 0 = the focused monitor
	Region  *core.Rect // overrides Monitor
}

func (p *EnginePlatform) ObservedRect() (core.Rect, error) {
	if p.Region != nil {
		return *p.Region, nil
	}
	mons, err := engine.ListMonitors()
	if err != nil {
		return core.Rect{}, err
	}
	if len(mons) == 0 {
		return core.Rect{}, errors.New("no monitors")
	}
	pick := mons[0]
	for _, m := range mons {
		if p.Monitor > 0 && m.ID == p.Monitor {
			pick = m
			break
		}
		if p.Monitor == 0 && (m.Focused || (m.Primary && !pick.Focused)) {
			pick = m
		}
	}
	if p.Monitor > 0 && pick.ID != p.Monitor {
		return core.Rect{}, errors.New("no monitor " + strconv.Itoa(p.Monitor))
	}
	if p.Monitor == 0 {
		p.Monitor = pick.ID // stay on it for the whole session
	}
	return core.Rect{X: pick.X, Y: pick.Y, W: pick.Width, H: pick.Height}, nil
}

func (p *EnginePlatform) Capture(r core.Rect, dst *image.RGBA) (*image.RGBA, string, error) {
	return engine.CaptureFrame(r, dst)
}

func (p *EnginePlatform) Cursor() (int, int, error) { return engine.CursorPosition() }

func (p *EnginePlatform) WatchHuman() (HumanSource, error) {
	h, err := engine.WatchHumanInput()
	if err != nil {
		return nil, err
	}
	return h, nil
}

func (p *EnginePlatform) FocusedTexts() (WindowInfo, []core.TextItem, error) {
	wins, err := engine.ListWindows(core.Filter{})
	if err != nil {
		return WindowInfo{}, nil, err
	}
	for _, w := range wins {
		if w.Focused {
			items, err := engine.WindowTexts(w.ID)
			return WindowInfo{ID: w.ID, App: w.App, Title: w.Title}, items, err
		}
	}
	return WindowInfo{}, nil, errors.New("no focused window")
}

func (p *EnginePlatform) Move(x, y int) error { return engine.MouseMove(nil, x, y) }

func (p *EnginePlatform) Click(x, y int, button string, double bool) error {
	b := engine.MouseLeft
	switch button {
	case "right":
		b = engine.MouseRight
	case "middle":
		b = engine.MouseMiddle
	}
	return engine.MouseClick(engine.ClickOptions{X: &x, Y: &y, Button: b, Double: double})
}

func (p *EnginePlatform) Type(text, app string) error {
	if app != "" {
		_, err := engine.TypeTo(core.Match{App: app}, text, engine.InputOptions{})
		return err
	}
	return engine.TypeText(text)
}

func (p *EnginePlatform) Key(chord, app string) error {
	if app != "" {
		_, err := engine.PressTo(core.Match{App: app}, chord, engine.InputOptions{})
		return err
	}
	return engine.PressKey(chord)
}

func (p *EnginePlatform) ClickText(text, app, title string) (map[string]any, error) {
	res, err := engine.ClickFound(engine.FindOptions{Match: core.Match{App: app, Title: title}, Text: text}, false)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(res)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m, nil
}

// IndicatorTag tags the session's on-screen notice in the drawing registry.
func IndicatorTag(id string) string { return "live-" + id }

func (p *EnginePlatform) Indicator(on bool) error {
	tag := IndicatorTag(p.ID)
	if !on {
		engine.StopDrawingsTagged(tag)
		return nil
	}
	if runtime.GOOS == "linux" {
		// aos draw has no Linux overlay; a detached child would register and
		// then fail, so say so instead of reporting a notice nobody sees.
		return errors.New("aos has no on-screen overlay on Linux yet")
	}
	args := []string{"draw", "text", "aos live: watching this screen  ·  Esc Esc or `aos live stop` ends it",
		"--position=top-right", "--size=S", "--color=amber", "--duration=0"}
	if p.Monitor > 0 {
		args = append(args, "--monitor="+strconv.Itoa(p.Monitor))
	}
	_, err := engine.SpawnDetachedDrawTagged(args, tag)
	return err
}
