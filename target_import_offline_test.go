package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
)

func TestImportWithoutFingerprintIsDisabledUntilVerified(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)
	ctx := context.Background()
	in := f.input
	in.ID, in.RelayUser, in.HostFingerprint = "", "relay-offline", ""
	in.User = "offline-user"
	response := f.request(t, "POST", "/api/import/commit", importRequest{Rows: []PutInput{in}}, nil)
	var result struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil || response.StatusCode != 200 || len(result.IDs) != 1 {
		t.Fatalf("offline import failed: status=%d err=%v", response.StatusCode, err)
	}
	id := result.IDs[0]
	target, err := f.store.Get(ctx, id)
	if err != nil || target.Enabled || target.HostFingerprint != "" {
		t.Fatalf("unverified import must remain disabled: %v", err)
	}
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 4000}
	if _, err = f.store.authenticate(ctx, target.RelayUser, []byte(in.RelayPassword), addr); !errors.Is(err, ErrDenied) {
		t.Fatal("disabled import accepted relay authentication")
	}
	for _, endpoint := range []string{"terminal", "resources"} {
		if response := f.request(t, "GET", "/api/targets/"+id+"/"+endpoint, nil, nil); response.StatusCode != 403 {
			t.Fatalf("disabled import allowed %s: %d", endpoint, response.StatusCode)
		}
	}
	if response := f.request(t, "POST", "/api/targets/"+id+"/files", map[string]string{"op": "list"}, nil); response.StatusCode != 403 {
		t.Fatalf("disabled import allowed files: %d", response.StatusCode)
	}
	// Editing a saved offline machine must preserve its credentials.
	edit := PutInput{Target: target}
	edit.Name = "Offline machine renamed"
	if _, err = f.store.PutTarget(ctx, edit); err != nil {
		t.Fatalf("cannot edit disabled machine without fingerprint: %v", err)
	}
	edit.Revision = 0
	edit.Enabled = true
	if _, err = f.store.PutTarget(ctx, edit); err == nil {
		t.Fatal("enabled a machine without a fingerprint")
	}
	stored, err := f.store.Get(ctx, id)
	if err != nil || stored.Enabled {
		t.Fatal("failed enable changed the saved target")
	}
	edit.HostFingerprint = f.input.HostFingerprint
	if _, err = f.store.PutTarget(ctx, edit); err != nil {
		t.Fatalf("cannot enable verified machine: %v", err)
	}
	if _, err = f.store.authenticate(ctx, target.RelayUser, []byte(in.RelayPassword), addr); err != nil {
		t.Fatalf("relay credentials did not survive verification: %v", err)
	}
}

func TestImportMixedFingerprintStatesAndAtomicValidation(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	a := testInput(t)
	a.Host, a.RelayUser = "192.0.2.20", "relay-verified"
	b := a
	b.Host, b.RelayUser, b.HostFingerprint = "192.0.2.21", "relay-unverified", ""
	raw, _ := json.Marshal([]PutInput{a, b})
	rows, err := s.PreviewImport(ctx, "json", string(raw))
	if err != nil || len(rows) != 2 {
		t.Fatalf("mixed preview failed: %v", err)
	}
	for _, row := range rows {
		if row.Blocked || len(row.Issues) != 0 {
			t.Fatal("valid offline import was reported as invalid")
		}
	}
	bad := b
	bad.Enabled, bad.HostFingerprint = false, "SHA256:invalid"
	if _, err = s.ImportTargets(ctx, []PutInput{a, bad}); err == nil {
		t.Fatal("invalid fingerprint was accepted")
	}
	all, err := s.List(ctx)
	if err != nil || len(all) != 0 {
		t.Fatal("failed batch left partial records")
	}
	ids, err := s.ImportTargets(ctx, []PutInput{a, b})
	if err != nil || len(ids) != 2 {
		t.Fatalf("mixed import failed: %v", err)
	}
	for i, id := range ids {
		target, err := s.Get(ctx, id)
		if err != nil || target.Enabled != (i == 0) {
			t.Fatal("mixed import did not preserve fingerprint states")
		}
	}
}
