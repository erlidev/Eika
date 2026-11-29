package server

import (
	"testing"
	"time"
)

func TestComputerLocksSerializeOneComputerOnly(t *testing.T) {
	var l computerLocks
	unlockA := l.lock("a")

	other := make(chan struct{})
	go func() { l.lock("b")(); close(other) }()
	select {
	case <-other:
	case <-time.After(5 * time.Second):
		t.Fatal("computer b waited on computer a's lock")
	}

	same := make(chan struct{})
	go func() { l.lock("a")(); close(same) }()
	select {
	case <-same:
		t.Fatal("computer a was locked twice at once")
	case <-time.After(50 * time.Millisecond):
	}
	unlockA()
	select {
	case <-same:
	case <-time.After(5 * time.Second):
		t.Fatal("computer a stayed locked after its release")
	}
}
