//go:build linux

package linux

// RecognizeText on Linux runs the configured OCR engine (tesseract by
// default; see core.OCRConfig and `aos ocr status`) over a capture of the
// rect. The engine is not bundled: `aos ocr install` installs it.

import (
	"fmt"
	"runtime"

	"github.com/muthuishere/aos/internal/engine/core"
)

func (a *Adapter) RecognizeText(b core.Rect) ([]core.TextItem, error) {
	items, handled, err := core.RecognizeExternal(b, runtime.GOOS, a.CaptureRect)
	if !handled {
		return nil, fmt.Errorf("%w: the configured OCR engine is built in, which Linux has no adapter for (see `aos ocr status`)", core.ErrNotImplemented)
	}
	return items, err
}
