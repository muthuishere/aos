package core

import "testing"

func TestShownPage(t *testing.T) {
	const top = 80
	for _, c := range []struct {
		name, title string
		pages       []WebPage
		want        int
	}{
		{"one page", "Inbox - Google Chrome", []WebPage{{"Something else", 167}}, 0},
		{"the previous tab's page comes first", "Inbox - Google Chrome", []WebPage{{"Shop", top}, {"Inbox", 167}}, 1},
		{"Edge counts the other tabs in the title", "Inbox and 6 more pages - Profile 1 - Microsoft\u200b Edge", []WebPage{{"Shop", top}, {"Inbox", 160}}, 1},
		{"one title starts with the other", "Inbox (2) - Google Chrome", []WebPage{{"Inbox", 167}, {"Inbox (2)", 167}}, 1},
		{"both tabs have the same title", "Inbox - Google Chrome", []WebPage{{"Inbox", top}, {"Inbox", 167}}, 1},
		{"the same, the other way round", "Inbox - Google Chrome", []WebPage{{"Inbox", 167}, {"Inbox", top}}, 0},
		{"the title is not the page's", "Untitled - Google Chrome", []WebPage{{"Shop", top}, {"", 167}}, 1},
		{"a side panel after the page", "Inbox - Google Chrome", []WebPage{{"Inbox", 167}, {"Reading list", 167}}, 0},
		{"full screen: every page is at the top", "Inbox - Google Chrome", []WebPage{{"Shop", top}, {"Inbox", top}}, 1},
	} {
		if got := ShownPage(c.title, top, c.pages); got != c.want {
			t.Errorf("%s: page %d, want %d", c.name, got, c.want)
		}
	}
}
