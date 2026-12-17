package gate

import (
	"context"
	"github.com/redis/go-redis/v9"
	"sync"
	"testing"
	"time"
)

func TestBulkAdmission(t *testing.T) {
	g := setup(t, "http://localhost")
	tenant := g.live.Load().Tenants[0]
	tenant.TPM = 100
	tenant.RPM = 3
	tenant.SSE = 2
	entries := []admission{}
	for _, amount := range []int64{40, 70, 50, 5} {
		q := g.ticket(tenant, "", true)
		entries = append(entries, admission{q, amount, nil, make(chan *redis.Cmd, 1)})
	}
	if !g.reserveGroup(t.Context(), entries) {
		t.Fatal("eligible group was skipped")
	}
	for i, want := range []string{"", "tpm", "", "sse"} {
		got, err := (<-entries[i].reply).Text()
		if err != nil || got != want {
			t.Fatalf("index %d: got %q err %v", i, got, err)
		}
	}
	for _, key := range []string{entries[0].ticket.keys[0], entries[0].ticket.keys[3]} {
		if g.db.ZCard(t.Context(), key).Val() != 2 {
			t.Fatal("incorrect occupancy")
		}
	}
	if g.db.HGet(t.Context(), entries[0].ticket.keys[1], "balance").Val() != "10" {
		t.Fatal("invalid debit")
	}
	entries[1].ticket.session = 1
	if g.reserveGroup(t.Context(), entries) {
		t.Fatal("session bypassed budget check")
	}
	entries[1].ticket.session = 0
	entries[1].ticket.t.ID = "other"
	if g.reserveGroup(t.Context(), entries) {
		t.Fatal("tenants mixed")
	}
}
func TestAdmitLoopDrainsOnShutdown(t *testing.T) {
	g := setup(t, "http://localhost")
	g.pending = make(chan admission, 32)
	g.admitDone = make(chan struct{})
	tenant := g.live.Load().Tenants[0]

	// Pre-enqueue items before canceling context so drainPending must reply to them.
	queued := make([]admission, 4)
	for i := range queued {
		queued[i] = admission{ticket: g.ticket(tenant, "", false), amount: 10, reply: make(chan *redis.Cmd, 1)}
		g.pending <- queued[i]
	}
	g.stop()
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() { g.admitLoop(g.ctx) })
	}
	go func() {
		workers.Wait()
		close(g.admitDone)
	}()
	<-g.admitDone
	for i, item := range queued {
		select {
		case cmd := <-item.reply:
			if cmd.Err() == nil {
				t.Fatalf("queued item %d unexpectedly succeeded after shutdown", i)
			}
		case <-time.After(time.Second):
			t.Fatalf("queued item %d never drained on shutdown", i)
		}
	}

	// Any caller racing after shutdown must unblock promptly rather than deadlock.
	done := make(chan error, 1)
	go func() {
		q := g.ticket(tenant, "", false)
		_, err := q.run(context.Background(), "reserve", 10, 0)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation error after shutdown")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("q.run blocked after gateway shutdown")
	}
}
