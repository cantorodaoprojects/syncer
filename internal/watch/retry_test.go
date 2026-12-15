package watch

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// Tras un fallo, Run reintenta solo, sin que haga falta ningún cambio nuevo.
func TestRunRetriesAfterFailure(t *testing.T) {
	old := retryDelays
	retryDelays = []time.Duration{30 * time.Millisecond}
	defer func() { retryDelays = old }()

	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	third := make(chan struct{})
	finished := make(chan struct{})

	go func() {
		defer close(finished)
		Run(ctx, root, 50*time.Millisecond, func() error {
			switch calls.Add(1) {
			case 1, 2:
				return errors.New("archivo en uso por otro programa")
			case 3:
				close(third)
			}
			return nil
		}, func(string, ...any) {})
	}()

	select {
	case <-third:
	case <-time.After(5 * time.Second):
		cancel()
		<-finished
		t.Fatalf("no se reintentó tras el fallo (llamadas: %d)", calls.Load())
	}
	cancel()
	<-finished
}
