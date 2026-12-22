package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestRealDisconnects(t *testing.T) {
	// Local TLS peer drops the first request, truncates the second, then returns valid JSON.
	var count atomic.Int32
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		data, _ := io.ReadAll(q.Body)
		if string(data) != msg {
			t.Error("body changed")
		}
		switch count.Add(1) {
		case 1:
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
		case 2:
			w.Header().Set("Content-Length", "500")
			io.WriteString(w, "{")
		case 3:
			io.WriteString(w, result)
		default:
			t.Error("duplicate request")
		}
	}))
	defer peer.Close()
	addr, _ := url.Parse(peer.URL)
	s, r := setup(func(q *http.Request) (*http.Response, error) {
		q.URL.Host = addr.Host
		return peer.Client().Transport.RoundTrip(q)
	})
	w := run(s, r)
	if count.Load() != 3 || w.Code != 200 || w.Body.String() != result {
		t.Fatalf("attempts=%d response=%d", count.Load(), w.Code)
	}
}
func TestBackoffDeadline(t *testing.T) {
	n := 0
	s, r := setup(func(*http.Request) (*http.Response, error) {
		n++
		v := response(429, "")
		v.Header.Set("Retry-After", "600")
		return v, nil
	})
	s.wait = func(context.Context, time.Duration) bool { t.Fatal("wait longer than client deadline"); return true }
	if w := run(s, r); w.Code != 429 || n != 1 {
		t.Fatal(n, w.Code)
	}
}
func TestTimeoutCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitFor(ctx, time.Second) {
		t.Fatal("stop was ignored")
	}
}

func TestRealTLSHandshakeEOF(t *testing.T) {
	// No HTTP request can arrive at the first endpoint. The second hop is a loopback TLS fixture.
	drop, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer drop.Close()
	go func() {
		c, err := drop.Accept()
		if err == nil {
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(2 * time.Second))
			buf := make([]byte, 4096)
			c.Read(buf)
		}
	}()
	var received atomic.Int32
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received.Add(1); io.WriteString(w, result) }))
	defer peer.Close()
	addr, _ := url.Parse(peer.URL)
	n := 0
	s, r := setup(func(q *http.Request) (*http.Response, error) {
		n++
		if n == 1 {
			q.URL.Host = drop.Addr().String()
		} else {
			q.URL.Host = addr.Host
		}
		return peer.Client().Transport.RoundTrip(q)
	})
	s.wait = waitFor
	start := time.Now()
	w := run(s, r)
	if n != 2 || time.Since(start) < time.Second || received.Load() != 1 || w.Body.String() != result {
		t.Fatal(n, received.Load(), w.Code)
	}
}
