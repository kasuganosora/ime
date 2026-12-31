package ja

import (
	"errors"

	"github.com/kasuganosora/ime/core/conn"
	"github.com/kasuganosora/ime/core/jadict"
)

// DictLexicon adapts a validated jadict v1 dictionary to the decoder's
// read-only Lexicon view. Costs returned by the dictionary loader are already
// in the decoder's smaller-is-better profile domain (including any word-cost
// offset removal).
type DictLexicon struct {
	d *jadict.Dict
}

func NewDictLexicon(d *jadict.Dict) (*DictLexicon, error) {
	if d == nil {
		return nil, errors.New("ja: nil jadict")
	}
	return &DictLexicon{d: d}, nil
}

func (l *DictLexicon) Lookup(reading string) []Entry {
	if l == nil || l.d == nil {
		return nil
	}
	src := l.d.Lookup(reading)
	if len(src) == 0 {
		return nil
	}
	out := make([]Entry, len(src))
	for i, e := range src {
		out[i] = Entry{
			Surface:            e.Surface,
			Cost:               e.Cost,
			Lid:                e.Lid,
			Rid:                e.Rid,
			POS:                e.POS,
			POSRight:           e.POSRight,
			SpellingCorrection: e.SpellingCorrection,
			Kind:               e.Kind,
		}
	}
	return out
}

var (
	_ Lexicon    = (*DictLexicon)(nil)
	_ Connection = (*conn.Matrix)(nil)
)
