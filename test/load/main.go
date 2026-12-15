// Command load sends requests at a fixed rate (open loop: a slow answer does not slow the sender) and reports
// latency percentiles after a warm-up. For the model-routing performance rows (spec, Performance).
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

func percentiles(d []float64) map[int]float64 {
	out := map[int]float64{}
	if len(d) == 0 {
		return out
	}
	s := append([]float64(nil), d...)
	sort.Float64s(s)
	for _, p := range []int{50, 95, 99} {
		i := (p*len(s)+99)/100 - 1
		out[p] = s[i]
	}
	return out
}

// bodyFor alternates the request bodies (request i uses body i mod n): with two, half the load is each cohort.
func bodyFor(i int, bodies [][]byte) []byte { return bodies[i%len(bodies)] }

// answerLine is one JSON line for -answers-file: the status, and the model and content of a non-streamed answer
// (the mock echoes the routing headers in its content).
func answerLine(status int, body []byte) string {
	var a struct {
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	_ = json.Unmarshal(body, &a)
	content := ""
	if len(a.Choices) > 0 {
		content = a.Choices[0].Message.Content
	}
	b, _ := json.Marshal(map[string]any{"status": status, "model": a.Model, "content": content})
	return string(b)
}

// failure is why one request did not count (#274): a transport error, or the status and the start of the body. A run
// that loses every request must say why.
func failure(err error, status int, body []byte) string {
	if err != nil {
		return "transport: " + err.Error()
	}
	b := strings.Join(strings.Fields(string(body)), " ")
	if len(b) > 200 {
		b = b[:200]
	}
	return fmt.Sprintf("status %d: %s", status, b)
}

// causeSummary is the one line for stderr: the most common causes first, at most max of them.
func causeSummary(causes map[string]int, max int) string {
	if len(causes) == 0 {
		return ""
	}
	keys := make([]string, 0, len(causes))
	for k := range causes {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if causes[keys[i]] != causes[keys[j]] {
			return causes[keys[i]] > causes[keys[j]]
		}
		return keys[i] < keys[j]
	})
	var parts []string
	for _, k := range keys[:min(max, len(keys))] {
		parts = append(parts, fmt.Sprintf("%d x %s", causes[k], k))
	}
	line := "errors by cause: " + strings.Join(parts, "; ")
	if len(keys) > max {
		more := len(keys) - max
		line += fmt.Sprintf("; and %d more cause", more)
		if more > 1 {
			line += "s"
		}
	}
	return line
}

// headers is a repeated -header "Name: value" flag (an MCP session id, an Accept header).
type headers [][2]string

func (h *headers) String() string { return fmt.Sprint(*h) }
func (h *headers) Set(v string) error {
	k, val, ok := strings.Cut(v, ":")
	if !ok || strings.TrimSpace(k) == "" {
		return fmt.Errorf("want Name: value, got %q", v)
	}
	*h = append(*h, [2]string{strings.TrimSpace(k), strings.TrimSpace(val)})
	return nil
}

// dispatch calls send for every tick until the duration has passed or stop is closed; it returns the number sent.
func dispatch(ticks <-chan time.Time, stop <-chan struct{}, start time.Time, dur time.Duration, send func(time.Time)) int {
	n := 0
	for {
		select {
		case <-stop:
			return n
		case now := <-ticks:
			if now.Sub(start) > dur {
				return n
			}
			send(now)
			n++
		}
	}
}

func main() {
	url := flag.String("url", "", "endpoint (required: there is no default, so a run never reaches a cluster that its caller did not name)")
	rate := flag.Float64("rate", 20, "requests per second")
	dur := flag.Duration("duration", 10*time.Minute, "total run time")
	warm := flag.Duration("warmup", 2*time.Minute, "excluded from results")
	tokenFile := flag.String("token-file", "", "file with a bearer token; read again for every request, so a script can refresh it during a long run")
	bodyFile := flag.String("body-file", "", "file with the JSON request body")
	bodyFile2 := flag.String("body-file2", "", "optional second body: requests alternate, and each cohort gets its own percentiles")
	answersFile := flag.String("answers-file", "", "optional: one JSON line per measured request (status, model, content)")
	var extra headers
	flag.Var(&extra, "header", "extra request header, Name: value (repeatable)")
	flag.Parse()
	if *url == "" {
		fmt.Fprintln(os.Stderr, "load: -url is required (the endpoint of the cluster under test, for example http://<host>:<port>/v1/chat/completions)")
		os.Exit(2)
	}
	var bodies [][]byte
	for _, f := range []string{*bodyFile, *bodyFile2} {
		if f == "" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		bodies = append(bodies, b)
	}
	var answers *os.File
	if *answersFile != "" {
		f, err := os.Create(*answersFile)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		defer f.Close()
		answers = f
	}
	var mu sync.Mutex
	lat := make([][]float64, len(bodies))
	offered, completed, errs := make([]int, len(bodies)), make([]int, len(bodies)), make([]int, len(bodies))
	causes := map[string]int{}
	var wg sync.WaitGroup
	start := time.Now()
	tick := time.NewTicker(time.Duration(float64(time.Second) / *rate))
	defer tick.Stop()
	// SIGTERM or SIGINT ends sending early (a test script whose event is over); requests in flight finish and the
	// results are written as after the full duration.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	stop := make(chan struct{})
	go func() { <-sig; close(stop) }()
	i := 0
	dispatch(tick.C, stop, start, *dur, func(now time.Time) {
		cohort := i % len(bodies)
		body := bodyFor(i, bodies)
		i++
		measured := now.Sub(start) >= *warm
		if measured {
			offered[cohort]++
		}
		wg.Add(1)
		go func(sent time.Time) {
			defer wg.Done()
			req, _ := http.NewRequest("POST", *url, bytes.NewReader(body))
			tok, _ := os.ReadFile(*tokenFile)
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
			req.Header.Set("Content-Type", "application/json")
			for _, h := range extra {
				req.Header.Set(h[0], h[1])
			}
			resp, err := http.DefaultClient.Do(req)
			ok := err == nil && resp.StatusCode == 200
			var ms float64
			var rest []byte
			var readErr error
			if ok { // time to first token: the first byte of the streamed body
				one := make([]byte, 1)
				n, rerr := resp.Body.Read(one)
				ok = rerr == nil || (rerr == io.EOF && n == 1)
				if !ok {
					readErr = rerr // an empty or cut-off answer: say so in the failure cause, not just "status 200"
				}
				ms = float64(time.Since(sent).Microseconds()) / 1000
				rest = one[:n]
			}
			status := 0
			if resp != nil {
				status = resp.StatusCode
				more, _ := io.ReadAll(resp.Body)
				rest = append(rest, more...)
				resp.Body.Close()
			}
			mu.Lock()
			defer mu.Unlock()
			if !measured {
				return
			}
			if answers != nil {
				fmt.Fprintln(answers, answerLine(status, rest))
			}
			if ok {
				completed[cohort]++
				lat[cohort] = append(lat[cohort], ms)
			} else {
				errs[cohort]++
				if err == nil && readErr != nil {
					err = fmt.Errorf("reading the answer: %w", readErr)
				}
				causes[failure(err, status, rest)]++
			}
		}(now)
	})
	wg.Wait()
	// stderr, so the one result line per cohort on stdout keeps its format for test/bench.sh
	if l := causeSummary(causes, 5); l != "" {
		fmt.Fprintln(os.Stderr, l)
	}
	for c := range bodies {
		p := percentiles(lat[c])
		prefix := ""
		if len(bodies) > 1 {
			prefix = fmt.Sprintf("cohort%d ", c+1)
		}
		fmt.Printf("%sp50=%.1fms p95=%.1fms p99=%.1fms offered=%d completed=%d errors=%d\n", prefix, p[50], p[95], p[99], offered[c], completed[c], errs[c])
	}
}
