package imecore

import (
	"testing"
)

func TestDecodePreferencesJapaneseIsolation(t *testing.T) {
	// Valid Japanese fields decode alongside base fields.
	p, err := decodePreferences([]byte(`{
		"page_size": 5, "fuzzy": false,
		"ja_page_size": 4, "ja_english": true, "ja_full_width": true,
		"ja_ascii_punctuation": true, "ja_show_reading": true
	}`))
	if err != nil {
		t.Fatalf("valid preferences rejected: %v", err)
	}
	if p.PageSize != 5 || p.Fuzzy || p.JAPageSize != 4 || !p.JAEnglish ||
		!p.JAFullWidth || !p.JAASCIIPunctuation || !p.JAShowReading {
		t.Fatalf("valid Japanese fields lost: %+v", p)
	}
	// A wrong type in one ja_* field resets only the Japanese group.
	p, err = decodePreferences([]byte(`{
		"page_size": 5, "fuzzy": false,
		"ja_page_size": "oops", "ja_show_reading": true
	}`))
	if err != nil {
		t.Fatalf("malformed Japanese field invalidated Chinese config: %v", err)
	}
	want := DefaultPreferences()
	want.PageSize = 5
	want.Fuzzy = false
	if p != want {
		t.Fatalf("Japanese fallback leaked: got %+v want %+v", p, want)
	}
	// An invalid Japanese-only combination falls back the Japanese group while
	// Chinese settings still apply.
	p, err = decodePreferences([]byte(`{
		"fuzzy": false, "shift_switch": false, "ctrl_space_switch": false,
		"ja_english": true, "ja_page_size": 4
	}`))
	if err != nil {
		t.Fatalf("invalid Japanese combination failed Chinese load: %v", err)
	}
	want = DefaultPreferences()
	want.Fuzzy = false
	want.ShiftSwitch = false
	want.CtrlSpaceSwitch = false
	if p != want {
		t.Fatalf("invalid Japanese combination not isolated: got %+v want %+v", p, want)
	}
	// Missing keys keep their source-specific defaults.
	p, err = decodePreferences([]byte(`{"ja_show_reading":true}`))
	if err != nil {
		t.Fatal(err)
	}
	want = DefaultPreferences()
	want.JAShowReading = true
	if p != want {
		t.Fatalf("missing keys lost defaults: got %+v want %+v", p, want)
	}
	// Invalid base fields still fall back to all defaults and report an error.
	if p, err := decodePreferences([]byte(`{"page_size":0,"ja_page_size":3}`)); err == nil || p != DefaultPreferences() {
		t.Fatalf("invalid base field: %+v, %v", p, err)
	}
	if p, err := decodePreferences([]byte(`{"fuzzy":`)); err == nil || p != DefaultPreferences() {
		t.Fatalf("malformed JSON: %+v, %v", p, err)
	}
}

func TestPreferencesSaveRejectsInvalidJapaneseGroup(t *testing.T) {
	p := DefaultPreferences()
	p.JAPageSize = 10
	if p.Save() == nil {
		t.Fatal("invalid Japanese page size saved")
	}
	p = DefaultPreferences()
	p.JAEnglish, p.ShiftSwitch, p.CtrlSpaceSwitch = true, false, false
	if p.Save() == nil {
		t.Fatal("accepted Japanese English default with no switch shortcut")
	}
	p = DefaultPreferences()
	p.JAPageSize = 3
	if err := p.validateAll(); err != nil {
		t.Fatalf("valid Japanese preferences rejected: %v", err)
	}
}
