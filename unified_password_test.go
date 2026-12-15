package gateway

import (
	"bytes"
	"context"
	"golang.org/x/crypto/bcrypt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnifiedAdministratorEncryptionPassword(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	old, next := "original-admin-password", "replacement-admin-password"
	if err = s.SetAdminPassword(ctx, old); err != nil {
		t.Fatal(err)
	}
	if err = s.SetCredentialProtection(ctx, old, true); err != nil {
		t.Fatal(err)
	}
	key := bytes.Clone(s.dataKey)
	before, _ := s.adminHash(ctx)
	// A competing key replacement must leave both credentials unchanged.
	disk, _ := os.ReadFile(filepath.Join(dir, "master.key"))
	if err = os.WriteFile(filepath.Join(dir, "master.key"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.SetAdminPassword(ctx, next); err == nil {
		t.Fatal("stale key update succeeded")
	}
	after, _ := s.adminHash(ctx)
	if !bytes.Equal(before, after) {
		t.Fatal("password changed after failed key save")
	}
	if err = os.WriteFile(filepath.Join(dir, "master.key"), disk, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.SetAdminPassword(ctx, next); err != nil {
		t.Fatal(err)
	}
	after, _ = s.adminHash(ctx)
	if bcrypt.CompareHashAndPassword(after, []byte(next)) != nil || bytes.Equal(before, after) {
		t.Fatal("administrator password not updated")
	}
	s.Close()
	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.UnlockMasterPassword(old); err == nil {
		t.Fatal("old password unlocked credentials")
	}
	if err = s.UnlockMasterPassword(next); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key, s.dataKey) {
		t.Fatal("data key changed")
	}
	if _, err = LoadHostKey(dir); err != nil {
		t.Fatal(err)
	}
	archive, err := s.ExportBackup(ctx, "unified-backup-password")
	if err != nil {
		t.Fatal(err)
	}
	restoreDir := t.TempDir()
	initial, err := OpenStore(restoreDir)
	if err != nil {
		t.Fatal(err)
	}
	initial.Close()
	if _, err = RestoreBackup(ctx, restoreDir, archive, "unified-backup-password"); err != nil {
		t.Fatal(err)
	}
	restored, err := OpenStore(restoreDir)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err = restored.UnlockMasterPassword(next); err != nil {
		t.Fatal(err)
	}
	restoredHash, err := restored.adminHash(ctx)
	if err != nil || bcrypt.CompareHashAndPassword(restoredHash, []byte(next)) != nil || !bytes.Equal(key, restored.dataKey) {
		t.Fatal("backup lost unified credentials")
	}
	if err = s.SetCredentialProtection(ctx, next, false); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	after, _ = s.adminHash(ctx)
	if bcrypt.CompareHashAndPassword(after, []byte(next)) != nil || s.MasterPasswordStatus().Enabled {
		t.Fatal("disable lost administrator password")
	}
}

func TestDesktopUnifiedPasswordChangeAndRestart(t *testing.T) {
	dir := t.TempDir()
	d, err := OpenDesktop(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	isolateDesktopListener(t, d)
	defer func() { d.Close() }()
	reply := desktopCall(t, d, "POST", "/desktop/setup", map[string]any{"password": testAdminPassword, "encryption": true})
	if reply.Status != 200 {
		t.Fatal(reply)
	}
	loginDesktop(t, d)
	next := "desktop-replacement-password"
	reply = desktopCall(t, d, "POST", "/desktop/password", map[string]string{"current": testAdminPassword, "password": next})
	if reply.Status != 200 {
		t.Fatal(reply)
	}
	if reply = desktopCall(t, d, "GET", "/me", nil); reply.Status != 401 {
		t.Fatal("old login remains valid", reply)
	}
	d.Close()
	d, err = OpenDesktop(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if reply = desktopCall(t, d, "POST", "/login", map[string]string{"username": "alice", "password": next}); reply.Status != 423 {
		t.Fatal("non-admin login allowed while locked", reply)
	}
	if reply = desktopCall(t, d, "POST", "/login", map[string]string{"username": adminUsername, "password": testAdminPassword}); reply.Status != 401 {
		t.Fatal("old password unlocked via login", reply)
	}
	if reply = desktopCall(t, d, "POST", "/login", map[string]string{"username": adminUsername, "password": next}); reply.Status != 200 {
		t.Fatal(reply)
	}
	if d.Info().Listen == "" {
		t.Fatal("desktop listener did not start after login unlock")
	}
	if reply = desktopCall(t, d, "GET", "/me", nil); reply.Status != 200 {
		t.Fatal("login unlock did not sign in administrator", reply)
	}
}

func TestUnifiedLoginUnlocksOnRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetAdminPassword(ctx, testAdminPassword); err != nil {
		t.Fatal(err)
	}
	if err = s.SetCredentialProtection(ctx, testAdminPassword, true); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	web := NewWeb(ctx, s, testSigner(t), "127.0.0.1:2222")
	handler := web.Handler()

	postLogin := func(remote, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "http://localhost/api/login", strings.NewReader(body))
		req.RemoteAddr = remote
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Non-admin user cannot log in while locked.
	if rec := postLogin("127.0.0.1:10", `{"username":"alice","password":"any"}`); rec.Code != 423 {
		t.Fatalf("expected 423 for non-admin while locked, got %d", rec.Code)
	}
	// Remote HTTP cannot unlock via login.
	if rec := postLogin("192.0.2.1:10", `{"username":"ssh-admin","password":"`+testAdminPassword+`"}`); rec.Code != 403 {
		t.Fatalf("expected 403 for remote HTTP login unlock, got %d", rec.Code)
	}
	// Wrong admin password fails and keeps vault locked.
	if rec := postLogin("127.0.0.1:10", `{"username":"ssh-admin","password":"wrong-password"}`); rec.Code != 401 || !s.MasterPasswordStatus().Locked {
		t.Fatalf("expected 401 and locked state, got %d locked=%v", rec.Code, s.MasterPasswordStatus().Locked)
	}
	// Correct admin password unlocks and signs in in one request.
	rec := postLogin("127.0.0.1:10", `{"username":"ssh-admin","password":"`+testAdminPassword+`"}`)
	if rec.Code != 200 || s.MasterPasswordStatus().Locked {
		t.Fatalf("expected 200 and unlocked state, got %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != cookieName {
		t.Fatalf("expected session cookie, got %v", cookies)
	}
	meReq := httptest.NewRequest("GET", "http://localhost/api/me", nil)
	meReq.RemoteAddr = "127.0.0.1:10"
	meReq.AddCookie(cookies[0])
	meRec := httptest.NewRecorder()
	handler.ServeHTTP(meRec, meReq)
	if meRec.Code != 200 {
		t.Fatalf("expected /api/me 200 after login unlock, got %d", meRec.Code)
	}
}

func TestUnifiedUnlockIssuesAdminSessionOnce(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetAdminPassword(ctx, testAdminPassword); err != nil {
		t.Fatal(err)
	}
	if err = s.SetCredentialProtection(ctx, testAdminPassword, true); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	web := NewWeb(ctx, s, testSigner(t), "127.0.0.1:2222")
	handler := web.Handler()

	// Unlock with the unified administrator password signs in the administrator in one step.
	req := httptest.NewRequest("POST", "http://localhost/api/unlock", strings.NewReader(`{"password":"`+testAdminPassword+`"}`))
	req.RemoteAddr = "127.0.0.1:10"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("unlock failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != cookieName {
		t.Fatalf("expected session cookie on unified unlock, got %v", cookies)
	}

	meReq := httptest.NewRequest("GET", "http://localhost/api/me", nil)
	meReq.RemoteAddr = "127.0.0.1:10"
	meReq.AddCookie(cookies[0])
	meRec := httptest.NewRecorder()
	handler.ServeHTTP(meRec, meReq)
	if meRec.Code != 200 {
		t.Fatalf("expected /api/me to succeed after unified unlock, got %d %s", meRec.Code, meRec.Body.String())
	}

	// Once already unlocked, calling /api/unlock again must not issue a new session.
	againReq := httptest.NewRequest("POST", "http://localhost/api/unlock", strings.NewReader(`{"password":"any-password"}`))
	againReq.RemoteAddr = "127.0.0.1:10"
	againReq.Header.Set("Content-Type", "application/json")
	againRec := httptest.NewRecorder()
	handler.ServeHTTP(againRec, againReq)
	if againRec.Code != 200 {
		t.Fatalf("second unlock failed: %d", againRec.Code)
	}
	if len(againRec.Result().Cookies()) != 0 {
		t.Fatalf("already-unlocked /api/unlock issued a session cookie")
	}
}

func TestUnifiedEnvelopeAuthenticatesAdminHash(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte(testAdminPassword), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := wrapUnifiedMasterKey(make([]byte, 32), testAdminPassword, hash)
	if err != nil {
		t.Fatal(err)
	}
	envelope[30] ^= 1
	if _, err = unwrapMasterKey(envelope, testAdminPassword); err == nil {
		t.Fatal("tampered hash accepted")
	}
}
