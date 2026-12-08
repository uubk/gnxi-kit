// Package testkit has helpers shared by the tests of several packages.
package testkit

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

// waitLimit bounds Eventually.
const waitLimit = 3 * time.Second

// Eventually waits until cond holds, and fails the test when it does not
// within a few seconds.
func Eventually(t testing.TB, what string, cond func() bool) {
	t.Helper()
	Within(t, waitLimit, what, cond)
}

// Within waits until cond holds, and fails the test when it does not within
// limit.
func Within(t testing.TB, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// Buffer is a buffer that several goroutines write, such as a log.
type Buffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *Buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *Buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
