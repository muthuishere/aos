// Command show opens one notice for a person to try: go run ./test/show
//
// It prints the answer. The second button works after one second. Things to look at: the app in front keeps
// the focus, a click beside the shape reaches the app behind it, Esc closes it, no key presses a button.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/muthuishere/aos/show"
)

func main() {
	position := flag.String("position", "", "a corner, or center")
	timeout := flag.Duration("timeout", 20*time.Second, "how long it stays")
	flag.Parse()
	w, err := show.Open(context.Background(), show.Notice{
		Title:    "Run this?",
		Code:     "ls -la",
		Buttons:  []show.Button{{ID: "block", Text: "Block"}, {ID: "allow", Text: "Allow once"}},
		NeedsAll: "allow",
		Position: *position,
		Timeout:  *timeout,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(w.ID(), "is on screen")
	a, err := w.Wait()
	out, _ := json.Marshal(a)
	fmt.Println(string(out))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
