package core

import "strings"

// WebPage is one page document found in a browser window.
type WebPage struct {
	Title string
	Top   int // screen position of its top edge
}

// ShownPage picks the page of the tab the window is showing. After a tab
// switch in a covered window, Chromium can keep the previous tab's page in the
// tree, ahead of the shown one and not marked as off screen; taking it would
// read, click and type in the wrong tab. The window's title starts with the
// shown tab's title, and a page left behind sits at the window's own top edge,
// over the tab strip.
func ShownPage(windowTitle string, windowTop int, pages []WebPage) int {
	best, longest, bestLeft := 0, -1, false
	for i, p := range pages {
		n := 0
		if strings.HasPrefix(windowTitle, p.Title) {
			n = len(p.Title)
		}
		left := p.Top < windowTop+8
		if n > longest || n == longest && bestLeft && !left {
			best, longest, bestLeft = i, n, left
		}
	}
	return best
}
