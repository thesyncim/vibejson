package canonical

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/thesyncim/vibejson"
	"github.com/thesyncim/vibejson/document"
	"github.com/thesyncim/vibejson/x/scanner"
)

// ErrEmptyTape is returned when a canonical render is requested for an empty
// index or source slice, or with a nil workspace.
var ErrEmptyTape = errors.New("vibejson/x/canonical: canonical render of empty tape")

// TokenSpan names one exact canonical JSON scalar spelling (or empty container)
// within a canonical document. Spans are ordered, non-overlapping byte ranges
// whose complementary bytes form the document's structural template.
type TokenSpan struct {
	Start uint32
	End   uint32
}

// Workspace holds the reusable scratch a canonical render or check needs so
// steady-state calls allocate nothing: member references for per-object
// sorting, an auxiliary buffer for the stable merge, and one byte scratch for
// decoded key/string spellings. Scratch is segmented by recursion frame (each
// frame truncates back to its own base on return), so one workspace serves
// arbitrarily nested documents.
//
// A Workspace is safe for sequential reuse by one goroutine at a time.
type Workspace struct {
	members []canonicalMember
	aux     []canonicalMember
	scratch []byte
}

// NewWorkspace returns a workspace with fixed retained capacities. Callers
// that admit work through a bounded scratch lane can size it once and avoid
// input-dependent growth on the hot path.
func NewWorkspace(memberCapacity, scratchCapacity int) Workspace {
	return Workspace{
		members: make([]canonicalMember, 0, memberCapacity),
		aux:     make([]canonicalMember, 0, memberCapacity),
		scratch: make([]byte, 0, scratchCapacity),
	}
}

// CapacityBytes reports the retained backing storage owned by the workspace.
func (w *Workspace) CapacityBytes() uint64 {
	if w == nil {
		return 0
	}
	return uint64(cap(w.members)+cap(w.aux))*canonicalMemberSize + uint64(cap(w.scratch))
}

// canonicalMember is one object member reference during a canonical render:
// the key's tape entry index plus the location of its decoded spelling. A
// negative scratchOff means the key was unescaped and its decoded bytes alias
// the source between the key span's quotes; otherwise they live in the
// workspace scratch at [scratchOff, scratchOff+length). Offsets rather than
// slices survive scratch reallocation during nested decodes.
type canonicalMember struct {
	keyEntry   int32
	scratchOff int32
	length     int32
}

// canonicalMemberSize is the byte size of canonicalMember (three int32 fields).
const canonicalMemberSize = 12

// AppendIndexed appends the canonical spelling of the document behind index to
// dst and returns the extended slice. index must be a tape built by vibejson
// over validated input; dst's writable capacity must not overlap index.Src.
// The render is a deterministic pure function of the tape and allocates nothing
// once ws has warmed to the document's shape.
func AppendIndexed(dst []byte, index vibejson.Index, ws *Workspace) ([]byte, error) {
	if len(index.Entries) == 0 || len(index.Src) == 0 || ws == nil {
		return dst, fmt.Errorf("%w", ErrEmptyTape)
	}
	return appendCanonicalEntry(dst, index.Src, index.Entries, 0, ws, nil, true), nil
}

// SpanIndex is an opaque, borrowed certificate tying one validated canonical
// document to its ordered scalar-hole spans. The value and span storage remain
// owned by the caller and must not change while the certificate is in use.
//
// Keeping the fields private ensures a valid certificate came either from a
// canonical tape check or directly from the canonical renderer rather than
// independently supplied offsets.
type SpanIndex struct {
	canonical []byte
	spans     []TokenSpan
	valid     bool
}

// Bytes returns the canonical document certified by c. The returned bytes are
// borrowed from the source tape or render destination.
func (c SpanIndex) Bytes() []byte {
	if !c.valid {
		return nil
	}
	return c.canonical
}

// Spans returns the ordered scalar-hole spans certified by c. The returned
// slice is borrowed from the caller-provided spanStorage and must not be
// mutated while c is in use.
func (c SpanIndex) Spans() []TokenSpan {
	if !c.valid {
		return nil
	}
	return c.spans
}

// Valid reports whether c holds a certified canonical document and span slice.
func (c SpanIndex) Valid() bool {
	return c.valid
}

// SpanIndexOf certifies an already-canonical validated tape and populates its
// ordered scalar-hole spans into spanStorage without copying index.Src. It
// returns ok=false if index is empty, ws is nil, cap(spanStorage) is smaller
// than len(index.Entries), or index.Src is not already canonical.
func SpanIndexOf(index vibejson.Index, ws *Workspace, spanStorage []TokenSpan) (SpanIndex, bool) {
	if len(index.Entries) == 0 || len(index.Src) == 0 || ws == nil ||
		cap(spanStorage) < len(index.Entries) || !IndexIsCanonicalValidatedTape(index, ws) {
		return SpanIndex{}, false
	}
	spans := AppendHoleSpans(spanStorage[:0], index)
	return SpanIndex{
		canonical: index.Src,
		spans:     spans,
		valid:     true,
	}, true
}

// AppendHoleSpans extracts the ordered scalar-leaf spans of one canonical
// document from its tape. A hole is a non-key tape leaf with Next == 1, which
// places holes at scalar leaves of arbitrary depth and makes empty containers
// holes too.
func AppendHoleSpans(dst []TokenSpan, index vibejson.Index) []TokenSpan {
	for i := range index.Entries {
		e := &index.Entries[i]
		if e.Flags()&document.TapeFlagKey != 0 || e.Next != 1 {
			continue
		}
		dst = append(dst, TokenSpan{Start: e.Start, End: e.End})
	}
	return dst
}

type canonicalSpanTracker struct {
	base  int
	spans []TokenSpan
}

// AppendIndexedSpans renders index and simultaneously returns the scalar-hole
// certificate for the appended document, avoiding reparsing the canonical
// output. As with [SpanIndexOf], spanStorage needs capacity for at least
// len(index.Entries) entries; insufficient capacity returns
// [document.ErrIndexFull]. dst's writable capacity must not overlap index.Src.
func AppendIndexedSpans(
	dst []byte,
	index vibejson.Index,
	ws *Workspace,
	spanStorage []TokenSpan,
) ([]byte, SpanIndex, error) {
	if len(index.Entries) == 0 || len(index.Src) == 0 || ws == nil {
		return dst, SpanIndex{}, fmt.Errorf("%w", ErrEmptyTape)
	}
	if cap(spanStorage) < len(index.Entries) {
		return dst, SpanIndex{}, document.ErrIndexFull
	}
	base := len(dst)
	tracker := canonicalSpanTracker{
		base:  base,
		spans: spanStorage[:0],
	}
	dst = appendCanonicalEntry(dst, index.Src, index.Entries, 0, ws, &tracker, true)
	return dst, SpanIndex{
		canonical: dst[base:],
		spans:     tracker.spans,
		valid:     true,
	}, nil
}

// appendCanonicalEntry renders the value at tape entry i. Navigation follows
// the two tape rules (first child at header+1, next sibling at
// value+value.Next); a key's own Next word is never read because key-hash
// enrichment may have repurposed it.
func appendCanonicalEntry(
	dst, src []byte,
	entries []vibejson.IndexEntry,
	i int,
	ws *Workspace,
	tracker *canonicalSpanTracker,
	validatedUTF8 bool,
) []byte {
	e := &entries[i]
	start := len(dst)
	switch e.Kind() {
	case document.String:
		dst = appendCanonicalTapeString(dst, src, entries, i, ws, validatedUTF8)
	case document.Number, document.Bool, document.Null:
		// Number spellings are preserved verbatim; true/false/null have
		// exactly one grammatical spelling each, so the source span is the
		// canonical spelling by construction.
		dst = append(dst, src[e.Start:e.End]...)
	case document.Array:
		count := int(e.Count())
		if count == 0 {
			// Empty containers are scalar leaves with pinned spellings; the
			// source span may carry interior whitespace, so emit the literal.
			dst = append(dst, '[', ']')
			break
		}
		dst = append(dst, '[')
		child := i + 1
		for m := 0; m < count; m++ {
			if m > 0 {
				dst = append(dst, ',')
			}
			dst = appendCanonicalEntry(dst, src, entries, child, ws, tracker, validatedUTF8)
			child += int(entries[child].Next)
		}
		dst = append(dst, ']')
	case document.Object:
		dst = appendCanonicalObject(dst, src, entries, i, ws, tracker, validatedUTF8)
	default:
		// Unreachable for a tape built over validated input.
		return dst
	}
	if tracker != nil && e.Flags()&document.TapeFlagKey == 0 && e.Next == 1 {
		tracker.spans = append(tracker.spans, TokenSpan{
			Start: uint32(start - tracker.base),
			End:   uint32(len(dst) - tracker.base),
		})
	}
	return dst
}

// appendCanonicalObject renders one object with members stably sorted by
// decoded key bytes. Member references are collected into the shared workspace
// slice segmented by a frame base so nested objects reuse one backing array;
// the frame truncates its segment (and its scratch decodes) on return.
func appendCanonicalObject(
	dst, src []byte,
	entries []vibejson.IndexEntry,
	i int,
	ws *Workspace,
	tracker *canonicalSpanTracker,
	validatedUTF8 bool,
) []byte {
	e := &entries[i]
	count := int(e.Count())
	if count == 0 {
		return append(dst, '{', '}')
	}
	memberBase := len(ws.members)
	scratchBase := len(ws.scratch)
	key := i + 1
	sorted := true
	for m := 0; m < count; m++ {
		ke := &entries[key]
		ref := canonicalMember{keyEntry: int32(key)}
		if ke.Flags()&document.TapeFlagEscaped == 0 {
			// Unescaped key: the decoded spelling is the raw content between
			// the quotes, aliased from the source without copying.
			ref.scratchOff = -1
			ref.length = int32(ke.End - ke.Start - 2)
		} else {
			// Escaped key: decode once into workspace scratch; the sort and
			// any re-encode both read this one decoded spelling.
			off := len(ws.scratch)
			node := vibejson.Node{Src: &src[0], Entry: ke}
			ws.scratch, _ = node.AppendText(ws.scratch)
			ref.scratchOff = int32(off)
			ref.length = int32(len(ws.scratch) - off)
		}
		if sorted && m > 0 {
			prev := ws.members[len(ws.members)-1]
			if canonicalKeyCompare(src, entries, ws, prev, ref) > 0 {
				sorted = false
			}
		}
		ws.members = append(ws.members, ref)
		key += 1 + int(entries[key+1].Next)
	}
	if !sorted {
		// Stable sort so duplicate keys keep their original relative order.
		// Already-sorted input skips this entirely via the scan above.
		canonicalStableSortMembers(src, entries, ws, memberBase)
	}
	dst = append(dst, '{')
	for m := 0; m < count; m++ {
		if m > 0 {
			dst = append(dst, ',')
		}
		ref := ws.members[memberBase+m]
		dst = appendCanonicalKeyString(dst, src, entries, ws, ref, validatedUTF8)
		dst = append(dst, ':')
		dst = appendCanonicalEntry(dst, src, entries, int(ref.keyEntry)+1, ws, tracker, validatedUTF8)
	}
	dst = append(dst, '}')
	ws.members = ws.members[:memberBase]
	ws.scratch = ws.scratch[:scratchBase]
	return dst
}

func canonicalKeyBytes(src []byte, entries []vibejson.IndexEntry, ws *Workspace, m canonicalMember) []byte {
	if m.scratchOff < 0 {
		start := entries[m.keyEntry].Start + 1
		return src[start : start+uint32(m.length)]
	}
	return ws.scratch[m.scratchOff : m.scratchOff+m.length]
}

func canonicalKeyCompare(src []byte, entries []vibejson.IndexEntry, ws *Workspace, a, b canonicalMember) int {
	return bytes.Compare(
		canonicalKeyBytes(src, entries, ws, a),
		canonicalKeyBytes(src, entries, ws, b),
	)
}

// canonicalStableSortMembers stably sorts ws.members[base:] by decoded key.
// Small segments use insertion sort; larger ones a bottom-up merge through the
// workspace aux buffer, so no call allocates at steady state.
func canonicalStableSortMembers(src []byte, entries []vibejson.IndexEntry, ws *Workspace, base int) {
	seg := ws.members[base:]
	if len(seg) <= 24 {
		insertionSortMembers(src, entries, ws, seg)
		return
	}
	for lo := 0; lo < len(seg); lo += 24 {
		hi := min(lo+24, len(seg))
		insertionSortMembers(src, entries, ws, seg[lo:hi])
	}
	if cap(ws.aux) < len(seg) {
		ws.aux = make([]canonicalMember, len(seg))
	}
	aux := ws.aux[:len(seg)]
	for width := 24; width < len(seg); width *= 2 {
		for lo := 0; lo < len(seg)-width; lo += 2 * width {
			mid := lo + width
			hi := min(lo+2*width, len(seg))
			mergeMembers(src, entries, ws, seg[lo:hi], mid-lo, aux)
		}
	}
}

func insertionSortMembers(src []byte, entries []vibejson.IndexEntry, ws *Workspace, seg []canonicalMember) {
	for i := 1; i < len(seg); i++ {
		m := seg[i]
		j := i
		for j > 0 && canonicalKeyCompare(src, entries, ws, seg[j-1], m) > 0 {
			seg[j] = seg[j-1]
			j--
		}
		seg[j] = m
	}
}

func mergeMembers(src []byte, entries []vibejson.IndexEntry, ws *Workspace, seg []canonicalMember, mid int, aux []canonicalMember) {
	aux = aux[:copy(aux[:mid], seg[:mid])]
	i, j, k := 0, mid, 0
	for i < len(aux) && j < len(seg) {
		// <= keeps the left run's element on ties: stability.
		if canonicalKeyCompare(src, entries, ws, aux[i], seg[j]) <= 0 {
			seg[k] = aux[i]
			i++
		} else {
			seg[k] = seg[j]
			j++
		}
		k++
	}
	for i < len(aux) {
		seg[k] = aux[i]
		i++
		k++
	}
}

func appendCanonicalKeyString(dst, src []byte, entries []vibejson.IndexEntry, ws *Workspace, m canonicalMember, validatedUTF8 bool) []byte {
	ke := &entries[m.keyEntry]
	raw := src[ke.Start:ke.End]
	// An unescaped string is canonical unless it contains a raw U+2028 or
	// U+2029, which the encoder escapes for JSON/JavaScript compatibility.
	escaped := ke.Flags()&document.TapeFlagEscaped != 0
	if !escaped {
		text := raw[1 : len(raw)-1]
		if validatedUTF8 && !hasRawJSONLineSeparator(text) ||
			!validatedUTF8 && scanner.ValidUTF8NoLineSeparator(text) {
			return append(dst, raw...)
		}
	} else if rawQuotedStringIsCanonical(raw) {
		return append(dst, raw...)
	}
	return vibejson.AppendStringBytes(dst, canonicalKeyBytes(src, entries, ws, m))
}

func appendCanonicalTapeString(dst, src []byte, entries []vibejson.IndexEntry, i int, ws *Workspace, validatedUTF8 bool) []byte {
	e := &entries[i]
	raw := src[e.Start:e.End]
	escaped := e.Flags()&document.TapeFlagEscaped != 0
	if !escaped {
		text := raw[1 : len(raw)-1]
		if validatedUTF8 && !hasRawJSONLineSeparator(text) ||
			!validatedUTF8 && scanner.ValidUTF8NoLineSeparator(text) {
			return append(dst, raw...)
		}
	} else if rawQuotedStringIsCanonical(raw) {
		return append(dst, raw...)
	}
	scratchBase := len(ws.scratch)
	node := vibejson.Node{Src: &src[0], Entry: e}
	ws.scratch, _ = node.AppendText(ws.scratch)
	dst = vibejson.AppendStringBytes(dst, ws.scratch[scratchBase:])
	ws.scratch = ws.scratch[:scratchBase]
	return dst
}

const swarMSB = 0x8080808080808080

// rawQuotedStringIsCanonical reports whether a raw quoted source span (open
// quote through close quote) is already the canonical spelling of its decoded
// string, without decoding. raw is trusted validated JSON, so bounds inside
// escapes are guaranteed by the grammar.
func rawQuotedStringIsCanonical(raw []byte) bool {
	i := 1
	end := len(raw) - 1
	for i < end {
		for i+8 <= end {
			w := binary.LittleEndian.Uint64(raw[i:])
			if (w&swarMSB) != 0 || scanner.ByteEqualMask64(w, '\\') != 0 {
				break
			}
			i += 8
		}
		if i >= end {
			break
		}
		c := raw[i]
		if c != '\\' {
			if c == 0xe2 && i+2 < end && raw[i+1] == 0x80 &&
				(raw[i+2] == 0xa8 || raw[i+2] == 0xa9) {
				return false
			}
			i++
			continue
		}
		switch raw[i+1] {
		case '"', '\\', 'b', 'f', 'n', 'r', 't':
			i += 2
		case 'u':
			// A \u escape is canonical for U+2028/U+2029 and for C0 controls
			// without a short form, always with lowercase hex digits.
			v, lower := hex4Lower(raw[i+2:])
			if v < 0 || !lower {
				return false
			}
			if v == 0x2028 || v == 0x2029 {
				i += 6
				continue
			}
			if v >= 0x20 {
				return false
			}
			switch v {
			case '\b', '\f', '\n', '\r', '\t':
				return false
			}
			i += 6
		default:
			// \/ is legal JSON but the canonical encoder writes / raw.
			return false
		}
	}
	return true
}

// hex4LowerTable maps ASCII bytes to: 0..15 for lowercase hex, 16..21 for
// uppercase A..F, and -1 for non-hex.
var hex4LowerTable = func() [256]int8 {
	var t [256]int8
	for i := range t {
		t[i] = -1
	}
	for c := '0'; c <= '9'; c++ {
		t[c] = int8(c - '0')
	}
	for c := 'a'; c <= 'f'; c++ {
		t[c] = int8(c-'a') + 10
	}
	for c := 'A'; c <= 'F'; c++ {
		t[c] = int8(c-'A') + 16
	}
	return t
}()

// hex4Lower parses four hex digits, reporting the value and whether every
// alphabetic digit is lowercase. A short or non-hex input reports -1.
func hex4Lower(b []byte) (v int, lower bool) {
	if len(b) < 4 {
		return -1, false
	}
	d0 := hex4LowerTable[b[0]]
	d1 := hex4LowerTable[b[1]]
	d2 := hex4LowerTable[b[2]]
	d3 := hex4LowerTable[b[3]]
	if (d0 | d1 | d2 | d3) < 0 {
		return -1, false
	}
	lower = true
	if d0 >= 16 {
		d0 -= 6
		lower = false
	}
	if d1 >= 16 {
		d1 -= 6
		lower = false
	}
	if d2 >= 16 {
		d2 -= 6
		lower = false
	}
	if d3 >= 16 {
		d3 -= 6
		lower = false
	}
	return int(d0)<<12 | int(d1)<<8 | int(d2)<<4 | int(d3), lower
}

// IndexIsCanonical reports whether the document behind index is already in
// canonical form: no interstitial whitespace, every object's members in
// nondecreasing decoded-key order, and every string canonically escaped.
// Unlike [IndexIsCanonicalValidatedTape], it re-validates raw UTF-8 in
// unescaped strings so it remains defensive if index.Src was mutated after
// indexing. A true result guarantees [AppendIndexed](index) equals index.Src
// byte for byte.
func IndexIsCanonical(index vibejson.Index, ws *Workspace) bool {
	if ws == nil {
		return false
	}
	return indexIsCanonical(index, ws, false)
}

// IndexIsCanonicalValidatedTape is the fast sibling of [IndexIsCanonical].
// Its caller must pass a tape returned successfully by [vibejson.BuildIndex]
// or [vibejson.BuildIndexOptions] over the same unchanged source. Because tape
// construction already proved raw UTF-8 validity, this check only rejects raw
// U+2028/U+2029 in unescaped strings; escaped strings still use the full
// canonical spelling check.
func IndexIsCanonicalValidatedTape(index vibejson.Index, ws *Workspace) bool {
	if ws == nil {
		return false
	}
	return indexIsCanonical(index, ws, true)
}

func indexIsCanonical(index vibejson.Index, ws *Workspace, validatedUTF8 bool) bool {
	if len(index.Entries) == 0 || len(index.Src) == 0 {
		return false
	}
	root := &index.Entries[0]
	if root.Start != 0 || root.End != uint32(len(index.Src)) {
		return false
	}
	_, ok := canonicalCheckEntry(index.Src, index.Entries, 0, root.Start, ws, validatedUTF8)
	return ok
}

func canonicalCheckEntry(src []byte, entries []vibejson.IndexEntry, i int, pos uint32, ws *Workspace, validatedUTF8 bool) (uint32, bool) {
	e := &entries[i]
	if e.Start != pos {
		return 0, false
	}
	switch e.Kind() {
	case document.String:
		raw := src[e.Start:e.End]
		if e.Flags()&document.TapeFlagEscaped == 0 {
			text := raw[1 : len(raw)-1]
			if validatedUTF8 {
				if hasRawJSONLineSeparator(text) {
					return 0, false
				}
			} else if !scanner.ValidUTF8NoLineSeparator(text) {
				return 0, false
			}
		} else if !rawQuotedStringIsCanonical(raw) {
			return 0, false
		}
		return e.End, true
	case document.Number, document.Bool, document.Null:
		return e.End, true
	case document.Array:
		count := int(e.Count())
		if count == 0 {
			return e.End, e.End == e.Start+2
		}
		child := i + 1
		p := e.Start + 1
		for m := 0; m < count; m++ {
			if m > 0 {
				p++ // ','
			}
			var ok bool
			p, ok = canonicalCheckEntry(src, entries, child, p, ws, validatedUTF8)
			if !ok {
				return 0, false
			}
			child += int(entries[child].Next)
		}
		return e.End, e.End == p+1
	case document.Object:
		return canonicalCheckObject(src, entries, i, ws, validatedUTF8)
	default:
		return 0, false
	}
}

func canonicalCheckObject(src []byte, entries []vibejson.IndexEntry, i int, ws *Workspace, validatedUTF8 bool) (uint32, bool) {
	e := &entries[i]
	count := int(e.Count())
	if count == 0 {
		return e.End, e.End == e.Start+2
	}
	scratchBase := len(ws.scratch)
	var prev canonicalMember
	key := i + 1
	p := e.Start + 1
	for m := 0; m < count; m++ {
		if m > 0 {
			p++ // ','
		}
		ke := &entries[key]
		if ke.Start != p {
			ws.scratch = ws.scratch[:scratchBase]
			return 0, false
		}
		if ke.Flags()&document.TapeFlagEscaped == 0 {
			text := src[ke.Start+1 : ke.End-1]
			if validatedUTF8 {
				if hasRawJSONLineSeparator(text) {
					ws.scratch = ws.scratch[:scratchBase]
					return 0, false
				}
			} else if !scanner.ValidUTF8NoLineSeparator(text) {
				ws.scratch = ws.scratch[:scratchBase]
				return 0, false
			}
		} else if !rawQuotedStringIsCanonical(src[ke.Start:ke.End]) {
			ws.scratch = ws.scratch[:scratchBase]
			return 0, false
		}
		cur := canonicalMember{keyEntry: int32(key)}
		if ke.Flags()&document.TapeFlagEscaped == 0 {
			cur.scratchOff = -1
			cur.length = int32(ke.End - ke.Start - 2)
		} else {
			off := len(ws.scratch)
			node := vibejson.Node{Src: &src[0], Entry: ke}
			ws.scratch, _ = node.AppendText(ws.scratch)
			cur.scratchOff = int32(off)
			cur.length = int32(len(ws.scratch) - off)
		}
		if m > 0 && canonicalKeyCompare(src, entries, ws, prev, cur) > 0 {
			ws.scratch = ws.scratch[:scratchBase]
			return 0, false
		}
		if cur.scratchOff >= 0 && cur.scratchOff != int32(scratchBase) {
			n := copy(ws.scratch[scratchBase:], ws.scratch[cur.scratchOff:cur.scratchOff+cur.length])
			ws.scratch = ws.scratch[:scratchBase+n]
			cur.scratchOff = int32(scratchBase)
		}
		prev = cur
		p = ke.End + 1 // ':'
		value := key + 1
		var ok bool
		p, ok = canonicalCheckEntry(src, entries, value, p, ws, validatedUTF8)
		if !ok {
			ws.scratch = ws.scratch[:scratchBase]
			return 0, false
		}
		key = value + int(entries[value].Next)
	}
	ws.scratch = ws.scratch[:scratchBase]
	return e.End, e.End == p+1
}

// hasRawJSONLineSeparator reports whether valid UTF-8 text contains the raw
// UTF-8 spelling of U+2028 or U+2029.
func hasRawJSONLineSeparator(text []byte) bool {
	i := 0
	for i+8 <= len(text) {
		if (binary.LittleEndian.Uint64(text[i:]) & swarMSB) != 0 {
			break
		}
		i += 8
	}
	for i < len(text) && text[i] < 0x80 {
		i++
	}
	if i >= len(text) {
		return false
	}
	for start := i; start < len(text); {
		rel := bytes.IndexByte(text[start:], 0xe2)
		if rel < 0 {
			return false
		}
		start += rel
		if len(text)-start < 3 {
			return false
		}
		if text[start+1] == 0x80 && (text[start+2] == 0xa8 || text[start+2] == 0xa9) {
			return true
		}
		start++
	}
	return false
}
