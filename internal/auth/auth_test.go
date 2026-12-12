package auth

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TestParseMediaBrowserHeader pins the header contract
// JellyCon speaks: comma-separated key="value" pairs after
// the MediaBrowser scheme, quoted values allowed to carry
// commas of their own.
func TestParseMediaBrowserHeader(t *testing.T) {
	info, ok := ParseMediaBrowserHeader(`MediaBrowser Client="JellyCon", Device="TV, Living Room", DeviceId="abc-123", Version="2.0.0", Token="deadbeef"`)
	if !ok {
		t.Fatal("MediaBrowser header not recognised")
	}
	if info.Client != "JellyCon" || info.Device != "TV, Living Room" || info.DeviceID != "abc-123" || info.Version != "2.0.0" || info.Token != "deadbeef" {
		t.Errorf("parsed identity wrong: %+v", info)
	}
	if _, ok := ParseMediaBrowserHeader("Bearer xyz"); ok {
		t.Error("non-MediaBrowser header accepted")
	}
	if _, ok := ParseMediaBrowserHeader(""); ok {
		t.Error("empty header accepted")
	}
}

// TestClientFromRequestPrecedence: the token rides in the
// authorization header when present, and the bare token
// headers fill it when it is not.
func TestClientFromRequestPrecedence(t *testing.T) {
	req := httptest.NewRequest("GET", "/Items", nil)
	req.Header.Set("X-Emby-Authorization", `MediaBrowser Client="JellyCon", Device="TV", DeviceId="d1", Version="2.0"`)
	req.Header.Set("X-Emby-Token", "tok-1")
	info := ClientFromRequest(req)
	if info.Client != "JellyCon" || info.Token != "tok-1" {
		t.Errorf("X-Emby pair not read: %+v", info)
	}
	req.Header.Set("Authorization", `MediaBrowser Client="Kodi", Device="TV", DeviceId="d2", Version="21", Token="tok-2"`)
	info = ClientFromRequest(req)
	if info.Client != "Kodi" || info.Token != "tok-2" {
		t.Errorf("Authorization header did not win: %+v", info)
	}
}

// TestPasswordHashAndCheck: the stored form is a hash, the
// check is exact, and an unconfigured password accepts any
// attempt (the passwordless account).
func TestPasswordHashAndCheck(t *testing.T) {
	h := HashPassword("hunter2")
	if h == "hunter2" || !strings.HasPrefix(h, "") || len(h) != 64 {
		t.Errorf("hash shape wrong: %q", h)
	}
	if !CheckPassword(h, "hunter2") {
		t.Error("correct password rejected")
	}
	if CheckPassword(h, "hunter3") {
		t.Error("wrong password accepted")
	}
	if !CheckPassword("", "anything") {
		t.Error("passwordless account rejected a sign-in")
	}
}

// TestStoreRoundtrip: a minted token resolves to its
// session; unknown and empty tokens do not.
func TestStoreRoundtrip(t *testing.T) {
	s := NewStore()
	sess, err := s.Create("testuser", ClientInfo{Client: "JellyCon", Device: "TV", DeviceID: "d1"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if sess.Token == "" || sess.UserID != UserID("testuser") {
		t.Errorf("session shape wrong: %+v", sess)
	}
	got, ok := s.Lookup(sess.Token)
	if !ok || got != sess {
		t.Error("minted token does not resolve")
	}
	if _, ok := s.Lookup("nope"); ok {
		t.Error("unknown token resolved")
	}
	if _, ok := s.Lookup(""); ok {
		t.Error("empty token resolved")
	}
}

// TestUserIDStable: the user Id is a GUID-shaped constant
// per name, case-insensitive in derivation.
func TestUserIDStable(t *testing.T) {
	a, b := UserID("testuser"), UserID("TestUser")
	if a != b {
		t.Errorf("user Id differs by case: %s vs %s", a, b)
	}
	if len(a) != 36 || strings.Count(a, "-") != 4 {
		t.Errorf("user Id not GUID-shaped: %s", a)
	}
}
