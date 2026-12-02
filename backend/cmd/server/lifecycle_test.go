package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

func TestSystemMaintenanceDuringUpdateAndShutdown(t *testing.T) {
	var calls atomic.Int32
	entered, finish := make(chan struct{}), make(chan struct{})
	l := lifecycle{restart: make(chan struct{}), update: func(context.Context) (bool, error) { calls.Add(1); close(entered); <-finish; return true, nil }}
	result := make(chan error, 1)
	go func() { result <- l.request(t.Context(), true) }()
	<-entered
	if l.request(t.Context(), false) == nil || l.request(t.Context(), true) == nil {
		t.Fatal("overlapping operation accepted")
	}
	select {
	case <-l.restart:
		t.Fatal("restart before update completed")
	default:
	}
	close(finish)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	<-l.restart
	if err := l.request(t.Context(), true); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
	for _, e := range []error{nil, errors.New("update failed")} {
		ctrl := lifecycle{restart: make(chan struct{}), update: func(context.Context) (bool, error) { return false, e }}
		if err := ctrl.request(t.Context(), true); !errors.Is(err, e) {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if ctrl.request(ctx, false) == nil {
			t.Fatal("accepted after stop")
		}
		select {
		case <-ctrl.restart:
			t.Fatal("restarted without completed update")
		default:
		}
	}
}
