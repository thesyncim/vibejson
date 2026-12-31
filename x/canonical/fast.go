package canonical

import (
	"bytes"
	"encoding/binary"
	"math/bits"

	"github.com/thesyncim/vibejson/x/scanner"
)

type fastMember struct {
	keyStart uint32
	keyEnd   uint32
	valStart uint32
	valEnd   uint32
}

const (
	fastMaxDepth       = 8
	fastMaxMembers     = 64
	fastSWARMaxBytes   = 65535
	fastSWARMaxObjMem  = 16
	fastSWARMaxMembers = 32
	fastSWARMaxObjs    = 8
	fastSWARMaxArrElem = 32

	fastStatusOK = iota
	fastStatusFallback
	fastStatusReject
)

type fastSWARMember struct {
	keyStart uint16
	keyEnd   uint16
	valStart uint16
	valEnd   uint16
	childIdx int16 // kind==1: objs[] idx; kind==2: arrs[] idx; kind==0: -1
	kind     uint8 // 0: scalar/empty-{} /empty-[], 1: nested object, 2: flat array
}

type fastSWARNode struct {
	first uint8
	count uint8
}

type fastSWARSpan16 struct {
	start uint16
	end   uint16
}

type fastSWARState struct {
	members    [fastSWARMaxMembers]fastSWARMember
	objs       [fastSWARMaxObjs]fastSWARNode
	arrs       [fastSWARMaxObjs]fastSWARNode
	arrElems   [fastSWARMaxArrElem]fastSWARSpan16
	nMem       int
	nObj       int
	nArr       int
	nElem      int
	nSpans     int
	allSorted  bool
	allowDupes bool
}

const (
	fastLitTrueLE = uint32('t') | uint32('r')<<8 | uint32('u')<<16 | uint32('e')<<24
	fastLitFalsLE = uint32('f') | uint32('a')<<8 | uint32('l')<<16 | uint32('s')<<24
	fastLitNullLE = uint32('n') | uint32('u')<<8 | uint32('l')<<16 | uint32('l')<<24
)

// AppendFastASCIISpans strictly validates and canonicalizes a simple,
// whitespace-free printable-ASCII JSON object in a single zero-allocation pass,
// bypassing vibejson tape construction when the input fits the fast grammar.
// It fails closed (returns ok=false with dst unchanged) on any escape,
// non-ASCII byte, control byte, whitespace, duplicate key, non-object root,
// depth exceeding maxDepth (capped at 8), insufficient dst/span capacity, or
// member pool exhaustion, so callers fall back seamlessly to
// [vibejson.BuildIndexOptions] + [AppendIndexedSpans].
//
// dst's writable capacity must not overlap src.
func AppendFastASCIISpans(
	dst, src []byte,
	spanStorage []TokenSpan,
	maxDepth int,
) ([]byte, SpanIndex, bool) {
	if len(src) < 2 || src[0] != '{' || src[len(src)-1] != '}' ||
		cap(dst)-len(dst) < len(src) || cap(spanStorage) == 0 {
		return dst, SpanIndex{}, false
	}
	depthLimit := fastMaxDepth
	if maxDepth > 0 && maxDepth-1 < depthLimit {
		depthLimit = maxDepth - 1
	}
	base := len(dst)
	if len(src) <= fastSWARMaxBytes {
		out, spans, status := fastSinglePassSWAR(dst, src, spanStorage[:0], base, depthLimit)
		if status == fastStatusOK {
			return out, SpanIndex{
				canonical: out[base:],
				spans:     spans,
				valid:     true,
			}, true
		}
		if status == fastStatusReject {
			return dst[:base], SpanIndex{}, false
		}
	}
	var members [fastMaxMembers]fastMember
	out, spans, end, ok := fastEmitObjectAt(
		dst, src, 0, base, spanStorage[:0], members[:], 0, 0, depthLimit,
	)
	if !ok || end != len(src) {
		return dst[:base], SpanIndex{}, false
	}
	return out, SpanIndex{
		canonical: out[base:],
		spans:     spans,
		valid:     true,
	}, true
}

// AppendFastASCII validates and canonicalizes a compact (no whitespace)
// printable-ASCII JSON object in a single zero-allocation SWAR pass without
// emitting token spans. Duplicate object keys are preserved in original
// relative order. If ok && isCanon && len(dst) == 0, src is already canonical
// and returned without copying; when len(dst) > 0, the canonical bytes are
// appended to dst.
//
// dst's writable capacity must not overlap src.
func AppendFastASCII(dst, src []byte, maxDepth int) (out []byte, isCanon, ok bool) {
	if len(src) < 2 || len(src) > fastSWARMaxBytes ||
		src[0] != '{' || src[len(src)-1] != '}' || maxDepth < 1 {
		return dst, false, false
	}
	if len(src) == 2 {
		if len(dst) == 0 {
			return src, true, true
		}
		return append(dst, src...), true, true
	}
	depthLimit := min(maxDepth, fastMaxDepth)
	var st fastSWARState
	st.allSorted = true
	st.allowDupes = true
	rootIdx, end, status := st.parseObject(src, 0, 0, depthLimit)
	if status != fastStatusOK || end != len(src) {
		return dst, false, false
	}
	if st.allSorted {
		if len(dst) == 0 {
			return src, true, true
		}
		return append(dst, src...), true, true
	}
	base := len(dst)
	if cap(dst)-base < len(src) {
		grown := make([]byte, base, base+len(src))
		copy(grown, dst)
		dst = grown
	}
	out = dst[:base+len(src)]
	var spanScratch [0]TokenSpan
	off, _ := st.emitObjectInto(out[base:], 0, src, spanScratch[:0], rootIdx, false)
	return out[:base+off], false, true
}

// ScanPlainASCIIString advances past a quoted printable-ASCII JSON string
// containing no escapes or control bytes, using 8-byte SWAR scanning.
func ScanPlainASCIIString(src []byte, pos int) (int, bool) {
	n := len(src)
	if pos < 0 || pos >= n || src[pos] != '"' {
		return 0, false
	}
	i := pos + 1
	for i+8 <= n {
		if m := scanner.StringSpecialMask64(binary.LittleEndian.Uint64(src[i:])); m != 0 {
			at := i + (bits.TrailingZeros64(m) >> 3)
			if src[at] == '"' {
				return at + 1, true
			}
			return 0, false
		}
		i += 8
	}
	for i < n {
		b := src[i]
		if b == '"' {
			return i + 1, true
		}
		if b < 0x20 || b >= 0x80 || b == '\\' {
			return 0, false
		}
		i++
	}
	return 0, false
}

// ScanASCIINumber advances past a valid JSON number starting at pos.
func ScanASCIINumber(src []byte, pos int) (int, bool) {
	i := pos
	if i < 0 || i >= len(src) {
		return 0, false
	}
	if src[i] == '-' {
		i++
		if i >= len(src) {
			return 0, false
		}
	}
	if src[i] == '0' {
		i++
	} else if src[i] >= '1' && src[i] <= '9' {
		i++
		for i < len(src) && src[i] >= '0' && src[i] <= '9' {
			i++
		}
	} else {
		return 0, false
	}
	if i < len(src) && src[i] == '.' {
		i++
		if i >= len(src) || src[i] < '0' || src[i] > '9' {
			return 0, false
		}
		i++
		for i < len(src) && src[i] >= '0' && src[i] <= '9' {
			i++
		}
	}
	if i < len(src) && (src[i] == 'e' || src[i] == 'E') {
		i++
		if i < len(src) && (src[i] == '+' || src[i] == '-') {
			i++
		}
		if i >= len(src) || src[i] < '0' || src[i] > '9' {
			return 0, false
		}
		i++
		for i < len(src) && src[i] >= '0' && src[i] <= '9' {
			i++
		}
	}
	return i, true
}

func fastSinglePassSWAR(
	dst, src []byte,
	spans []TokenSpan,
	base, depthLimit int,
) ([]byte, []TokenSpan, int) {
	if depthLimit <= 0 {
		return dst, spans, fastStatusReject
	}
	if len(src) == 2 {
		dst = append(dst, '{', '}')
		spans = append(spans, TokenSpan{Start: 0, End: 2})
		return dst, spans, fastStatusOK
	}
	var st fastSWARState
	st.allSorted = true
	rootIdx, end, status := st.parseObject(src, 0, 0, depthLimit)
	if status != fastStatusOK {
		return dst, spans, status
	}
	if end != len(src) || st.nSpans > cap(spans) {
		return dst, spans, fastStatusReject
	}
	out := dst[base : base+len(src)]
	if st.allSorted {
		copy(out, src)
		spans = st.emitSpansOnly(spans[:0], rootIdx)
		return dst[:base+len(src)], spans, fastStatusOK
	}
	var off int
	off, spans = st.emitObjectInto(out, 0, src, spans[:0], rootIdx, true)
	return dst[:base+off], spans, fastStatusOK
}

func (st *fastSWARState) parseObject(src []byte, pos, depth, depthLimit int) (objIdx int, end int, status int) {
	if pos >= len(src) || src[pos] != '{' || depth >= depthLimit {
		return 0, 0, fastStatusReject
	}
	if st.nObj >= len(st.objs) {
		return 0, 0, fastStatusFallback
	}
	objIdx = st.nObj
	st.nObj++
	i := pos + 1
	if i >= len(src) {
		return 0, 0, fastStatusReject
	}
	if src[i] == '}' {
		st.objs[objIdx] = fastSWARNode{first: uint8(st.nMem), count: 0}
		st.nSpans++
		return objIdx, i + 1, fastStatusOK
	}
	var local [fastSWARMaxObjMem]fastSWARMember
	count := 0
	sorted := true
	var prevKey []byte
	for {
		if i >= len(src) || src[i] != '"' {
			return 0, 0, fastStatusReject
		}
		if count >= fastSWARMaxObjMem {
			return 0, 0, fastStatusFallback
		}
		kStart := i + 1
		kEnd, strOK := ScanPlainASCIIString(src, i)
		if !strOK || kEnd >= len(src) || src[kEnd] != ':' {
			return 0, 0, fastStatusReject
		}
		curKey := src[kStart : kEnd-1]
		if count > 0 {
			if len(prevKey) > 0 && len(curKey) > 0 && prevKey[0] != curKey[0] {
				if prevKey[0] > curKey[0] {
					sorted = false
				}
			} else {
				cmp := bytes.Compare(prevKey, curKey)
				if cmp == 0 && !st.allowDupes {
					return 0, 0, fastStatusReject
				}
				if cmp > 0 {
					sorted = false
				}
			}
		}
		prevKey = curKey
		vStart := kEnd + 1
		if vStart >= len(src) {
			return 0, 0, fastStatusReject
		}
		var vEnd int
		var childIdx int16 = -1
		var kind uint8
		var vOK bool
		switch src[vStart] {
		case '"':
			vEnd, vOK = ScanPlainASCIIString(src, vStart)
			st.nSpans++
		case '{':
			if vStart+1 < len(src) && src[vStart+1] == '}' {
				if st.allowDupes && depth+1 >= depthLimit {
					return 0, 0, fastStatusReject
				}
				vEnd, vOK = vStart+2, true
				st.nSpans++
			} else {
				var ci int
				var vStatus int
				ci, vEnd, vStatus = st.parseObject(src, vStart, depth+1, depthLimit)
				if vStatus != fastStatusOK {
					return 0, 0, vStatus
				}
				childIdx = int16(ci)
				kind = 1
				vOK = true
			}
		case '[':
			if vStart+1 < len(src) && src[vStart+1] == ']' {
				if st.allowDupes && depth+1 >= depthLimit {
					return 0, 0, fastStatusReject
				}
				vEnd, vOK = vStart+2, true
				st.nSpans++
			} else {
				var ai int
				var vStatus int
				ai, vEnd, vStatus = st.parseFlatArray(src, vStart, depth+1, depthLimit)
				if vStatus != fastStatusOK {
					return 0, 0, vStatus
				}
				childIdx = int16(ai)
				kind = 2
				vOK = true
			}
		case 't':
			if vStart+4 <= len(src) && binary.LittleEndian.Uint32(src[vStart:]) == fastLitTrueLE {
				vEnd, vOK = vStart+4, true
				st.nSpans++
			}
		case 'f':
			if vStart+5 <= len(src) && binary.LittleEndian.Uint32(src[vStart:]) == fastLitFalsLE && src[vStart+4] == 'e' {
				vEnd, vOK = vStart+5, true
				st.nSpans++
			}
		case 'n':
			if vStart+4 <= len(src) && binary.LittleEndian.Uint32(src[vStart:]) == fastLitNullLE {
				vEnd, vOK = vStart+4, true
				st.nSpans++
			}
		default:
			vEnd, vOK = ScanASCIINumber(src, vStart)
			st.nSpans++
		}
		if !vOK || vEnd >= len(src) {
			return 0, 0, fastStatusReject
		}
		local[count] = fastSWARMember{
			keyStart: uint16(kStart),
			keyEnd:   uint16(kEnd - 1),
			valStart: uint16(vStart),
			valEnd:   uint16(vEnd),
			childIdx: childIdx,
			kind:     kind,
		}
		count++
		i = vEnd
		if src[i] == ',' {
			i++
			continue
		}
		if src[i] == '}' {
			i++
			break
		}
		return 0, 0, fastStatusReject
	}
	if !sorted {
		st.allSorted = false
		for a := 1; a < count; a++ {
			cur := local[a]
			curKey := src[cur.keyStart:cur.keyEnd]
			b := a - 1
			for b >= 0 {
				pk := src[local[b].keyStart:local[b].keyEnd]
				if len(pk) > 0 && len(curKey) > 0 && pk[0] != curKey[0] {
					if pk[0] < curKey[0] {
						break
					}
				} else {
					cmp := bytes.Compare(pk, curKey)
					if cmp == 0 {
						if !st.allowDupes {
							return 0, 0, fastStatusReject
						}
						break
					}
					if cmp < 0 {
						break
					}
				}
				local[b+1] = local[b]
				b--
			}
			local[b+1] = cur
		}
	}
	if st.nMem+count > len(st.members) {
		return 0, 0, fastStatusFallback
	}
	base := st.nMem
	st.nMem += count
	copy(st.members[base:base+count], local[:count])
	st.objs[objIdx] = fastSWARNode{first: uint8(base), count: uint8(count)}
	return objIdx, i, fastStatusOK
}

func (st *fastSWARState) parseFlatArray(src []byte, pos, depth, depthLimit int) (arrIdx int, end int, status int) {
	if depth >= depthLimit {
		return 0, 0, fastStatusReject
	}
	if st.nArr >= len(st.arrs) {
		return 0, 0, fastStatusFallback
	}
	arrIdx = st.nArr
	st.nArr++
	first := st.nElem
	i := pos + 1
	for {
		if i >= len(src) {
			return 0, 0, fastStatusReject
		}
		if st.nElem >= len(st.arrElems) {
			return 0, 0, fastStatusFallback
		}
		eStart := i
		var eEnd int
		var ok bool
		switch src[i] {
		case '"':
			eEnd, ok = ScanPlainASCIIString(src, i)
		case '{', '[':
			return 0, 0, fastStatusFallback
		case 't':
			if i+4 <= len(src) && binary.LittleEndian.Uint32(src[i:]) == fastLitTrueLE {
				eEnd, ok = i+4, true
			}
		case 'f':
			if i+5 <= len(src) && binary.LittleEndian.Uint32(src[i:]) == fastLitFalsLE && src[i+4] == 'e' {
				eEnd, ok = i+5, true
			}
		case 'n':
			if i+4 <= len(src) && binary.LittleEndian.Uint32(src[i:]) == fastLitNullLE {
				eEnd, ok = i+4, true
			}
		default:
			eEnd, ok = ScanASCIINumber(src, i)
		}
		if !ok || eEnd >= len(src) {
			return 0, 0, fastStatusReject
		}
		st.arrElems[st.nElem] = fastSWARSpan16{start: uint16(eStart), end: uint16(eEnd)}
		st.nElem++
		st.nSpans++
		i = eEnd
		if src[i] == ',' {
			i++
			continue
		}
		if src[i] == ']' {
			st.arrs[arrIdx] = fastSWARNode{first: uint8(first), count: uint8(st.nElem - first)}
			return arrIdx, i + 1, fastStatusOK
		}
		return 0, 0, fastStatusReject
	}
}

func (st *fastSWARState) emitSpansOnly(spans []TokenSpan, objIdx int) []TokenSpan {
	node := st.objs[objIdx]
	count := int(node.count)
	if count == 0 {
		return spans
	}
	members := st.members[int(node.first) : int(node.first)+count]
	for m := range count {
		mem := members[m]
		switch mem.kind {
		case 1:
			spans = st.emitSpansOnly(spans, int(mem.childIdx))
		case 2:
			an := st.arrs[int(mem.childIdx)]
			elems := st.arrElems[int(an.first) : int(an.first)+int(an.count)]
			for e := range elems {
				el := elems[e]
				spans = append(spans, TokenSpan{Start: uint32(el.start), End: uint32(el.end)})
			}
		default:
			spans = append(spans, TokenSpan{Start: uint32(mem.valStart), End: uint32(mem.valEnd)})
		}
	}
	return spans
}

func (st *fastSWARState) emitObjectInto(
	out []byte,
	off int,
	src []byte,
	spans []TokenSpan,
	objIdx int,
	emitSpans bool,
) (int, []TokenSpan) {
	node := st.objs[objIdx]
	count := int(node.count)
	if count == 0 {
		out[off] = '{'
		out[off+1] = '}'
		if emitSpans {
			spans = append(spans, TokenSpan{Start: uint32(off), End: uint32(off + 2)})
		}
		return off + 2, spans
	}
	members := st.members[int(node.first) : int(node.first)+count]
	out[off] = '{'
	off++
	for m := range count {
		if m > 0 {
			out[off] = ','
			off++
		}
		mem := members[m]
		kStart := int(mem.keyStart) - 1
		kEnd := int(mem.keyEnd) + 1
		off = fastCopyToken(out, off, src[kStart:kEnd])
		out[off] = ':'
		off++
		switch mem.kind {
		case 1:
			off, spans = st.emitObjectInto(out, off, src, spans, int(mem.childIdx), emitSpans)
		case 2:
			an := st.arrs[int(mem.childIdx)]
			elems := st.arrElems[int(an.first) : int(an.first)+int(an.count)]
			out[off] = '['
			off++
			for e := range elems {
				if e > 0 {
					out[off] = ','
					off++
				}
				el := elems[e]
				s := off
				off = fastCopyToken(out, off, src[el.start:el.end])
				if emitSpans {
					spans = append(spans, TokenSpan{Start: uint32(s), End: uint32(off)})
				}
			}
			out[off] = ']'
			off++
		default:
			s := off
			off = fastCopyToken(out, off, src[mem.valStart:mem.valEnd])
			if emitSpans {
				spans = append(spans, TokenSpan{Start: uint32(s), End: uint32(off)})
			}
		}
	}
	out[off] = '}'
	return off + 1, spans
}

func fastCopyToken(out []byte, off int, tok []byte) int {
	n := len(tok)
	if n <= 8 {
		for k := range n {
			out[off+k] = tok[k]
		}
		return off + n
	}
	copy(out[off:], tok)
	return off + n
}

func fastCompareKeys(src []byte, aStart, aEnd, bStart, bEnd uint32) int {
	a := src[aStart:aEnd]
	b := src[bStart:bEnd]
	if len(a) > 0 && len(b) > 0 && a[0] != b[0] {
		if a[0] < b[0] {
			return -1
		}
		return 1
	}
	return bytes.Compare(a, b)
}

func fastSkipValue(src []byte, pos, depth, depthLimit int) (int, bool) {
	if pos >= len(src) {
		return 0, false
	}
	switch src[pos] {
	case '"':
		return ScanPlainASCIIString(src, pos)
	case 't':
		if pos+4 <= len(src) && string(src[pos:pos+4]) == "true" {
			return pos + 4, true
		}
		return 0, false
	case 'f':
		if pos+5 <= len(src) && string(src[pos:pos+5]) == "false" {
			return pos + 5, true
		}
		return 0, false
	case 'n':
		if pos+4 <= len(src) && string(src[pos:pos+4]) == "null" {
			return pos + 4, true
		}
		return 0, false
	case '{':
		if depth >= depthLimit {
			return 0, false
		}
		i := pos + 1
		if i < len(src) && src[i] == '}' {
			return i + 1, true
		}
		for {
			kEnd, ok := ScanPlainASCIIString(src, i)
			if !ok || kEnd >= len(src) || src[kEnd] != ':' {
				return 0, false
			}
			vEnd, ok := fastSkipValue(src, kEnd+1, depth+1, depthLimit)
			if !ok || vEnd >= len(src) {
				return 0, false
			}
			if src[vEnd] == '}' {
				return vEnd + 1, true
			}
			if src[vEnd] != ',' {
				return 0, false
			}
			i = vEnd + 1
		}
	case '[':
		if depth >= depthLimit {
			return 0, false
		}
		i := pos + 1
		if i < len(src) && src[i] == ']' {
			return i + 1, true
		}
		for {
			vEnd, ok := fastSkipValue(src, i, depth+1, depthLimit)
			if !ok || vEnd >= len(src) {
				return 0, false
			}
			if src[vEnd] == ']' {
				return vEnd + 1, true
			}
			if src[vEnd] != ',' {
				return 0, false
			}
			i = vEnd + 1
		}
	default:
		return ScanASCIINumber(src, pos)
	}
}

func fastEmitValue(
	dst, src []byte,
	vStart, vEnd, rootBase int,
	spans []TokenSpan,
	members []fastMember,
	memberBase, depth, depthLimit int,
) ([]byte, []TokenSpan, bool) {
	c := src[vStart]
	switch c {
	case '{':
		if vEnd-vStart == 2 {
			if len(spans) == cap(spans) {
				return dst, spans, false
			}
			s := len(dst) - rootBase
			dst = append(dst, '{', '}')
			spans = append(spans, TokenSpan{Start: uint32(s), End: uint32(s + 2)})
			return dst, spans, true
		}
		var ok bool
		dst, spans, _, ok = fastEmitObjectAt(
			dst, src, vStart, rootBase, spans, members, memberBase, depth, depthLimit,
		)
		return dst, spans, ok
	case '[':
		if vEnd-vStart == 2 {
			if len(spans) == cap(spans) {
				return dst, spans, false
			}
			s := len(dst) - rootBase
			dst = append(dst, '[', ']')
			spans = append(spans, TokenSpan{Start: uint32(s), End: uint32(s + 2)})
			return dst, spans, true
		}
		dst = append(dst, '[')
		i := vStart + 1
		first := true
		for {
			if !first {
				dst = append(dst, ',')
			}
			first = false
			elemEnd, ok := fastSkipValue(src, i, depth, depthLimit)
			if !ok {
				return dst, spans, false
			}
			dst, spans, ok = fastEmitValue(
				dst, src, i, elemEnd, rootBase, spans, members, memberBase, depth+1, depthLimit,
			)
			if !ok {
				return dst, spans, false
			}
			if src[elemEnd] == ']' {
				dst = append(dst, ']')
				return dst, spans, true
			}
			if src[elemEnd] != ',' {
				return dst, spans, false
			}
			i = elemEnd + 1
		}
	default:
		if len(spans) == cap(spans) {
			return dst, spans, false
		}
		s := len(dst) - rootBase
		dst = append(dst, src[vStart:vEnd]...)
		spans = append(spans, TokenSpan{Start: uint32(s), End: uint32(len(dst) - rootBase)})
		return dst, spans, true
	}
}

func fastEmitObjectAt(
	dst, src []byte,
	pos, rootBase int,
	spans []TokenSpan,
	members []fastMember,
	memberBase, depth, depthLimit int,
) ([]byte, []TokenSpan, int, bool) {
	if pos >= len(src) || src[pos] != '{' || depth >= depthLimit {
		return dst, spans, 0, false
	}
	i := pos + 1
	if i < len(src) && src[i] == '}' {
		if len(spans) == cap(spans) {
			return dst, spans, 0, false
		}
		s := len(dst) - rootBase
		dst = append(dst, '{', '}')
		spans = append(spans, TokenSpan{Start: uint32(s), End: uint32(s + 2)})
		return dst, spans, i + 1, true
	}
	count := 0
	sorted := true
	for {
		if memberBase+count >= len(members) {
			return dst, spans, 0, false
		}
		kEnd, ok := ScanPlainASCIIString(src, i)
		if !ok || kEnd >= len(src) || src[kEnd] != ':' {
			return dst, spans, 0, false
		}
		vStart := kEnd + 1
		vEnd, ok := fastSkipValue(src, vStart, depth+1, depthLimit)
		if !ok || vEnd >= len(src) {
			return dst, spans, 0, false
		}
		m := fastMember{
			keyStart: uint32(i + 1),
			keyEnd:   uint32(kEnd - 1),
			valStart: uint32(vStart),
			valEnd:   uint32(vEnd),
		}
		if count > 0 {
			prev := members[memberBase+count-1]
			cmp := fastCompareKeys(src, prev.keyStart, prev.keyEnd, m.keyStart, m.keyEnd)
			if cmp == 0 {
				return dst, spans, 0, false
			}
			if cmp > 0 {
				sorted = false
			}
		}
		members[memberBase+count] = m
		count++
		if src[vEnd] == '}' {
			i = vEnd + 1
			break
		}
		if src[vEnd] != ',' {
			return dst, spans, 0, false
		}
		i = vEnd + 1
	}
	seg := members[memberBase : memberBase+count]
	if !sorted {
		for a := 1; a < len(seg); a++ {
			cur := seg[a]
			b := a
			for b > 0 {
				cmp := fastCompareKeys(src, seg[b-1].keyStart, seg[b-1].keyEnd, cur.keyStart, cur.keyEnd)
				if cmp == 0 {
					return dst, spans, 0, false
				}
				if cmp < 0 {
					break
				}
				seg[b] = seg[b-1]
				b--
			}
			seg[b] = cur
		}
	}
	dst = append(dst, '{')
	for idx, m := range seg {
		if idx > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, src[m.keyStart-1:m.keyEnd+1]...)
		dst = append(dst, ':')
		var ok bool
		dst, spans, ok = fastEmitValue(
			dst, src, int(m.valStart), int(m.valEnd), rootBase, spans, members, memberBase+count, depth+1, depthLimit,
		)
		if !ok {
			return dst, spans, 0, false
		}
	}
	dst = append(dst, '}')
	return dst, spans, i, true
}
