package auth

import "testing"

// Phase 2am: the token store's snapshot/restore seam —
// the server layer persists Sessions() output and hands
// it back to Restore after a restart, so a restart no
// longer signs every client out.

func TestStoreSessionsRestoreRoundTrip(t *testing.T) {
	store := NewStore()
	info := ClientInfo{Client: "JellyCon", Device: "TV", DeviceID: "dev-1", Version: "2.0.0"}
	one, err := store.Create("testuser", info)
	if err != nil {
		t.Fatal(err)
	}
	two, err := store.Create("testuser", info)
	if err != nil {
		t.Fatal(err)
	}

	snap := store.Sessions()
	if len(snap) != 2 {
		t.Fatalf("snapshot carries %d sessions, want 2", len(snap))
	}
	// The snapshot is copies: mutating it must not reach
	// the live store.
	snap[0].Token = "forged"
	if _, ok := store.Lookup("forged"); ok {
		t.Error("snapshot mutation reached the live store")
	}

	fresh := NewStore()
	fresh.Restore(store.Sessions())
	for _, want := range []*Session{one, two} {
		got, ok := fresh.Lookup(want.Token)
		if !ok {
			t.Errorf("restored store lost token for device %s", want.DeviceID)
			continue
		}
		if got.UserID != want.UserID || got.Client != want.Client || !got.CreatedAt.Equal(want.CreatedAt) {
			t.Errorf("restored session = %+v, want %+v", got, want)
		}
	}

	// Restore skips tokenless entries and never clobbers
	// a live record with a stale copy.
	stale := *one
	stale.Client = "StaleClient"
	fresh.Restore([]Session{{Token: ""}, stale})
	got, _ := fresh.Lookup(one.Token)
	if got.Client == "StaleClient" {
		t.Error("Restore clobbered a live session with a stale copy")
	}
}
