package japanese

import (
	"fmt"
	"path/filepath"
	"sync"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/ja"
	"github.com/kasuganosora/ime/core/jadict"
)

// LoadRuntime loads, hashes and fully validates one immutable Japanese data
// pack. It is intentionally synchronous; the desktop ABI wrapper runs it in a
// background task and only publishes the returned Runtime after success.
func LoadRuntime(dir string) (*Runtime, error) {
	return LoadRuntimeWithOptions(dir, RuntimeOptions{})
}

// LoadRuntimeWithOptions loads a Japanese data pack and optionally attaches a
// Japanese UserDict, CustomDict overlay, and post-lattice candidate rewriters.
// Any partial dictionary or matrix mapping opened before an error is closed
// immediately so failed loads never leak file mappings.
func LoadRuntimeWithOptions(dir string, opts RuntimeOptions) (*Runtime, error) {
	if dir == "" {
		return nil, fmt.Errorf("japanese: empty data directory")
	}
	m, err := ja.ReadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("japanese: manifest: %w", err)
	}
	if !opts.SkipFileHash {
		if err := m.VerifyFiles(dir); err != nil {
			return nil, fmt.Errorf("japanese: pack files: %w", err)
		}
	}
	if m.Encoding.JadictVersion != jadict.Version || m.Encoding.ConnVersion != conn.Version {
		return nil, fmt.Errorf("japanese: unsupported package encoding %+v", m.Encoding)
	}

	var d *jadict.Dict
	var matrix *conn.Matrix
	var dictErr, connErr error
	keep := false
	defer func() {
		if !keep {
			if matrix != nil {
				_ = matrix.Close()
			}
			if d != nil {
				_ = d.Close()
			}
		}
	}()

	// Load system.jadict and conn.bin concurrently using FastVerify (pack bytes
	// are authenticated by manifest SHA-256 above, or explicitly trusted via
	// SkipFileHash).
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		d, dictErr = jadict.LoadWithOptions(filepath.Join(dir, "system.jadict"), jadict.Options{
			WordCostOffset: m.Costs.WordOffset,
			FastVerify:     true,
		})
	}()
	go func() {
		defer wg.Done()
		matrix, connErr = conn.LoadWithOptions(filepath.Join(dir, "conn.bin"), conn.Options{
			ConnOffset: m.Costs.ConnOffset,
			ConnScale:  m.Costs.ConnScale,
			FastVerify: true,
		})
	}()
	wg.Wait()
	if dictErr != nil {
		return nil, fmt.Errorf("japanese: dictionary: %w", dictErr)
	}
	if connErr != nil {
		return nil, fmt.Errorf("japanese: connection matrix: %w", connErr)
	}
	ds := d.Stats()
	rows, cols := matrix.Size()
	if rows != m.Connection.Rows || cols != m.Connection.Cols {
		return nil, fmt.Errorf("japanese: matrix dimensions %dx%d != manifest %dx%d", rows, cols, m.Connection.Rows, m.Connection.Cols)
	}
	if ds.MaxLid < 0 || ds.MaxLid >= cols || ds.MaxRid < 0 || ds.MaxRid >= rows {
		return nil, fmt.Errorf("japanese: dictionary class ids (%d,%d) outside matrix %dx%d", ds.MaxLid, ds.MaxRid, rows, cols)
	}
	dictLex, err := ja.NewDictLexicon(d)
	if err != nil {
		return nil, fmt.Errorf("japanese: lexicon adapter: %w", err)
	}

	var userDict *UserDict
	var customDict *CustomDict
	var lex ja.Lexicon = dictLex
	var layers []ja.Lexicon

	if opts.UserDictPath != "" {
		userDict = NewUserDict(opts.UserDictPath)
		// Best-effort load: corrupt or unreadable user dict must not block pack load.
		_ = userDict.Load()
		layers = append(layers, userDict)
	}
	if opts.CustomDictPath != "" {
		customDict = NewCustomDict(opts.CustomDictPath, cols-1, rows-1)
		_ = customDict.Reload()
		layers = append(layers, customDict)
	}
	if len(layers) > 0 {
		layers = append(layers, dictLex)
		lex = ja.NewCompositeLexicon(layers...)
	}

	p := m.ConverterParams()
	// ConnScale belongs to the connection loader; the converter must consult the
	// already profile-scaled matrix.
	p.ConnScale = 1
	conv, err := ja.NewConverter(lex, matrix, p)
	if err != nil {
		return nil, fmt.Errorf("japanese: converter: %w", err)
	}

	var rewriters []CandidateRewriter
	if opts.EnableCollocations {
		rewriters = append(rewriters, CollocationRewriter{})
	}
	if userDict != nil {
		rewriters = append(rewriters, userDict)
	}
	if opts.EnableSymbols {
		rewriters = append(rewriters, SymbolRewriter{})
	}
	if opts.EnableDateTime {
		rewriters = append(rewriters, DateTimeRewriter{})
	}
	if opts.EnableHalfWidthKat {
		rewriters = append(rewriters, HalfWidthKatakanaRewriter{})
	}
	if len(opts.Rewriters) > 0 {
		rewriters = append(rewriters, opts.Rewriters...)
	}

	var bosCosts []int64
	var minBOS int64
	if opts.EnablePredict && p.BOSRid >= 0 && p.BOSRid < rows {
		bosCosts = make([]int64, cols)
		haveMin := false
		for lid := 0; lid < cols; lid++ {
			c, ok := matrix.Cost(p.BOSRid, lid)
			if !ok {
				bosCosts[lid] = jadict.ForbiddenBOSCost
				continue
			}
			bosCosts[lid] = c
			if !haveMin || c < minBOS {
				minBOS = c
				haveMin = true
			}
		}
	}

	rt := &Runtime{
		conv:          conv,
		packID:        m.PackID,
		manifest:      m,
		dict:          d,
		matrix:        matrix,
		bosCosts:      bosCosts,
		minBOS:        minBOS,
		userDict:      userDict,
		customDict:    customDict,
		enablePredict: opts.EnablePredict,
		rewriters:     rewriters,
	}
	rt.refs.Store(1)
	keep = true
	return rt, nil
}
