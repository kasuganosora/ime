package assocprofile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	imecore "github.com/kasuganosora/ime/core"
)

// Filename is the explicit opt-in for consumers that use LoadDataDir.
const Filename = "imecore_assoc_profile.json"

type profile struct {
	Version int
	Scale   float64
	Limit   float64
	Files   map[string]string
}

var required = [...]string{
	"imecore_dict.bin", "imecore_bigram.bin", "imecore_assoc.bin",
	"imecore_assoc_rank.bin", "imecore_assoc_aux.bin",
}

func checksum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Validate checks the paired profile against the fixed set of inputs used for
// two-position association. It identifies mixed packages, not their publisher.
// The caller is responsible for the origin and stability of the directory.
func Validate(dir string) (scale, limit float64, err error) {
	f, err := os.Open(filepath.Join(dir, Filename))
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	const maxSize = 4096
	body, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return 0, 0, err
	}
	if len(body) > maxSize {
		return 0, 0, errors.New("assocprofile: oversized profile")
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	var p profile
	if err := dec.Decode(&p); err != nil {
		return 0, 0, err
	}
	if dec.Decode(new(any)) != io.EOF || p.Version != 1 || len(p.Files) != len(required) || p.Limit <= 0 || p.Limit > 2000 || p.Scale <= 0 || p.Scale > 10000 {
		return 0, 0, errors.New("assocprofile: invalid paired profile")
	}
	for _, name := range required {
		if len(p.Files[name]) != sha256.Size*2 {
			return 0, 0, fmt.Errorf("assocprofile: missing hash for %s", name)
		}
		actual, err := checksum(filepath.Join(dir, name))
		if err != nil {
			return 0, 0, fmt.Errorf("assocprofile: %s: %w", name, err)
		}
		if !strings.EqualFold(p.Files[name], actual) {
			return 0, 0, fmt.Errorf("assocprofile: checksum mismatch for %s", name)
		}
	}
	return p.Scale, p.Limit, nil
}

// LoadDataDir loads an immutable data directory. With no valid opt-in profile
// it restores ordinary rule order, even when reusing an active instance.
// Validate and Engine.AssocRankStatus provide optional diagnostics. As with
// LoadPaired, the caller should serialize reloads and keep the files stable.
func LoadDataDir(e *imecore.Engine, dir string) (int, error) {
	if e == nil {
		return 0, errors.New("assocprofile: nil engine")
	}
	if err := e.SetAssocRankMode(imecore.AssocRankOff); err != nil {
		return 0, err
	}
	scale, limit, err := Validate(dir)
	if err != nil {
		return e.LoadDataDir(dir)
	}
	return LoadPaired(e, dir, scale, limit)
}
