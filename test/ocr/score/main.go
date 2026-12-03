// Command score runs `aos ocr` over the images in a fixtures directory
// and grades what it read against the text each image must give back.
//
//	score -aos ./aos -fixtures test/ocr/fixtures [-label linux-tesseract]
//
// For every image it prints word recall and precision, the character error
// rate, and the time one call took. The images listed in -must have to read
// back with word recall of at least -floor, else the exit status is 1: those
// are the clean cases, where a miss means the engine is not working. The
// rest (tiny text, blur, tilt, low contrast) are reported, not gated: they
// say how good the engine is, not whether it runs.
//
// buttons.json holds the boxes of the buttons in buttons.png; each must be
// found with its centre inside its box, which is what `aos find` clicks.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type box struct {
	Text       string `json:"text"`
	X, Y, W, H float64
}

// line is one element of `aos ocr <image> --json`.
type line struct {
	Text       string `json:"text"`
	X, Y, W, H float64
	Words      []box `json:"words"`
}

type result struct {
	Text  string
	Items []box
}

var nonWord = regexp.MustCompile(`[^\p{L}\p{N}$#%/.,:-]+`)

func words(s string) []string {
	return strings.Fields(strings.ToLower(nonWord.ReplaceAllString(s, " ")))
}

// recallPrecision compares word multisets.
func recallPrecision(want, got []string) (recall, precision float64) {
	pool := map[string]int{}
	for _, w := range got {
		pool[w]++
	}
	hit := 0
	for _, w := range want {
		if pool[w] > 0 {
			pool[w]--
			hit++
		}
	}
	if len(want) > 0 {
		recall = float64(hit) / float64(len(want))
	}
	if len(got) > 0 {
		precision = float64(hit) / float64(len(got))
	}
	return
}

func cer(want, got string) float64 {
	a, b := []rune(strings.Join(words(want), " ")), []rune(strings.Join(words(got), " "))
	if len(a) == 0 {
		return 0
	}
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return float64(prev[len(b)]) / float64(len(a))
}

func main() {
	aos := flag.String("aos", "aos", "path to the aos binary")
	dir := flag.String("fixtures", "test/ocr/fixtures", "fixtures directory")
	label := flag.String("label", "", "name printed in the header")
	must := flag.String("must", "clean_paragraph,clean_numbers,dark_theme,jpeg_q35,buttons", "images that must pass the floor")
	floor := flag.Float64("floor", 0.9, "minimum word recall for the -must images")
	flag.Parse()

	mustSet := map[string]bool{}
	for _, m := range strings.Split(*must, ",") {
		mustSet[strings.TrimSpace(m)] = true
	}
	var images []string
	for _, ext := range []string{"png", "jpg"} {
		m, _ := filepath.Glob(filepath.Join(*dir, "*."+ext))
		images = append(images, m...)
	}
	sort.Strings(images)
	if len(images) == 0 {
		fmt.Fprintln(os.Stderr, "no images in", *dir)
		os.Exit(2)
	}

	fmt.Printf("== %s\n", *label)
	fmt.Printf("%-16s %7s %9s %6s %8s  %s\n", "image", "recall", "precision", "cer", "ms", "")
	failed := 0
	var sumRecall float64
	for _, img := range images {
		name := strings.TrimSuffix(filepath.Base(img), filepath.Ext(img))
		wantBytes, err := os.ReadFile(strings.TrimSuffix(img, filepath.Ext(img)) + ".txt")
		if err != nil {
			fmt.Fprintln(os.Stderr, "missing expected text for", name)
			os.Exit(2)
		}
		start := time.Now()
		cmd := exec.Command(*aos, "ocr", img, "--json")
		cmd.Env = append(os.Environ(), "AOS_NO_SKILL_AUTOINSTALL=1")
		out, err := cmd.Output()
		ms := time.Since(start).Milliseconds()
		if err != nil {
			stderr := ""
			if ee, ok := err.(*exec.ExitError); ok {
				stderr = strings.TrimSpace(string(ee.Stderr))
			}
			fmt.Printf("%-16s ERROR %v %s\n", name, err, stderr)
			failed++
			continue
		}
		var res result
		var lines []line
		if err := json.Unmarshal(out, &lines); err == nil {
			var texts []string
			for _, l := range lines {
				texts = append(texts, l.Text)
				if len(l.Words) > 0 {
					res.Items = append(res.Items, l.Words...)
				} else {
					res.Items = append(res.Items, box{Text: l.Text, X: l.X, Y: l.Y, W: l.W, H: l.H})
				}
			}
			res.Text = strings.Join(texts, "\n")
		} else if err != nil {
			fmt.Printf("%-16s ERROR bad json: %v\n", name, err)
			failed++
			continue
		}
		want := string(wantBytes)
		recall, precision := recallPrecision(words(want), words(res.Text))
		sumRecall += recall
		note := ""
		if mustSet[name] {
			note = "must"
			if recall < *floor {
				note = fmt.Sprintf("FAIL (floor %.2f)", *floor)
				failed++
			}
		}
		if name == "buttons" {
			if msg := checkButtons(filepath.Join(*dir, "buttons.json"), res.Items); msg != "" {
				note += "  boxes: " + msg
				if strings.HasPrefix(msg, "MISS") {
					failed++
				}
			}
		}
		fmt.Printf("%-16s %7.2f %9.2f %6.2f %8d  %s\n", name, recall, precision, cer(want, res.Text), ms, note)
	}
	fmt.Printf("mean recall %.2f over %d images\n", sumRecall/float64(len(images)), len(images))
	if failed > 0 {
		fmt.Printf("%d check(s) failed\n", failed)
		os.Exit(1)
	}
}

// checkButtons: every button label is found with its centre in the box.
func checkButtons(path string, items []box) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "no buttons.json"
	}
	var boxes map[string][]int
	if err := json.Unmarshal(b, &boxes); err != nil {
		return "bad buttons.json"
	}
	var missed []string
	names := make([]string, 0, len(boxes))
	for n := range boxes {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, label := range names {
		bx := boxes[label]
		ok := false
		for _, it := range items {
			if !strings.EqualFold(strings.Trim(it.Text, " .,:"), label) {
				continue
			}
			cx, cy := int(it.X+it.W/2), int(it.Y+it.H/2)
			if cx >= bx[0] && cx <= bx[0]+bx[2] && cy >= bx[1] && cy <= bx[1]+bx[3] {
				ok = true
			}
		}
		if !ok {
			missed = append(missed, label)
		}
	}
	if len(missed) > 0 {
		return "MISS " + strings.Join(missed, ",")
	}
	return fmt.Sprintf("%d/%d buttons found in their boxes", len(names), len(names))
}
