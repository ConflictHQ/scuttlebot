package roommcp

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/conflicthq/scuttlebot/internal/auth"
)

func TestLocalPrincipalMigratesExistingSessions(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "rooms.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	legacy := auth.LegacyTokenFingerprint("legacy-test-token")
	previous := &session{Name: "agent", Nick: "saved-nick", Cursors: map[string]int64{"room": 42}}
	if err := store.save(legacy, previous); err != nil {
		t.Fatal(err)
	}
	owner, err := store.LocalPrincipal("legacy-test-token")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(owner, "v2:") || owner == legacy {
		t.Fatalf("unexpected derived owner: %q", owner)
	}
	got, err := store.load(owner, "agent")
	if err != nil || got.Nick != "saved-nick" || got.Cursors["room"] != 42 {
		t.Fatalf("session not preserved: %+v, %v", got, err)
	}
	if _, err := store.load(legacy, "agent"); err == nil {
		t.Fatal("legacy row remains after migration")
	}
	again, err := store.LocalPrincipal("legacy-test-token")
	if err != nil || again != owner {
		t.Fatalf("owner was not stable: %q, %v", again, err)
	}
	other, err := store.LocalPrincipal("another-test-token")
	if err != nil || other == owner {
		t.Fatalf("different token shares owner: %q, %v", other, err)
	}
}

func TestLocalPrincipalDoesNotOverwriteConflictingRows(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "rooms.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	owner, err := store.LocalPrincipal("test-token")
	if err != nil {
		t.Fatal(err)
	}
	legacy := auth.LegacyTokenFingerprint("test-token")
	for principal, nick := range map[string]string{legacy: "legacy", owner: "current"} {
		if err := store.save(principal, &session{Name: "agent", Nick: nick}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.LocalPrincipal("test-token"); err == nil {
		t.Fatal("conflicting owner migration succeeded")
	}
	for principal, want := range map[string]string{legacy: "legacy", owner: "current"} {
		got, err := store.load(principal, "agent")
		if err != nil || got.Nick != want {
			t.Fatalf("row overwritten: %+v, %v", got, err)
		}
	}
}
