package gate

import (
	"github.com/redis/go-redis/v9"
	"testing"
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
