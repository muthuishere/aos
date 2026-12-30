package paint

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Color is an sRGB colour in 0..1.
type Color struct{ R, G, B float64 }

// colorPresets are tuned so the sign text passes WCAG AA (≥ 4.5:1)
// against the fill where the hue allows, and each colour still pops
// over both light and dark UIs. red is the default (the annotation-red
// of Markup/Skitch/CleanShot, deepened from bigarrow's FF3B1F, whose
// white text only reaches 3.6:1).
var colorPresets = []struct{ name, hex string }{
	{"red", "E5261A"}, {"orange", "D93A00"}, {"amber", "FF8A00"}, {"yellow", "FFD60A"},
	{"green", "1A7F37"}, {"teal", "00B5AD"}, {"blue", "0A6CFF"}, {"purple", "8E44FF"},
	{"pink", "D81B60"}, {"black", "1C1C1E"}, {"white", "FFFFFF"},
}

// ParseColor accepts a preset name or a hex colour (#RRGGBB / #RGB,
// with or without '#').
func ParseColor(raw string) (Color, error) {
	key := strings.ToLower(strings.TrimSpace(raw))
	for _, p := range colorPresets {
		if p.name == key {
			key = p.hex
		}
	}
	digits := strings.TrimPrefix(key, "#")
	if len(digits) == 3 {
		digits = string([]byte{digits[0], digits[0], digits[1], digits[1], digits[2], digits[2]})
	}
	v, err := strconv.ParseUint(digits, 16, 32)
	if len(digits) != 6 || err != nil {
		names := make([]string, len(colorPresets))
		for i, p := range colorPresets {
			names[i] = p.name
		}
		return Color{}, fmt.Errorf("colour %q is not valid, use a preset (%s) or hex like #FF3B1F", raw, strings.Join(names, ", "))
	}
	return Color{float64(v>>16&0xFF) / 255, float64(v>>8&0xFF) / 255, float64(v&0xFF) / 255}, nil
}

// relLum is WCAG relative luminance (linearized sRGB).
func (c Color) relLum() float64 {
	lin := func(v float64) float64 {
		if v <= 0.03928 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.R) + 0.7152*lin(c.G) + 0.0722*lin(c.B)
}

// ContrastRatio is the WCAG contrast of two colours, 1 to 21.
func ContrastRatio(a, b Color) float64 {
	la, lb := a.relLum()+0.05, b.relLum()+0.05
	return math.Max(la, lb) / math.Min(la, lb)
}

var (
	inkColor   = Color{0x1C / 255.0, 0x1C / 255.0, 0x1E / 255.0}
	whiteColor = Color{1, 1, 1}
)

// Contrast is the colour for text on c: whichever of white and ink (a near
// black) has the higher WCAG contrast against c.
func (c Color) Contrast() Color {
	if ContrastRatio(c, whiteColor) >= ContrastRatio(c, inkColor) {
		return whiteColor
	}
	return inkColor
}
