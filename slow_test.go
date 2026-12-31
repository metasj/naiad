//go:build !no_guard

package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Texts that arrive slowly are saved, and hold up nobody else's.
func TestSlowConnections(t *testing.T) {
	defer func(d time.Duration) { bodyStall = d }(bodyStall)
	bodyStall = 250 * time.Millisecond
	s, do := setup(t)
	ann, bob := account(t, s, "ann", false), account(t, s, "bob", false)
	srv := httptest.NewServer(s.handler())
	defer srv.Close()
	begin := func(title, size string) net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(30 * time.Second))
		fmt.Fprintf(c, "PUT /w/%s HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n%s\r\n\r\n", title, ann, size)
		return c
	}
	status := func(c net.Conn) int {
		t.Helper()
		w, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		w.Body.Close()
		return w.StatusCode
	}
	large := strings.Repeat("A long line about ploughs.\n", 60000)

	var stopped []net.Conn
	for i := range cap(largeOnes) + 1 {
		size := "Transfer-Encoding: chunked"
		if i%2 == 1 {
			size = "Content-Length: 1500000"
		}
		stopped = append(stopped, begin(fmt.Sprint("Stopped", i), size))
	}
	small := begin("Small", "Content-Length: 1000")
	time.Sleep(50 * time.Millisecond) // until the server has read their heads
	if w, b := do("PUT", "/w/Large", bob, large); w.StatusCode != 204 {
		t.Errorf("a large text beside stopped ones: %d %s", w.StatusCode, b)
	}

	slow := begin("Slow", "Transfer-Encoding: chunked")
	at := time.Now()
	for time.Since(at) < 2*bodyStall {
		fmt.Fprintf(slow, "5\r\nword \r\n")
		time.Sleep(bodyStall / 10)
	}
	fmt.Fprint(slow, "0\r\n\r\n")
	if c := status(slow); c != 204 {
		t.Error("a slow text was not saved:", c)
	}
	if _, b := do("GET", "/w/Slow?raw", "", ""); !strings.HasPrefix(b, "word word") {
		t.Errorf("the slow text: %.40q", b)
	}
	for _, c := range stopped {
		if c := status(c); c != http.StatusRequestTimeout {
			t.Error("a text that stopped arriving:", c)
		}
	}
	status(small) // it was given up as well

	if w, _ := do("PUT", "/w/Large", ann, strings.Repeat("a", mostBody+1)); w.StatusCode != http.StatusRequestEntityTooLarge {
		t.Error("more than 8 MB:", w.StatusCode)
	}
	for range mostArrive {
		begin("Many", "Transfer-Encoding: chunked")
	}
	time.Sleep(50 * time.Millisecond)
	if w, _ := do("PUT", "/w/More", ann, large); w.StatusCode != http.StatusTooManyRequests {
		t.Error("too many at once:", w.StatusCode)
	}
	if w, _ := do("PUT", "/w/More", bob, large); w.StatusCode != 204 {
		t.Error("someone else beside them:", w.StatusCode)
	}
}
