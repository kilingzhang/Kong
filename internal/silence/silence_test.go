package silence

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestWatchEndsOnlyOnSilence(t *testing.T) {
	const limit = 200 * time.Millisecond
	ctx, heard, stop := Watch(context.Background(), limit)
	defer stop()
	slow := Reader(iotest.OneByteReader(strings.NewReader("0123456789")), func() {
		heard()
		time.Sleep(50 * time.Millisecond)
	})
	if _, err := io.ReadAll(slow); err != nil || ctx.Err() != nil {
		t.Fatalf("ended while data arrived: %v, %v", err, context.Cause(ctx))
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("silence did not end it")
	}
	if err, ok := Ended(ctx); !ok || err.Limit != limit {
		t.Fatalf("ended by %v, want silence", context.Cause(ctx))
	}
}

func TestStoppedWatchIsNotSilence(t *testing.T) {
	ctx, _, stop := Watch(context.Background(), time.Hour)
	stop()
	if _, ok := Ended(ctx); ok || ctx.Err() == nil {
		t.Fatalf("after stop: %v, %v", ctx.Err(), context.Cause(ctx))
	}
}
