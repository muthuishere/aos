// Command bench drives `aos live` through its CLI and reports measured
// latencies: capture to observation, action to feedback, takeover, plus
// CPU, memory and event bandwidth. It runs on any platform aos runs on.
//
//	go run ./test/live/bench -aos ./aos -n 30 -key Return
//	go run ./test/live/bench -aos ./aos -n 20 -type "x" -takeover "xdotool mousemove 5 5"
//
// -takeover runs a command that moves the pointer while a long type
// action runs (a simulated person on Linux, where XTest input counts as
// the person). -takeover-manual asks a real person to move the mouse.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

var aosBin string

func aos(args ...string) ([]byte, error) {
	cmd := exec.Command(aosBin, args...)
	cmd.Env = append(os.Environ(), "AOS_NO_SKILL_AUTOINSTALL=1")
	return cmd.Output()
}

type action struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	Reason     string `json:"reason"`
	Typed      int    `json:"typed"`
	AcceptedMs int64  `json:"accepted_ms"`
	StartedMs  int64  `json:"started_ms"`
	EndedMs    int64  `json:"ended_ms"`
	FeedbackMs int64  `json:"feedback_ms"`
	Feedback   string `json:"feedback"`
}

func pct(v []float64) map[string]any {
	if len(v) == 0 {
		return map[string]any{"n": 0}
	}
	sort.Float64s(v)
	at := func(p float64) float64 {
		i := int(p*float64(len(v))+0.5) - 1
		return v[max(0, min(i, len(v)-1))]
	}
	return map[string]any{"n": len(v), "p50": at(0.5), "p95": at(0.95), "max": v[len(v)-1]}
}

func main() {
	flag.StringVar(&aosBin, "aos", "aos", "aos binary")
	n := flag.Int("n", 20, "actions to time")
	key := flag.String("key", "", "time `live act key <chord>`")
	typ := flag.String("type", "", "time `live act type <text>`")
	app := flag.String("app", "", "--app for key/type (focus-free)")
	gap := flag.Duration("gap", 300*time.Millisecond, "pause between actions")
	takeover := flag.String("takeover", "", "shell command that moves the pointer during a long type action")
	manual := flag.Bool("takeover-manual", false, "ask a person to move the mouse during a long type action")
	extra := flag.String("start", "--observe", "flags for live start")
	flag.Parse()

	report := map[string]any{"started": time.Now().Format(time.RFC3339)}
	out, err := aos(append([]string{"live", "start"}, strings.Fields(*extra)...)...)
	if err != nil {
		fail("live start: %v %s", err, out)
	}
	var st struct {
		Lease, Capture, HumanWatch string
		Rect                       map[string]int
	}
	var raw map[string]any
	_ = json.Unmarshal(out, &raw)
	st.Lease, _ = raw["lease"].(string)
	report["capture"], report["human_watch"], report["rect"] = raw["capture"], raw["human_watch"], raw["rect"]
	defer aos("live", "stop")
	time.Sleep(1500 * time.Millisecond)

	var e2e, fb, run []float64
	ok := 0
	for i := 0; i < *n && (*key != "" || *typ != ""); i++ {
		args := []string{"live", "act"}
		if *key != "" {
			args = append(args, "key", *key)
		} else {
			args = append(args, "type", *typ)
		}
		if *app != "" {
			args = append(args, "--app="+*app)
		}
		args = append(args, "--lease="+st.Lease, "--wait", "--timeout=5s")
		out, err := aos(args...)
		var a action
		_ = json.Unmarshal(out, &a)
		if err == nil && a.State == "done" {
			ok++
			run = append(run, float64(a.EndedMs-a.StartedMs))
			if a.Feedback == "frame" {
				e2e = append(e2e, float64(a.FeedbackMs-a.AcceptedMs))
				fb = append(fb, float64(a.FeedbackMs-a.StartedMs))
			}
		}
		time.Sleep(*gap)
	}
	report["actions"] = map[string]any{"asked": *n, "done": ok, "with_feedback": len(fb),
		"accepted_to_feedback_ms": pct(e2e), "started_to_feedback_ms": pct(fb), "run_ms": pct(run)}

	if *takeover != "" || *manual {
		long := strings.Repeat("takeover test ", 60)
		args := []string{"live", "act", "type", long, "--lease=" + st.Lease}
		if *app != "" {
			args = append(args, "--app="+*app)
		}
		out, _ := aos(args...)
		var a action
		_ = json.Unmarshal(out, &a)
		time.Sleep(400 * time.Millisecond)
		t0 := time.Now()
		if *manual {
			fmt.Fprintln(os.Stderr, ">>> move the mouse now <<<")
		} else if err := exec.Command("sh", "-c", *takeover).Run(); err != nil {
			fail("takeover command: %v", err)
		}
		res := map[string]any{"action": a.ID}
		deadline := time.Now().Add(15 * time.Second)
		since := "0"
		for time.Now().Before(deadline) {
			out, _ := aos("live", "events", "--since="+since, "--wait=1s", "--max=500")
			var page struct {
				Events []map[string]any `json:"events"`
				Next   json.Number      `json:"next"`
			}
			_ = json.Unmarshal(out, &page)
			since = page.Next.String()
			for _, ev := range page.Events {
				if ev["kind"] == "lease" && ev["holder"] == "human" {
					t, _ := ev["t"].(float64)
					res["lease_event_after_cmd_ms"] = t - float64(t0.UnixMilli())
					res["lease_latency_from_input_ms"] = ev["latency_ms"]
					res["source"] = ev["source"]
				}
				if ev["kind"] == "action" && ev["id"] == a.ID && ev["state"] == "cancelled" {
					res["cancelled"] = true
					res["reason"] = ev["reason"]
					res["typed_before_cancel"] = ev["typed"]
					res["of"] = len(long)
				}
			}
			if res["cancelled"] == true && res["source"] != nil {
				break
			}
		}
		out, _ = aos("live", "act", "wait", "10", "--lease="+st.Lease)
		res["new_action_refused"] = strings.Contains(string(out), "error") || len(out) == 0
		report["takeover"] = res
	}

	out, _ = aos("live", "status")
	var status map[string]any
	_ = json.Unmarshal(out, &status)
	for _, k := range []string{"latency_ms", "cpu_ms", "max_rss_mb", "go_heap_mb", "event_bytes_per_s", "uptime_s", "captures", "frames", "fps_max"} {
		report[k] = status[k]
	}
	if up, _ := status["uptime_s"].(float64); up > 0 {
		cpu, _ := status["cpu_ms"].(float64)
		report["cpu_pct_of_one_core"] = cpu / (up * 10)
	}
	w := bufio.NewWriter(os.Stdout)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
	w.Flush()
}

func fail(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "bench: "+f+"\n", a...)
	os.Exit(1)
}
