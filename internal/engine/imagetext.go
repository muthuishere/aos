package engine

import (
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"runtime"

	"github.com/muthuishere/aos/internal/engine/core"
)

// ReadImageText OCRs an image file with the configured engine (see
// core.OCRConfig) and returns its text in reading order, in the same shape
// `window text` gives. The returned Rect is the image: boxes are in its own
// pixels, top-left origin. PNG, JPEG and GIF are read everywhere; macOS
// also reads whatever ImageIO does (HEIC, TIFF, ...).
func ReadImageText(path string, maxChars int) (WindowText, Rect, error) {
	return readImageTextWith(defaultAdapter, runtime.GOOS, path, maxChars)
}

func readImageTextWith(a Adapter, goos, path string, maxChars int) (WindowText, Rect, error) {
	f, err := os.Open(path)
	if err != nil {
		return WindowText{}, Rect{}, fmt.Errorf("image text: %w", err)
	}
	cfg, _, derr := image.DecodeConfig(f)
	f.Close()
	var r Rect
	if derr == nil {
		r = Rect{W: cfg.Width, H: cfg.Height}
	}
	lines, handled, err := core.RecognizeFile(path, goos)
	if err != nil {
		return WindowText{}, r, err
	}
	if !handled {
		ir, ok := a.(core.ImageRecognizer)
		if !ok {
			return WindowText{}, r, fmt.Errorf("image text: %w", core.ErrNotImplemented)
		}
		if lines, err = ir.RecognizeImage(path); err != nil {
			return WindowText{}, r, err
		}
	}
	if derr != nil && r.W == 0 && len(lines) == 0 {
		return WindowText{}, r, fmt.Errorf("image text: %s is not a PNG, JPEG or GIF image: %w", path, derr)
	}
	for i := range lines {
		lines[i].Source, lines[i].Role = "ocr", "text"
	}
	out := WindowText{Source: "ocr", Items: orderText(mergeText(visibleIn(lines, Rect{})))}
	return finish(out, maxChars), r, nil
}
