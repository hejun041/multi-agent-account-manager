package main

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"
)

const msg = `{"model":"test-model","messages":[{"role":"tool","content":"Already done"}],"stream":false,"tools":[{"type":"function"}]}`
const result = `{"choices":[{"message":{"tool_calls":[{"id":"demo"}]}}]}`

type transport func(*http.Request) (*http.Response, error)

func (fn transport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }
func response(code int, s string) *http.Response {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(s)), Header: http.Header{"Content-Type": {"application/json"}}}
}
func setup(rt transport) (*relay, *http.Request) {
	r := httptest.NewRequest("POST", "http://127.0.0.1:19627/v1/chat/completions", strings.NewReader(msg))
	r.Header.Set("Authorization", "Bearer fake")
	r.Header.Set("Cookie", "do-not-copy")
	s := &relay{origin: "https://example.org", transport: rt, keyHash: sha256.Sum256([]byte("fake")), wait: func(context.Context, time.Duration) bool { return true }, confirm: func(context.Context) bool { return false }}
	return s, r
}
func run(s *relay, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}
func TestThreeDisconnects(t *testing.T) {
	fails := []error{errors.New("tls handshake eof"), syscall.ECONNRESET, errors.New("peer closed connection without sending TLS close_notify")}
	n := 0
	s, r := setup(func(q *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(q.Body)
		if string(b) != msg || q.URL.String() != "https://example.org/v1/chat/completions" || q.Header.Get("Cookie") != "" || q.Header.Get("Authorization") != "Bearer fake" {
			t.Fatal("wrong upstream request")
		}
		n++
		if n <= 3 {
			return nil, fails[n-1]
		}
		return response(200, result), nil
	})
	var waits []time.Duration
	s.wait = func(_ context.Context, d time.Duration) bool { waits = append(waits, d); return true }
	w := run(s, r)
	if w.Code != 200 || w.Body.String() != result || n != 4 || fmt.Sprint(waits) != "[1s 2s 4s]" {
		t.Fatal(w.Code, n, waits)
	}
}
func TestManualRetryBound(t *testing.T) {
	for _, resume := range []bool{true, false} {
		n, asked := 0, 0
		s, r := setup(func(q *http.Request) (*http.Response, error) { n++; return nil, io.ErrUnexpectedEOF })
		s.confirm = func(context.Context) bool { asked++; return resume }
		w := run(s, r)
		if w.Code != 502 || asked != 1 || n != map[bool]int{true: 5, false: 4}[resume] {
			t.Fatal(n, asked, w.Code)
		}
	}
}
func TestNoRetry(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404, 422, 307, 200, 0} {
		n := 0
		s, r := setup(func(q *http.Request) (*http.Response, error) {
			n++
			if code == 0 {
				return nil, x509.UnknownAuthorityError{}
			}
			return response(code, result), nil
		})
		s.confirm = func(context.Context) bool { t.Fatal("unexpected prompt"); return true }
		run(s, r)
		if n != 1 {
			t.Fatal(n)
		}
	}
}
func TestStatusRetry(t *testing.T) {
	for _, code := range []int{408, 429, 500, 502, 503, 504} {
		n := 0
		s, r := setup(func(*http.Request) (*http.Response, error) {
			n++
			if n == 2 {
				return response(200, result), nil
			}
			v := response(code, "")
			v.Header.Set("Retry-After", "3")
			return v, nil
		})
		s.wait = func(_ context.Context, d time.Duration) bool {
			if d < 3*time.Second {
				t.Fatal(d)
			}
			return true
		}
		if run(s, r).Code != 200 || n != 2 {
			t.Fatal(code, n)
		}
	}
}
func TestPartialBody(t *testing.T) {
	for _, stream := range []bool{true, false} {
		n := 0
		s, r := setup(func(*http.Request) (*http.Response, error) {
			n++
			if n == 1 {
				v := response(200, "")
				v.Body = io.NopCloser(io.MultiReader(strings.NewReader("partial"), badRead{}))
				if stream {
					v.Header.Set("Content-Type", "text/event-stream")
				}
				return v, nil
			}
			return response(200, result), nil
		})
		w := run(s, r)
		if stream && (n != 1 || w.Body.String() != "partial") || !stream && (n != 2 || w.Body.String() != result) {
			t.Fatal(stream, n, w.Body.String())
		}
	}
}

type badRead struct{}

func (badRead) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
func TestCancel(t *testing.T) {
	n := 0
	s, r := setup(func(*http.Request) (*http.Response, error) { n++; return nil, syscall.ECONNRESET })
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s.wait = func(context.Context, time.Duration) bool { cancel(); return true }
	run(s, r.WithContext(ctx))
	if n != 1 {
		t.Fatal(n)
	}
}
func TestAccess(t *testing.T) {
	for _, k := range []int{0, 1, 2, 3, 4} {
		s, r := setup(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected upstream"); return nil, nil })
		switch k {
		case 0:
			r.Header.Set("Authorization", "Bearer other")
		case 1:
			r.URL.Path = "/v1/anything"
		case 2:
			r.Host = "other"
		case 3:
			r.Header.Set("Origin", "https://example.com")
		case 4:
			r.Method = "DELETE"
		}
		if run(s, r).Code < 400 {
			t.Fatal(k)
		}
	}
}
