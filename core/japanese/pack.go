package japanese

import (
	"fmt"
	"path/filepath"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
)

// LoadRuntime loads, hashes and fully validates one immutable Japanese data
// pack. It is intentionally synchronous; the desktop ABI wrapper runs it in a
// background task and only publishes the returned Runtime after success.
func LoadRuntime(dir string) (*Runtime, error) {
	if dir == "" {
		return nil, fmt.Errorf("japanese: empty data directory")
	}
	m, err := ja.ReadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("japanese: manifest: %w", err)
	}
	if err := m.VerifyFiles(dir); err != nil {
		return nil, fmt.Errorf("japanese: pack files: %w", err)
	}
	if m.Encoding.JadictVersion != jadict.Version || m.Encoding.ConnVersion != conn.Version {
		return nil, fmt.Errorf("japanese: unsupported package encoding %+v", m.Encoding)
	}
	d, err := jadict.LoadWithOptions(filepath.Join(dir, "system.jadict"), jadict.Options{
		WordCostOffset: m.Costs.WordOffset,
	})
	if err != nil {
		return nil, fmt.Errorf("japanese: dictionary: %w", err)
	}
	ds := d.Stats()
	matrix, err := conn.LoadWithOptions(filepath.Join(dir, "conn.bin"), conn.Options{
		ConnOffset: m.Costs.ConnOffset,
		ConnScale:  m.Costs.ConnScale,
	})
	if err != nil {
		return nil, fmt.Errorf("japanese: connection matrix: %w", err)
	}
	rows, cols := matrix.Size()
	if rows != m.Connection.Rows || cols != m.Connection.Cols {
		return nil, fmt.Errorf("japanese: matrix dimensions %dx%d != manifest %dx%d", rows, cols, m.Connection.Rows, m.Connection.Cols)
	}
	if ds.MaxLid < 0 || ds.MaxLid >= cols || ds.MaxRid < 0 || ds.MaxRid >= rows {
		return nil, fmt.Errorf("japanese: dictionary class ids (%d,%d) outside matrix %dx%d", ds.MaxLid, ds.MaxRid, rows, cols)
	}
	lex, err := ja.NewDictLexicon(d)
	if err != nil {
		return nil, fmt.Errorf("japanese: lexicon adapter: %w", err)
	}
	p := m.ConverterParams()
	// ConnScale belongs to the connection loader; the converter must consult the
	// already profile-scaled matrix.
	p.ConnScale = 1
	conv, err := ja.NewConverter(lex, matrix, p)
	if err != nil {
		return nil, fmt.Errorf("japanese: converter: %w", err)
	}
	return &Runtime{
		conv:     conv,
		packID:   m.PackID,
		manifest: m,
		dict:     d,
		matrix:   matrix,
	}, nil
}
