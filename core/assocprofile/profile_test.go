package assocprofile

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	imecore "github.com/kasuganosora/ime/core"
)

func TestBoundDirectory(t *testing.T) {
	d := t.TempDir()
	good := profile{Version: 1, Scale: 1000, Limit: 1800, Files: map[string]string{}}
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(d, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range required {
		data := []byte(name)
		write(name, data)
		good.Files[name] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	if _, _, err := Validate(d); err == nil {
		t.Fatal("missing opt-in")
	}
	if _, err := LoadDataDir(nil, d); err == nil {
		t.Fatal("nil engine")
	}
	blob, err := json.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		"null", string(blob) + "{}", strings.Repeat(" ", 4100) + string(blob),
		strings.Replace(string(blob), "1000", "-1", 1), strings.Replace(string(blob), "1800", "2001", 1),
		strings.Replace(string(blob), "Version", "Unknown", 1), strings.Replace(string(blob), "imecore_dict.bin", "../untrusted", 1),
	} {
		write(Filename, []byte(bad))
		if _, _, err := Validate(d); err == nil {
			t.Fatal("invalid profile accepted")
		}
	}
	write(Filename, blob)
	if scale, limit, err := Validate(d); err != nil || scale != 1000 || limit != 1800 {
		t.Fatal(scale, limit, err)
	}
	for _, name := range required {
		write(name, []byte("wrong"))
		if _, _, err := Validate(d); err == nil {
			t.Errorf("failed to bind %s", name)
		}
		write(name, []byte(name))
	}
}

func TestNoProfileClearsPreviousMode(t *testing.T) {
	e := imecore.NewEngine(imecore.DefaultConfig())
	defer e.Close()
	if err := e.SetAssocRankMode(imecore.AssocRankEnabled); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDataDir(e, t.TempDir()); err == nil {
		t.Fatal("missing directory inputs accepted")
	}
	if e.AssocRankStatus().Mode != imecore.AssocRankOff {
		t.Fatal("stale ranking after missing profile")
	}
}
