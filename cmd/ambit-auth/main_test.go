package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/craftsman-apps/ambit/internal/oauth"
)

func TestAdminProxyServerLimits(t *testing.T) {
	s := adminProxyServer(":4445", http.NotFoundHandler())
	if s.ReadHeaderTimeout != 10*time.Second || s.ReadTimeout != 30*time.Second || s.WriteTimeout != 30*time.Second || s.IdleTimeout != 60*time.Second || s.MaxHeaderBytes != 32<<10 {
		t.Fatalf("limits: header %v, read %v, write %v, idle %v, header bytes %d", s.ReadHeaderTimeout, s.ReadTimeout, s.WriteTimeout, s.IdleTimeout, s.MaxHeaderBytes)
	}
	// headers over the limit are refused before the handler runs
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	ts.Config.MaxHeaderBytes = s.MaxHeaderBytes
	ts.Start()
	defer ts.Close()
	req, _ := http.NewRequest("GET", ts.URL, nil)
	req.Header.Set("X-Big", strings.Repeat("a", 64<<10))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestHeaderFieldsTooLarge {
		t.Fatalf("64 KiB of headers: HTTP %d, want 431", resp.StatusCode)
	}
}

func TestPublicFrontServerLimits(t *testing.T) {
	s := publicFrontServer(":4444", http.NotFoundHandler())
	if s.ReadHeaderTimeout != 5*time.Second || s.ReadTimeout != 30*time.Second || s.WriteTimeout != 60*time.Second || s.IdleTimeout != 120*time.Second || s.MaxHeaderBytes != 16<<10 {
		t.Fatalf("limits: header %v, read %v, write %v, idle %v, header bytes %d", s.ReadHeaderTimeout, s.ReadTimeout, s.WriteTimeout, s.IdleTimeout, s.MaxHeaderBytes)
	}
}

// #908: headers over the limit get 431 before the handler of the front runs.
func TestPublicFrontServerRefusesLargeHeaders(t *testing.T) {
	var ran atomic.Bool
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { ran.Store(true) }))
	ts.Config.MaxHeaderBytes = publicFrontServer(":4444", nil).MaxHeaderBytes
	ts.Start()
	defer ts.Close()
	for size, want := range map[int]int{8 << 10: 200, 32 << 10: http.StatusRequestHeaderFieldsTooLarge} {
		ran.Store(false)
		req, _ := http.NewRequest("GET", ts.URL, nil)
		req.Header.Set("X-Big", strings.Repeat("a", size))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want || ran.Load() != (want == 200) {
			t.Fatalf("%d bytes of headers: HTTP %d (handler ran: %v), want %d", size, resp.StatusCode, ran.Load(), want)
		}
	}
}

// #880: the admin proxy's server holds a limited number of connections (the listener), and cuts an answer that is not sent within WriteTimeout.
func TestAdminProxyServerLimitsConnectionsAndWrites(t *testing.T) {
	if adminProxyMaxConns != 256 {
		t.Fatalf("adminProxyMaxConns is %d: the memory estimate in its comment assumes 256", adminProxyMaxConns)
	}
	srv := adminProxyServer("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			time.Sleep(500 * time.Millisecond) // the proxy's answer comes late (Hydra is slow)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	srv.WriteTimeout = 200 * time.Millisecond // the real value (30 s) is checked in TestAdminProxyServerLimits
	ln, err := oauth.LimitListen("127.0.0.1:0", 2)
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	defer srv.Close()
	addr := ln.Addr().String()

	if resp, err := http.Get("http://" + addr + "/slow"); err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("an answer after the write timeout reached the caller: %d %q", resp.StatusCode, b)
	}
	// two connections that send nothing hold both places; a third is not served until one ends
	var held []net.Conn
	for i := 0; i < 2; i++ {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	time.Sleep(100 * time.Millisecond)
	third := make(chan string, 1)
	go func() {
		c := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := c.Get("http://" + addr + "/fast")
		if err != nil {
			third <- err.Error()
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		third <- string(b)
	}()
	select {
	case got := <-third:
		t.Fatalf("a third connection was served while two were held: %q", got)
	case <-time.After(300 * time.Millisecond):
	}
	held[0].Close()
	select {
	case got := <-third:
		if got != "ok" {
			t.Fatalf("the third connection after one ended: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the third connection was not served after a place was free")
	}
}
