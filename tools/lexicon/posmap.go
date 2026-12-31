package lexicon

import (
	"strings"
)

// POSCategory is a canonical Japanese part-of-speech taxonomy used to bridge
// heterogeneous dictionary sources (azooKey/Mozc CIDs, NAIST-jdic/IPAdic
// feature strings, and human-authored TSV/YAML supplements) onto a target
// pack's connection matrix classes.
type POSCategory string

const (
	POSNounCommon   POSCategory = "noun.common"
	POSNounProper   POSCategory = "noun.proper"
	POSNounPerson   POSCategory = "noun.person"
	POSNounPlace    POSCategory = "noun.place"
	POSNounOrg      POSCategory = "noun.org"
	POSNounSahen    POSCategory = "noun.sahen"
	POSVerb         POSCategory = "verb"
	POSAdjI         POSCategory = "adj.i"
	POSAdjNa        POSCategory = "adj.na"
	POSAdverb       POSCategory = "adverb"
	POSParticle     POSCategory = "particle"
	POSAuxVerb      POSCategory = "aux_verb"
	POSPrefix       POSCategory = "prefix"
	POSSuffix       POSCategory = "suffix"
	POSSymbol       POSCategory = "symbol"
	POSInterjection POSCategory = "interjection"
	POSUnknown      POSCategory = "unknown"
)

// ClassifyNAISTFeature maps a MeCab / IPAdic / NAIST-jdic POS feature string
// (e.g. "名詞,固有名詞,人名,姓,*,*") to a canonical POSCategory.
func ClassifyNAISTFeature(feature string) POSCategory {
	parts := strings.Split(feature, ",")
	if len(parts) == 0 {
		return POSUnknown
	}
	p0 := strings.TrimSpace(parts[0])
	p1 := ""
	p2 := ""
	if len(parts) > 1 {
		p1 = strings.TrimSpace(parts[1])
	}
	if len(parts) > 2 {
		p2 = strings.TrimSpace(parts[2])
	}
	switch p0 {
	case "名詞":
		switch p1 {
		case "固有名詞":
			switch p2 {
			case "人名":
				return POSNounPerson
			case "地域":
				return POSNounPlace
			case "組織":
				return POSNounOrg
			default:
				return POSNounProper
			}
		case "サ変接続":
			return POSNounSahen
		case "形容動詞語幹":
			return POSAdjNa
		case "接尾":
			return POSSuffix
		default:
			return POSNounCommon
		}
	case "動詞":
		return POSVerb
	case "形容詞":
		return POSAdjI
	case "副詞":
		return POSAdverb
	case "助詞":
		return POSParticle
	case "助動詞":
		return POSAuxVerb
	case "接頭詞":
		return POSPrefix
	case "記号":
		return POSSymbol
	case "感動詞":
		return POSInterjection
	default:
		return POSUnknown
	}
}

// ParseCategoryName parses either a canonical POSCategory name or a common
// Japanese / English POS label from a supplement TSV or custom dictionary.
func ParseCategoryName(name string) POSCategory {
	s := strings.TrimSpace(name)
	if s == "" {
		return POSNounCommon
	}
	if strings.Contains(s, ",") {
		if c := ClassifyNAISTFeature(s); c != POSUnknown {
			return c
		}
	}
	switch strings.ToLower(s) {
	case string(POSNounCommon), "noun", "名詞", "一般名詞", "普通名詞":
		return POSNounCommon
	case string(POSNounProper), "proper", "固有名詞":
		return POSNounProper
	case string(POSNounPerson), "person", "人名":
		return POSNounPerson
	case string(POSNounPlace), "place", "地名", "地域":
		return POSNounPlace
	case string(POSNounOrg), "org", "organization", "組織":
		return POSNounOrg
	case string(POSNounSahen), "sahen", "サ変", "サ変名詞", "サ変接続":
		return POSNounSahen
	case string(POSVerb), "動詞":
		return POSVerb
	case string(POSAdjI), "adj", "adjective", "形容詞":
		return POSAdjI
	case string(POSAdjNa), "adj-na", "形容動詞":
		return POSAdjNa
	case string(POSAdverb), "adv", "副詞":
		return POSAdverb
	case string(POSParticle), "助詞":
		return POSParticle
	case string(POSAuxVerb), "aux", "助動詞":
		return POSAuxVerb
	case string(POSPrefix), "接頭詞", "接頭辞":
		return POSPrefix
	case string(POSSuffix), "接尾詞", "接尾辞":
		return POSSuffix
	case string(POSSymbol), "記号", "顔文字":
		return POSSymbol
	case string(POSInterjection), "感動詞":
		return POSInterjection
	default:
		return POSNounCommon
	}
}

// POSClassPair is a (left, right) connection class pair in a target matrix.
type POSClassPair struct {
	Lid int
	Rid int
}

// POSIndex maps canonical POSCategory values onto valid (Lid, Rid) pairs in a
// specific target connection matrix namespace (e.g. azookey.cid.v1 or
// naist-jdic.pos.v1).
type POSIndex struct {
	Namespace string
	Rows      int
	Cols      int
	byCat     map[POSCategory]POSClassPair
	fallback  POSClassPair
}

// Well-known azooKey / Mozc CID defaults (ipadic-derived 0..1316 namespace).
// Each candidate CID is validated against the target matrix dimensions so tiny
// synthetic test matrices cleanly fall back to (0, 0).
var azooKeyCanonicalCIDs = map[POSCategory]int{
	POSNounCommon:   1313, // 名詞,一般
	POSNounProper:   1314, // 名詞,固有名詞,一般
	POSNounPerson:   1315, // 名詞,固有名詞,人名,一般
	POSNounPlace:    1311, // 名詞,固有名詞,地域,一般
	POSNounOrg:      1312, // 名詞,固有名詞,組織
	POSNounSahen:    1309, // 名詞,サ変接続
	POSAdverb:       16,   // 副詞,一般
	POSInterjection: 2,    // 感動詞
	POSSymbol:       7,    // 記号,一般
}

// BuildTargetPOSIndex constructs a POSIndex for a target pack from its POS
// string table and matrix dimensions.
func BuildTargetPOSIndex(namespace string, posStrings []string, rows, cols int) *POSIndex {
	idx := &POSIndex{
		Namespace: namespace,
		Rows:      rows,
		Cols:      cols,
		byCat:     make(map[POSCategory]POSClassPair),
		fallback:  POSClassPair{Lid: 0, Rid: 0},
	}
	inBounds := func(id int) bool {
		return id >= 0 && id < rows && id < cols && id < len(posStrings)
	}

	// First scan actual POS feature strings (NAIST-jdic / IPAdic tables).
	for id, feat := range posStrings {
		if !inBounds(id) {
			continue
		}
		cat := ClassifyNAISTFeature(feat)
		if cat == POSUnknown {
			continue
		}
		if _, exists := idx.byCat[cat]; !exists {
			idx.byCat[cat] = POSClassPair{Lid: id, Rid: id}
		}
	}

	// For azooKey CID namespaces where posStrings are opaque "azooKey.CID.<n>",
	// seed canonical Mozc/azooKey CIDs when within matrix bounds.
	if strings.HasPrefix(namespace, "azookey.") {
		for cat, cid := range azooKeyCanonicalCIDs {
			if _, exists := idx.byCat[cat]; !exists && inBounds(cid) {
				idx.byCat[cat] = POSClassPair{Lid: cid, Rid: cid}
			}
		}
	}

	if common, ok := idx.byCat[POSNounCommon]; ok {
		idx.fallback = common
	}
	return idx
}

// Resolve returns a valid (Lid, Rid) pair for cat, falling back cleanly from
// specific noun subtypes -> common noun -> (0, 0).
func (p *POSIndex) Resolve(cat POSCategory) POSClassPair {
	if p == nil {
		return POSClassPair{}
	}
	if pair, ok := p.byCat[cat]; ok {
		return pair
	}
	switch cat {
	case POSNounPerson, POSNounPlace, POSNounOrg:
		if pair, ok := p.byCat[POSNounProper]; ok {
			return pair
		}
		return p.fallback
	case POSNounProper, POSNounSahen:
		return p.fallback
	default:
		return p.fallback
	}
}
