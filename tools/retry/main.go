package main

/*
#include <launch.h>
#include <stdlib.h>
#include <unistd.h>
static int activate(void) {
    int *fds = NULL;
    size_t n = 0;
    if (launch_activate_socket("Listener", &fds, &n) != 0 || n != 1) return -1;
    int fd = fds[0];
    free(fds);
    return fd;
}
*/
import "C"

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

func upstream() *http.Transport {
	return &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 9 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		MaxIdleConnsPerHost: 2, IdleConnTimeout: 12 * time.Second,
		MaxConnsPerHost:       8,
		ResponseHeaderTimeout: 100 * time.Second,
	}
}
func main() {
	path, err := os.Executable()
	if err != nil {
		log.Fatal("missing path")
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(path), "client.sha256"))
	if err != nil || len(raw) != 32 {
		log.Fatal("missing client fingerprint")
	}
	fd := int(C.activate())
	if fd < 0 {
		log.Fatal("missing launchd socket")
	}
	f := os.NewFile(uintptr(fd), "Listener")
	ln, err := net.FileListener(f)
	f.Close()
	if err != nil || ln.Addr().String() != localAddr {
		log.Fatal("invalid listener")
	}
	rt := upstream()
	u, err := url.Parse(os.Getenv("DIEHAO_RETRY_ORIGIN"))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		log.Fatal("DIEHAO_RETRY_ORIGIN must be an HTTPS origin")
	}
	h := &relay{origin: u.String(), keyHash: [32]byte(raw), transport: rt, wait: waitFor, confirm: showRetry}
	srv := http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 118 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 32 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	srv.SetKeepAlivesEnabled(true)
	defer srv.Shutdown(context.Background())
	log.Fatal(srv.Serve(ln))
}
