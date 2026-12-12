package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Phase 2at — the Settings page's back key. The owner's
// report: "cant backspace out of settings." Diagnosis:
// back in this house is per-surface — item pages ride the
// actions driver's Escape to their Back link, the library
// page's own script sends Escape home — and Settings
// carried none of the gating markup and no handler of its
// own, so no key left the page. The fix is a page-local
// back driver in the settings template — the library
// page's own shape for its Escape handler — so every
// other page's render stays byte-for-byte what it was
// (the TV-off goldens stand unregenerated).
//
// The suite has no JS engine, so — the house pattern, as
// in TestHomeMenuKeyboardWiring and
// TestSettingsArrowSteppingWiring — these tests pin the
// shipped wiring as rendered code: the key gate, the
// text-entry guard's exact shape, and the statement
// ordering that keeps Escape outside the guard. (html/
// template strips JS comments, so the pins are code, not
// the driver's comment header.)

func renderSettingsPage(t *testing.T) string {
	t.Helper()
	cfg := testConfig(t)
	req := httptest.NewRequest("GET", "/web/settings", nil)
	rec := httptest.NewRecorder()
	SettingsPageHandler(cfg)(rec, req)
	if rec.Code != 200 {
		t.Fatalf("settings status = %d", rec.Code)
	}
	return rec.Body.String()
}

// settingsBackDriver returns the shipped back driver:
// from its text-entry guard to its navigation line.
func settingsBackDriver(t *testing.T, body string) string {
	t.Helper()
	start := strings.Index(body, "function inTextField(t) {")
	if start < 0 {
		t.Fatal("settings page ships no inTextField guard — the back driver is missing")
	}
	rest := body[start:]
	end := strings.Index(rest, `window.location.href = "/";`)
	if end < 0 {
		t.Fatal("settings back driver never navigates home")
	}
	return rest[:end]
}

func TestSettingsBackDriverShips(t *testing.T) {
	body := renderSettingsPage(t)
	for _, want := range []string{
		// The key gate: Escape and Backspace are the
		// driver's whole vocabulary.
		`if (e.key !== "Escape" && e.key !== "Backspace") return;`,
		// The back path itself: home, the target the
		// library page's Escape and the header's own
		// Libraries link both name.
		`window.location.href = "/";`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("settings back wiring missing %q", want)
		}
	}
	// Ordering is the Esc contract: the key gate admits
	// Escape before the Backspace-only guard is consulted,
	// so a press of Escape reaches the navigation from any
	// target — a non-field element, a field, anywhere —
	// exactly as the house's other Escape handlers behave.
	gate := strings.Index(body, `if (e.key !== "Escape" && e.key !== "Backspace") return;`)
	guard := strings.Index(body, `if (e.key === "Backspace" && inTextField(e.target)) return;`)
	nav := strings.Index(body, `window.location.href = "/";`)
	if !(gate >= 0 && gate < guard && guard < nav) {
		t.Errorf("back driver ordering wrong: gate %d, guard %d, nav %d — want gate < guard < nav", gate, guard, nav)
	}
}

func TestSettingsBackspaceGuardNamesTextEntry(t *testing.T) {
	body := renderSettingsPage(t)
	// The guard itself: a Backspace that starts inside a
	// text field returns untouched, so the field deletes
	// its character and the page stays put.
	if !strings.Contains(body, `if (e.key === "Backspace" && inTextField(e.target)) return;`) {
		t.Error("back driver does not spare Backspace inside text fields")
	}
	// Text entry, named exactly: editable elements,
	// textareas, and the text-like input types — every
	// field the settings form actually carries (server
	// name, user name, password, paths, the TMDB key,
	// library names and paths) is one of these.
	for _, want := range []string{
		`if (t.isContentEditable) return true;`,
		`if (t.tagName === "TEXTAREA") return true;`,
		`if (t.tagName !== "INPUT") return false;`,
		`type === "text" || type === "password" || type === "search" ||`,
		`type === "email" || type === "url" || type === "tel" || type === "number";`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("text-entry guard missing %q", want)
		}
	}
	// And no wider: a select or a switch holds no text to
	// delete, so the guard must not name them — a
	// Backspace landing on one falls through to the
	// navigation, per the fix's contract. (If this driver
	// ever reuses the shared inFormField, which does name
	// SELECT, this pin fails first.)
	driver := settingsBackDriver(t, body)
	for _, banned := range []string{"SELECT", "checkbox", "inFormField"} {
		if strings.Contains(driver, banned) {
			t.Errorf("text-entry guard names %q — the guard must stay text-entry only", banned)
		}
	}
}

func TestSettingsBackDriverShipsOnlyOnSettings(t *testing.T) {
	// The driver is page-local to the settings template,
	// so it does not ship on any other page at all — the
	// home page's render carries neither the guard nor
	// the key gate. (This is also why the TV-off byte
	// identity goldens stand unregenerated: no shared
	// byte moved.)
	store, _ := testStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, banned := range []string{
		`function inTextField(t) {`,
		`if (e.key !== "Escape" && e.key !== "Backspace") return;`,
	} {
		if strings.Contains(body, banned) {
			t.Errorf("home page ships the settings back driver (%q) — it must stay page-local", banned)
		}
	}
}
