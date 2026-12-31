package japanese

import "github.com/kasuganosora/ime/core/ja"

// Phase is the visible Japanese composition phase.
type Phase uint8

const (
	PhaseIdle Phase = iota
	PhaseComposingRaw
	PhaseConverted
)

func (p Phase) String() string {
	switch p {
	case PhaseIdle:
		return "idle"
	case PhaseComposingRaw:
		return "composing_raw"
	case PhaseConverted:
		return "converted"
	default:
		return "unknown"
	}
}

// LatinMode is the temporary direct-English mode. It is mutually exclusive
// with kana composition: when it is not Off the session has no raw/preedit and
// the host owns the already passed-through letters.
type LatinMode uint8

const (
	LatinOff LatinMode = iota
	LatinWord
	LatinAddress
)

func (m LatinMode) String() string {
	switch m {
	case LatinOff:
		return "off"
	case LatinWord:
		return "word"
	case LatinAddress:
		return "address"
	default:
		return "unknown"
	}
}

// KeyResult is the subset of the session result consumed by the C ABI:
// handled keys must not be forwarded, and done carries the one non-empty text
// that the wrapper should commit before reading the next snapshot.
type KeyResult struct {
	Handled   bool
	Done      bool
	Committed string
}

// Snapshot is a consistent, copy-out view of a session for rendering and
// tests. Candidates contains the whole (deduplicated, budgeted) list when
// returned by Snapshot(), or only the active page when returned by
// PageSnapshot(); PageCandidates selects the visible page in either case.
type Snapshot struct {
	Phase               Phase
	Raw                 string
	Caret               int
	Preedit             string
	PreeditCursorBytes  int
	ClauseBoundaryBytes int // >0 when bunsetsu/clause resize split is active in PhaseConverted
	PendingRomaji       string
	FinalText           string
	LookupReading       string
	CanConvert          bool
	Spans               []ja.Span

	Candidates      []JapaneseCandidate
	TotalCandidates int
	Selected        int
	Page            int
	PageSize        int
	Highlighted     int
	TotalPages      int
	pageOnly        bool // internal marker for PageSnapshot()

	Generation  uint64
	LatinMode   LatinMode
	FullWidth   bool
	ASCIIPunct  bool
	ShowReading bool
	Private     bool
	Hint        string
}

// PageCandidates returns a copy of the candidates on the current page.
func (s Snapshot) PageCandidates() []JapaneseCandidate {
	if s.PageSize <= 0 || len(s.Candidates) == 0 {
		return nil
	}
	if s.pageOnly {
		out := make([]JapaneseCandidate, len(s.Candidates))
		for i, c := range s.Candidates {
			out[i] = cloneCandidate(c)
		}
		return out
	}
	start := s.Page * s.PageSize
	if start < 0 || start >= len(s.Candidates) {
		return nil
	}
	end := start + s.PageSize
	if end > len(s.Candidates) {
		end = len(s.Candidates)
	}
	out := make([]JapaneseCandidate, 0, end-start)
	for _, c := range s.Candidates[start:end] {
		out = append(out, cloneCandidate(c))
	}
	return out
}
