package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	localAddr   = "127.0.0.1:19627"
	completions = "/v1/chat/completions"
	budget      = 110 * time.Second // Diehao sets a 120s request timeout.
	maxBuffer   = 64 << 20
)

type relay struct {
	origin    string
	transport http.RoundTripper
	keyHash   [32]byte
	wait      func(context.Context, time.Duration) bool
	confirm   func(context.Context) bool
}

func transient(err error) bool {
	var cert *tls.CertificateVerificationError
	var ca x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var mismatch x509.HostnameError
	if errors.As(err, &cert) || errors.As(err, &ca) || errors.As(err, &invalid) || errors.As(err, &mismatch) || errors.Is(err, context.Canceled) {
		return false
	}
	var n net.Error
	if errors.As(err, &n) && n.Timeout() {
		return true
	}
	for _, e := range []error{io.EOF, io.ErrUnexpectedEOF, syscall.ECONNRESET, syscall.ECONNREFUSED, syscall.EPIPE, syscall.ENETUNREACH, syscall.EHOSTUNREACH, syscall.ETIMEDOUT, http.ErrServerClosed} {
		if errors.Is(err, e) {
			return true
		}
	}
	for _, s := range []string{"tls handshake eof", "without sending tls close_notify", "connection reset by peer", "unexpected eof", "server closed idle connection", "tls handshake timeout", "connection closed before response"} {
		if strings.Contains(strings.ToLower(err.Error()), s) {
			return true
		}
	}
	return false
}

func waitFor(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
func pause(value string) time.Duration {
	if n, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(value); err == nil {
		return time.Until(t)
	}
	return 0
}
func showRetry(ctx context.Context) bool {
	// No user or response data enters the dialog. Default and timeout both stop.
	c := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", `set resultBox to display dialog "叠号 API 当前一步的模型请求连续 4 次连接失败。再次请求可能产生额外用量，不会重放此前的电脑操作。" buttons {"停止重试","再试一次"} default button "停止重试" giving up after 25 with title "叠号 · 网络重试"`, "-e", `return (not (gave up of resultBox)) and (button returned of resultBox is "再试一次")`)
	out, err := c.Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}
func failure(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"type": "connection_error", "message": msg}})
}

func (s *relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != localAddr || r.Header.Get("Origin") != "" || r.URL.RawQuery != "" || r.URL.IsAbs() && r.URL.Host != localAddr {
		http.Error(w, "forbidden", 403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/health" {
		w.WriteHeader(204)
		return
	}
	if !(r.Method == "POST" && r.URL.Path == completions || r.Method == "GET" && r.URL.Path == "/v1/models") {
		http.NotFound(w, r)
		return
	}
	auth := r.Header.Get("Authorization")
	if len(r.Header.Values("Authorization")) != 1 || !strings.HasPrefix(auth, "Bearer ") || sha256.Sum256([]byte(strings.TrimPrefix(auth, "Bearer "))) != s.keyHash {
		http.Error(w, "unauthorized", 401)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBuffer))
	if err != nil {
		failure(w, 413, "请求体读取失败或超过 64 MiB")
		return
	}
	var flags struct {
		Stream bool
		Tools  []json.RawMessage
	}
	if r.Method == "POST" && json.Unmarshal(body, &flags) != nil {
		failure(w, 400, "请求格式错误")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()
	until, _ := ctx.Deadline()
	lastHTTP := 0
	for attempt := 1; ; attempt++ {
		if ctx.Err() != nil {
			failure(w, 504, "模型请求超时")
			return
		}
		// A new reader for each attempt. Never repeat a completed tool or any desktop action.
		req, _ := http.NewRequestWithContext(ctx, r.Method, s.origin+r.URL.Path, bytes.NewReader(body))
		req.Header.Set("Authorization", auth)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Diehao-API-local-retry/1")
		if flags.Stream {
			req.Header.Set("Accept", "text/event-stream")
		}
		if attempt > 1 {
			if t, ok := s.transport.(*http.Transport); ok {
				t.CloseIdleConnections()
			}
		}
		status, delay, err := s.once(w, req)
		lastHTTP = status
		if err == nil && status == 0 {
			if attempt > 1 {
				log.Printf("attempt=%d response_delivered", attempt)
			}
			return
		}
		if r.Context().Err() != nil {
			return
		}
		if err != nil && !transient(err) {
			failure(w, 502, "连接或响应校验失败，已停止重试")
			return
		}
		log.Printf("attempt=%d transient_http=%d transport=%T", attempt, status, err)
		remaining := time.Until(until)
		if attempt <= 3 {
			d := max(time.Second<<(attempt-1), delay)
			if remaining < d+3*time.Second || !s.wait(ctx, d) {
				break
			}
		} else if attempt == 4 && status == 0 && len(flags.Tools) > 0 && !flags.Stream && remaining > 10*time.Second {
			prompt, stop := context.WithTimeout(ctx, min(27*time.Second, remaining-6*time.Second))
			ok := s.confirm(prompt)
			stop()
			if !ok {
				break
			}
		} else {
			break
		}
	}
	if status := ctx.Err(); status != nil {
		failure(w, 504, "请求超时，未重放之前的电脑操作")
		return
	}
	if lastHTTP != 0 {
		failure(w, lastHTTP, "上游暂时无法处理请求，已停止重试。请稍后再试。")
		return
	}
	failure(w, 502, "模型请求暂时失败，已停止重试。请核对已执行的操作后再继续。")
}

// once returns a retryable status or a transport error only while the caller has received zero bytes.
func (s *relay) once(w http.ResponseWriter, q *http.Request) (int, time.Duration, error) {
	res, err := s.transport.RoundTrip(q)
	if err != nil {
		return 0, 0, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 408, 429, 500, 502, 503, 504:
		return res.StatusCode, pause(res.Header.Get("Retry-After")), nil
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		failure(w, 502, "上游重定向已阻止")
		return 0, 0, nil
	}
	typ := res.Header.Get("Content-Type")
	if res.StatusCode == 200 && strings.HasPrefix(typ, "text/event-stream") {
		var first [1]byte
		if _, err := io.ReadFull(res.Body, first[:]); err != nil {
			return 0, 0, err
		}
		w.Header().Set("Content-Type", typ)
		w.Header().Set("Cache-Control", "no-store")
		if _, err := w.Write(first[:]); err != nil {
			return 0, 0, nil
		}
		// Once a stream has started, never replay it.
		buf := make([]byte, 32<<10)
		for {
			n, e := res.Body.Read(buf)
			if n > 0 {
				if _, err := w.Write(buf[:n]); err != nil {
					break
				}
				http.NewResponseController(w).Flush()
			}
			if e != nil {
				if e != io.EOF {
					log.Print("partial stream; no replay")
					if _, ok := w.(http.Hijacker); ok {
						panic(http.ErrAbortHandler)
					}
				}
				break
			}
		}
		return 0, 0, nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBuffer+1))
	if err != nil && res.StatusCode == 200 {
		return 0, 0, err
	}
	if len(data) > maxBuffer {
		return 0, 0, errors.New("response too large")
	}
	if res.StatusCode == 200 && !json.Valid(data) {
		return 0, 0, io.ErrUnexpectedEOF
	}
	if typ == "" {
		typ = "application/json"
	}
	w.Header().Set("Content-Type", typ)
	w.WriteHeader(res.StatusCode)
	w.Write(data)
	return 0, 0, nil
}
