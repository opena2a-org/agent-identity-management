package main

import (
	"bytes"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
)

// logCapture holds what the standard logger writes while a test runs. A
// goroutine the test did not start, a request handler's or a background
// job's, may still log while the test reads the text, so Write and every
// read take the same lock. Every test of this package that reads the
// standard logger's lines reads them through a logCapture.
type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *logCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

// String returns the text logged so far.
func (c *logCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// Len returns the number of bytes logged so far.
func (c *logCapture) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Len()
}

// Reset drops the text logged so far.
func (c *logCapture) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.buf.Reset()
}

// lines returns the lines logged so far that contain marker.
func (c *logCapture) lines(marker string) []string {
	var lines []string
	for _, line := range strings.Split(c.String(), "\n") {
		if strings.Contains(line, marker) {
			lines = append(lines, line)
		}
	}
	return lines
}

// captureLog sends the standard logger's lines, with no flags, to a
// logCapture until the test ends.
func captureLog(t *testing.T) *logCapture {
	t.Helper()
	logged := &logCapture{}
	flags, out := log.Flags(), log.Writer()
	log.SetFlags(0)
	log.SetOutput(logged)
	t.Cleanup(func() {
		log.SetFlags(flags)
		log.SetOutput(out)
	})
	return logged
}

// A goroutine logs lines while the test reads the capture many times. Every
// read takes the capture's lock, so the race detector finds no race, and once
// the goroutine is done the capture holds each line once, in order.
func TestLogCapture_ReadsWhileAnotherGoroutineLogs(t *testing.T) {
	logged := captureLog(t)
	const written = 500
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range written {
			log.Printf("capture line %d", i)
		}
	}()

	reading := true
	for reads := 0; reading || reads < 1000; reads++ {
		select {
		case <-done:
			reading = false
		default:
		}
		_ = logged.String()
		_ = logged.Len()
		_ = logged.lines("capture line ")
	}

	lines := logged.lines("capture line ")
	if len(lines) != written {
		t.Fatalf("the capture holds %d lines, want %d", len(lines), written)
	}
	for i, line := range lines {
		if want := fmt.Sprintf("capture line %d", i); line != want {
			t.Fatalf("line %d is %q, want %q", i, line, want)
		}
	}
}
