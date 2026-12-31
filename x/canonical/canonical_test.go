package canonical

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"
	"unsafe"

	"github.com/thesyncim/vibejson"
	"github.com/thesyncim/vibejson/document"
)

const competitiveShapeJSON = "{\"id\":7,\"name\":\"user-7\",\"country\":\"DE\",\"score\":481,\"active\":true," +
	"\"profile\":{\"tier\":\"pro\",\"region\":\"eu-west-1\",\"joined\":\"2020-04-17\"}," +
	"\"tags\":[\"alpha\",\"beta\"],\"note\":\"steady state, no anomalies observed in the last reporting window\"}"

func buildTestIndex(t testing.TB, src []byte) vibejson.Index {
	t.Helper()
	storage := make([]vibejson.IndexEntry, 0, 64)
	for {
		index, err := vibejson.BuildIndex(src, storage)
		if err == nil {
			return index
		}
		if !errors.Is(err, document.ErrIndexFull) {
			t.Fatalf("BuildIndex(%q): %v", src, err)
		}
		storage = make([]vibejson.IndexEntry, 0, 2*cap(storage)+64)
	}
}

func checkCanonicalAgainstLibrary(t testing.TB, ws *Workspace, src []byte) {
	t.Helper()
	want, err := vibejson.AppendCanonicalize(nil, src)
	if err != nil {
		t.Fatalf("AppendCanonicalize(%q): %v", src, err)
	}
	index := buildTestIndex(t, src)
	got, err := AppendIndexed(nil, index, ws)
	if err != nil {
		t.Fatalf("AppendIndexed(%q): %v", src, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("canonical render diverges from library:\n src  %q\n got  %q\n want %q", src, got, want)
	}
	spanStorage := make([]TokenSpan, 0, len(index.Entries))
	spanned, certificate, err := AppendIndexedSpans(nil, index, ws, spanStorage)
	if err != nil {
		t.Fatalf("AppendIndexedSpans(%q): %v", src, err)
	}
	if !certificate.Valid() || !bytes.Equal(spanned, want) || !bytes.Equal(certificate.Bytes(), want) {
		t.Fatalf("spanned canonical render diverges:\n src  %q\n got  %q\n cert %q\n want %q",
			src, spanned, certificate.Bytes(), want)
	}
	wantCheck := bytes.Equal(src, want)
	if gotCheck := IndexIsCanonical(index, ws); gotCheck != wantCheck {
		t.Fatalf("IndexIsCanonical(%q) = %v, want %v (canonical form %q)", src, gotCheck, wantCheck, want)
	}
	if gotCheck := IndexIsCanonicalValidatedTape(index, ws); gotCheck != wantCheck {
		t.Fatalf("IndexIsCanonicalValidatedTape(%q) = %v, want %v (canonical form %q)", src, gotCheck, wantCheck, want)
	}
	canonIndex := buildTestIndex(t, want)
	wantSpans := AppendHoleSpans(make([]TokenSpan, 0, len(canonIndex.Entries)), canonIndex)
	if !slices.Equal(certificate.Spans(), wantSpans) {
		t.Fatalf("rendered span certificate diverges:\n src  %q\n got  %#v\n want %#v",
			src, certificate.Spans(), wantSpans)
	}
	indexedCert, ok := SpanIndexOf(canonIndex, ws, make([]TokenSpan, 0, len(canonIndex.Entries)))
	if !ok || !indexedCert.Valid() || !bytes.Equal(indexedCert.Bytes(), want) || !slices.Equal(indexedCert.Spans(), wantSpans) {
		t.Fatalf("SpanIndexOf = ok %v valid %v bytes %q spans %#v; want %q / %#v",
			ok, indexedCert.Valid(), indexedCert.Bytes(), indexedCert.Spans(), want, wantSpans)
	}
	again, err := AppendIndexed(nil, canonIndex, ws)
	if err != nil {
		t.Fatalf("AppendIndexed(canonical %q): %v", want, err)
	}
	if !bytes.Equal(again, want) {
		t.Fatalf("canonical render not idempotent:\n once  %q\n twice %q", want, again)
	}
	if !IndexIsCanonical(canonIndex, ws) {
		t.Fatalf("IndexIsCanonical rejects its own render: %q", want)
	}
	if !IndexIsCanonicalValidatedTape(canonIndex, ws) {
		t.Fatalf("IndexIsCanonicalValidatedTape rejects its own render: %q", want)
	}
}

func TestWorkspaceCapacityBytes(t *testing.T) {
	if got := int(unsafe.Sizeof(canonicalMember{})); got != canonicalMemberSize {
		t.Fatalf("canonicalMemberSize = %d, actual unsafe.Sizeof = %d", canonicalMemberSize, got)
	}
	var nilWS *Workspace
	if got := nilWS.CapacityBytes(); got != 0 {
		t.Fatalf("nil Workspace.CapacityBytes = %d, want 0", got)
	}
	ws := NewWorkspace(16, 128)
	want := uint64(32*canonicalMemberSize + 128)
	if got := ws.CapacityBytes(); got != want {
		t.Fatalf("CapacityBytes = %d, want %d", got, want)
	}
}

func TestZeroSpanIndexAccessors(t *testing.T) {
	var zero SpanIndex
	if zero.Valid() || zero.Bytes() != nil || zero.Spans() != nil {
		t.Fatalf("zero SpanIndex should be invalid with nil slices: %+v", zero)
	}
}

func TestCanonicalRenderHandcrafted(t *testing.T) {
	ws := &Workspace{}
	cases := []string{
		"null", "true", "false", "0", "-0", "1e9", "1E+9", "-0.5",
		`"x"`, `""`, "123456789012345678901234567890",
		"{}", "[]", "{ }", "[ ]", `{"a":{ },"b":[  ]}`,
		`{"b":1,"a":2}`, `{"a":2,"b":1}`,
		`{"b":{"d":1,"c":2},"a":[3,2,1]}`,
		`[{"z":1,"y":2},{"y":1,"z":2}]`,
		`{"a":1,"a":2}`, `{"a":2,"a":1}`,
		`{"b":0,"a":1,"a":2,"a":3}`,
		"  {\n\t\"b\" : 1 ,\r\n \"a\" : [ 1 , 2 ] }  ",
		`"\u0041"`, `"\/"`, `"/"`, `"\n"`, `"\u000a"`,
		`"\u000A"`, `"\t\r\b\f"`, `"\""`, `"\\"`,
		`"\u0022"`, `"\u005C"`, `"\u0000"`, `"\u001f"`,
		`"\u001F"`,
		`"\uD83D\uDE00"`, "\"\U0001F600\"", "{\"\U0001F600\":1}",
		"\"a\u2028b\"", "\"a\u2029b\"", `"\u2028"`, `"\u2029"`,
		"\"\u2028start\"", "\"end\u2029\"",
		"{\"a\u2028\":1}", "{\"a\u2029\":1}", `{"\u2028":1}`,
		"{\"é\":\"x\u2028y\",\"→\":\"z\u2029w\"}",
		"{\"\u2028\":1,\"\\u2028\":2}",
		`{"\u2028":1,"\u2029":2}`,
		`{"\u0063":1,"b":2}`, `{"b":1,"\u0061":2}`,
		`{"é":1,"→":2,"z":3}`, `"héllo → wörld"`,
		competitiveShapeJSON,
	}
	for _, src := range cases {
		checkCanonicalAgainstLibrary(t, ws, []byte(src))
	}
}

func appendRandomCanonicalTestValue(dst []byte, rng *rand.Rand, depth int) []byte {
	keys := []string{
		"a", "b", "aa", "ab", "z", "id", "name", "é", `\u0061`,
		`\n`, `k\u002fx`, "→", "", "score", "active", "A", "Z",
		`\uD83D\uDE00`, "line\u2028key", "para\u2029key", `line\u2028key`,
	}
	strs := []string{
		"", "x", "hello world", `\u0041\u005A`, `line\nbreak`, `\/`,
		`emoji \ud83d\ude00`, "é→", `tab\there`, `\u001f`,
		`q\"q`, "a\u2028b", "before\u2029after", `a\u2028b`,
	}
	nums := []string{
		"0", "-0", "1", "-1", "42", "1234567890123", "0.5", "-3.25",
		"1e9", "1E+9", "2.5e-3", "999999999999999999",
		"1000000000000000000", "123456789012345678901234567890",
	}
	pad := func(dst []byte) []byte {
		for rng.IntN(3) == 0 {
			dst = append(dst, " \t\n\r"[rng.IntN(4)])
		}
		return dst
	}
	dst = pad(dst)
	kind := rng.IntN(7)
	if depth <= 0 && kind >= 5 {
		kind = rng.IntN(5)
	}
	switch kind {
	case 0:
		dst = append(dst, "null"...)
	case 1:
		if rng.IntN(2) == 0 {
			dst = append(dst, "true"...)
		} else {
			dst = append(dst, "false"...)
		}
	case 2:
		dst = append(dst, nums[rng.IntN(len(nums))]...)
	case 3, 4:
		dst = append(dst, '"')
		dst = append(dst, strs[rng.IntN(len(strs))]...)
		dst = append(dst, '"')
	case 5:
		n := rng.IntN(5)
		dst = append(dst, '[')
		for i := range n {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendRandomCanonicalTestValue(dst, rng, depth-1)
		}
		dst = pad(dst)
		dst = append(dst, ']')
	default:
		n := rng.IntN(6)
		dst = append(dst, '{')
		for i := range n {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = pad(dst)
			dst = append(dst, '"')
			dst = append(dst, keys[rng.IntN(len(keys))]...)
			dst = append(dst, '"')
			dst = pad(dst)
			dst = append(dst, ':')
			dst = appendRandomCanonicalTestValue(dst, rng, depth-1)
		}
		dst = pad(dst)
		dst = append(dst, '}')
	}
	return pad(dst)
}

func TestCanonicalRenderDifferentialGenerative(t *testing.T) {
	ws := &Workspace{}
	rng := rand.New(rand.NewPCG(0x5EED, 0xD1FF))
	for range 4000 {
		src := appendRandomCanonicalTestValue(nil, rng, 4)
		checkCanonicalAgainstLibrary(t, ws, src)
	}
}

func TestCanonicalRenderWideObject(t *testing.T) {
	ws := &Workspace{}
	var src []byte
	src = append(src, '{')
	rng := rand.New(rand.NewPCG(7, 11))
	for i := range 200 {
		if i > 0 {
			src = append(src, ',')
		}
		src = append(src, '"', 'k')
		src = strconv.AppendInt(src, int64(rng.IntN(50)), 10)
		src = append(src, '"', ':')
		src = strconv.AppendInt(src, int64(i), 10)
	}
	src = append(src, '}')
	checkCanonicalAgainstLibrary(t, ws, src)
}

func TestCanonicalCheckRejectsNonCanonical(t *testing.T) {
	ws := &Workspace{}
	cases := []string{
		" {}", "{} ", `{"a" :1}`, `{"a": 1}`, `{"b":1,"a":2}`,
		"[1, 2]", "{ }", "[ ]",
		`"\u0041"`, `"\/"`, `"\u000A"`, `"\u000a"`,
		`"\uD83D\uDE00"`, `"\u001F"`,
		`{"\u0063":1,"b":2}`,
	}
	for _, src := range cases {
		index := buildTestIndex(t, []byte(src))
		if IndexIsCanonical(index, ws) {
			t.Errorf("IndexIsCanonical(%q) = true, want false", src)
		}
	}
	if IndexIsCanonical(vibejson.Index{}, ws) {
		t.Error("IndexIsCanonical(zero index) = true, want false")
	}
	if IndexIsCanonical(buildTestIndex(t, []byte("{}")), nil) {
		t.Error("IndexIsCanonical(nil ws) = true, want false")
	}
	if IndexIsCanonicalValidatedTape(buildTestIndex(t, []byte("{}")), nil) {
		t.Error("IndexIsCanonicalValidatedTape(nil ws) = true, want false")
	}
}

func TestIndexIsCanonicalStillChecksUTF8ForMutatedSource(t *testing.T) {
	src := []byte(`"é"`)
	index := buildTestIndex(t, src)
	src[1] = 0xff
	if IndexIsCanonical(index, &Workspace{}) {
		t.Fatalf("IndexIsCanonical accepted mutated invalid UTF-8 source %x", src)
	}
}

func TestCanonicalRenderEmptyTapeFailsClosed(t *testing.T) {
	ws := &Workspace{}
	if _, err := AppendIndexed(nil, vibejson.Index{}, ws); !errors.Is(err, ErrEmptyTape) {
		t.Fatalf("AppendIndexed(zero index) err = %v, want ErrEmptyTape", err)
	}
	index := buildTestIndex(t, []byte(competitiveShapeJSON))
	if _, err := AppendIndexed(nil, index, nil); !errors.Is(err, ErrEmptyTape) {
		t.Fatalf("AppendIndexed(nil ws) err = %v, want ErrEmptyTape", err)
	}
	if _, _, err := AppendIndexedSpans(nil, vibejson.Index{}, ws, nil); !errors.Is(err, ErrEmptyTape) {
		t.Fatalf("AppendIndexedSpans(zero index) err = %v, want ErrEmptyTape", err)
	}
	if _, _, err := AppendIndexedSpans(nil, index, ws, make([]TokenSpan, 0, len(index.Entries)-1)); !errors.Is(err, document.ErrIndexFull) {
		t.Fatalf("short span scratch err = %v, want ErrIndexFull", err)
	}
}

func TestCanonicalRenderZeroAllocs(t *testing.T) {
	ws := &Workspace{}
	src := []byte(competitiveShapeJSON)
	index := buildTestIndex(t, src)
	dst := make([]byte, 0, 4*len(src))
	spans := make([]TokenSpan, 0, len(index.Entries))
	dst, err := AppendIndexed(dst[:0], index, ws)
	if err != nil {
		t.Fatal(err)
	}
	canonIndex := buildTestIndex(t, append([]byte(nil), dst...))
	if allocs := testing.AllocsPerRun(200, func() {
		dst, _ = AppendIndexed(dst[:0], index, ws)
	}); allocs != 0 {
		t.Errorf("AppendIndexed allocates %.1f/op, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(200, func() {
		dst, _, _ = AppendIndexedSpans(dst[:0], index, ws, spans[:0])
	}); allocs != 0 {
		t.Errorf("AppendIndexedSpans allocates %.1f/op, want 0", allocs)
	}
	ok := true
	if allocs := testing.AllocsPerRun(200, func() {
		_, indexed := SpanIndexOf(canonIndex, ws, spans[:0])
		ok = ok && indexed
	}); allocs != 0 {
		t.Errorf("SpanIndexOf allocates %.1f/op, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(200, func() {
		ok = ok && IndexIsCanonical(canonIndex, ws)
	}); allocs != 0 {
		t.Errorf("IndexIsCanonical allocates %.1f/op, want 0", allocs)
	}
	validatedOK := true
	if allocs := testing.AllocsPerRun(200, func() {
		validatedOK = validatedOK && IndexIsCanonicalValidatedTape(canonIndex, ws)
	}); allocs != 0 {
		t.Errorf("IndexIsCanonicalValidatedTape allocates %.1f/op, want 0", allocs)
	}
	if !ok || !validatedOK {
		t.Fatalf("canonical checks failed: ok=%v validatedOK=%v", ok, validatedOK)
	}
}

func checkFastCanonicalMatchesSlow(t testing.TB, src []byte) {
	t.Helper()
	var indexBuf [512]vibejson.IndexEntry
	var spanSlow [512]TokenSpan
	var spanFast [512]TokenSpan
	var dstSlow [4096]byte
	var dstFast [4096]byte
	ws := NewWorkspace(512, 4096)

	fastOut, fastIdx, fastOK := AppendFastASCIISpans(dstFast[:0], src, spanFast[:0], 0)
	if !fastOK {
		return
	}
	index, err := vibejson.BuildIndexOptions(src, indexBuf[:], document.IndexOptions{})
	if err != nil {
		t.Fatalf("fast path accepted invalid JSON %q, slow error: %v", src, err)
	}
	var slowOut []byte
	var slowIdx SpanIndex
	if idx, ok := SpanIndexOf(index, &ws, spanSlow[:0]); ok {
		slowOut = src
		slowIdx = idx
	} else {
		slowOut, slowIdx, err = AppendIndexedSpans(dstSlow[:0], index, &ws, spanSlow[:0])
		if err != nil {
			t.Fatalf("slow AppendIndexedSpans failed on %q: %v", src, err)
		}
	}
	if !bytes.Equal(fastOut, slowOut) {
		t.Fatalf("canonical mismatch for %q:\n  fast=%q\n  slow=%q", src, fastOut, slowOut)
	}
	if !bytes.Equal(fastIdx.Bytes(), slowIdx.Bytes()) {
		t.Fatalf("span index bytes mismatch for %q", src)
	}
	if !slices.Equal(fastIdx.Spans(), slowIdx.Spans()) {
		t.Fatalf("spans mismatch for %q:\n  fast=%v\n  slow=%v", src, fastIdx.Spans(), slowIdx.Spans())
	}
}

func TestFastCanonicalASCIISpansParityAndFailClosed(t *testing.T) {
	accepted := []string{
		`{}`,
		`{"a":1}`,
		`{"z":1,"a":2}`,
		`{"id":42,"name":"user-42","country":"PT","score":99,"active":true,"profile":{"tier":"pro","region":"eu","joined":"2024-01-02"},"tags":["a","b"],"note":"hello world"}`,
		`{"e":[],"o":{},"b":false,"n":null,"f":-0.25e+3,"i":0,"big":999999999999999999}`,
		`{"a":[1,[2,{"y":true,"x":null}],{}]}`,
		`{"k":"printable !#$%&'()*+,-./:;<=>?@[]^_{|}~"}`,
		"{\"a\":\"\x7f\"}",
	}
	for _, s := range accepted {
		var dst [2048]byte
		var spans [128]TokenSpan
		if _, _, ok := AppendFastASCIISpans(dst[:0], []byte(s), spans[:0], 0); !ok {
			t.Fatalf("expected fast path to accept %q", s)
		}
		checkFastCanonicalMatchesSlow(t, []byte(s))
	}

	declined := []string{
		``,
		`[]`,
		`"str"`,
		`{"a": 1}`,
		` {"a":1}`,
		`{"a":1,"a":2}`,
		`{"b":1,"a":2,"b":3}`,
		`{"a":"esc\n"}`,
		`{"a":"\/"}`,
		`{"a":"\u0041"}`,
		"{\"a\":\"caf\u00e9\"}",
		"{\"a\":\"line\u2028sep\"}",
		`{"a":01}`,
		`{"a":1.}`,
		`{"a":1e}`,
		`{"a":+1}`,
		`{"a":tru}`,
		`{"a":falsee}`,
		`{"a":null,}`,
		`{"a":1}x`,
		"{\"a\":\"\x01\"}",
	}
	for _, s := range declined {
		var dst [2048]byte
		var spans [128]TokenSpan
		out, _, ok := AppendFastASCIISpans(dst[:0], []byte(s), spans[:0], 0)
		if ok || len(out) != 0 {
			t.Fatalf("expected fast path to decline %q, got ok=%v out=%q", s, ok, out)
		}
	}

	// Zero-alloc warm gate.
	sample := []byte(`{"id":42,"name":"user-42","country":"PT","score":99,"active":true,"profile":{"tier":"pro","region":"eu","joined":"2024-01-02"},"tags":["a","b"],"note":"hello world"}`)
	var dst [2048]byte
	var spans [128]TokenSpan
	if allocs := testing.AllocsPerRun(1000, func() {
		_, _, ok := AppendFastASCIISpans(dst[:0], sample, spans[:0], 0)
		if !ok {
			t.Fatal("fast path rejected sample")
		}
	}); allocs != 0 {
		t.Fatalf("AppendFastASCIISpans allocs = %.2f, want 0", allocs)
	}

	// Already-canonical single-copy fast path.
	sortedSamples := []string{
		`{"a":"1","b":"12","c":"123","d":"1234","e":"12345","f":"123456","g":"1234567","h":"12345678","i":"123456789"}`,
		`{"a":true,"b":false,"c":null,"d":{"aa":1,"bb":[true,false,null,42]}}`,
		"{\"a\":\"\x20\x7e\x7f\",\"b\":\"abcdefg\",\"c\":\"abcdefgh\"}",
	}
	for _, s := range sortedSamples {
		out, _, ok := AppendFastASCIISpans(dst[:0], []byte(s), spans[:0], 0)
		if !ok || string(out) != s {
			t.Fatalf("already-canonical mismatch for %q: ok=%v out=%q", s, ok, out)
		}
		checkFastCanonicalMatchesSlow(t, []byte(s))
	}

	// Control/escape/non-ASCII bytes after plain ASCII within an 8-byte SWAR lane.
	for _, bad := range []string{
		"{\"a\":\"\x00\"\"}",
		"{\"a\":\"abc\x00def\"}",
		"{\"a\":\"abc\x1fdef\"}",
		"{\"a\":\"abc\x80def\"}",
		"{\"a\":\"abc\\def\"}",
		"{\"a\":\"abcdefg\x01\"}",
		"{\"a\":\"abcdefg\x80\"}",
	} {
		out, _, ok := AppendFastASCIISpans(dst[:0], []byte(bad), spans[:0], 0)
		if ok || len(out) != 0 {
			t.Fatalf("expected SWAR reject for %q, got ok=%v out=%q", bad, ok, out)
		}
	}
}

func TestAppendFastASCIIPreservesDuplicateOrderAndIsZeroAlloc(t *testing.T) {
	var dst [256]byte
	// Unsorted with duplicate keys: preserves original relative order.
	src := []byte(`{"b":1,"a":2,"b":3,"a":4}`)
	out, isCanon, ok := AppendFastASCII(dst[:0], src, 8)
	if !ok || isCanon {
		t.Fatalf("got isCanon=%v ok=%v, want false, true", isCanon, ok)
	}
	want := `{"a":2,"a":4,"b":1,"b":3}`
	if string(out) != want {
		t.Fatalf("got %q, want %q", out, want)
	}
	// Already canonical returns src without copying when len(dst) == 0.
	canon := []byte(want)
	out2, isCanon2, ok2 := AppendFastASCII(dst[:0], canon, 8)
	if !ok2 || !isCanon2 || !bytes.Equal(out2, canon) || &out2[0] != &canon[0] {
		t.Fatalf("already-canonical got out=%q isCanon=%v ok=%v", out2, isCanon2, ok2)
	}
	// Empty object shortcut returns src without copying when len(dst) == 0.
	empty := []byte("{}")
	out3, isCanon3, ok3 := AppendFastASCII(dst[:0], empty, 1)
	if !ok3 || !isCanon3 || string(out3) != "{}" || &out3[0] != &empty[0] {
		t.Fatalf("empty got out=%q isCanon=%v ok=%v", out3, isCanon3, ok3)
	}
	// Non-empty dst preserves existing prefix for unsorted, canonical, and empty inputs.
	for _, tc := range []struct {
		name      string
		dst       []byte
		src       []byte
		want      string
		wantCanon bool
	}{
		{"unsorted_spare", append(dst[:0], "p:"...), src, "p:" + want, false},
		{"unsorted_grow", []byte("p:"), src, "p:" + want, false},
		{"canon_spare", append(dst[:0], "p:"...), canon, "p:" + want, true},
		{"canon_grow", []byte("p:"), canon, "p:" + want, true},
		{"empty_spare", append(dst[:0], "p:"...), empty, "p:{}", true},
		{"empty_grow", []byte("p:"), empty, "p:{}", true},
	} {
		got, ic, ok := AppendFastASCII(tc.dst, tc.src, 8)
		if !ok || ic != tc.wantCanon || string(got) != tc.want {
			t.Fatalf("%s: got out=%q isCanon=%v ok=%v, want out=%q isCanon=%v ok=true",
				tc.name, got, ic, ok, tc.want, tc.wantCanon)
		}
	}
	if allocs := testing.AllocsPerRun(500, func() {
		_, _, ok := AppendFastASCII(dst[:0], src, 8)
		if !ok {
			t.Fatal("rejected")
		}
	}); allocs != 0 {
		t.Fatalf("AppendFastASCII allocs = %.2f, want 0", allocs)
	}
}

func TestFastCanonicalASCIISpansMaxDepth(t *testing.T) {
	deep := []byte(`{"a":{"b":{"c":1}}}`)
	var dst [256]byte
	var spans [64]TokenSpan
	if _, _, ok := AppendFastASCIISpans(dst[:0], deep, spans[:0], 2); ok {
		t.Fatal("expected MaxDepth=2 to decline depth-3 object")
	}
	if _, _, ok := AppendFastASCIISpans(dst[:0], deep, spans[:0], 0); !ok {
		t.Fatal("expected MaxDepth=0 to accept depth-3 object")
	}
	checkFastCanonicalMatchesSlow(t, deep)
}

func TestScanPlainASCIIStringAndNumber(t *testing.T) {
	if end, ok := ScanPlainASCIIString([]byte(`"hello world":1`), 0); !ok || end != 13 {
		t.Fatalf("ScanPlainASCIIString = (%d, %v), want (13, true)", end, ok)
	}
	if _, ok := ScanPlainASCIIString([]byte(`"x"`), -1); ok {
		t.Fatal("negative pos should fail")
	}
	if end, ok := ScanASCIINumber([]byte(`-12.34e+5,`), 0); !ok || end != 9 {
		t.Fatalf("ScanASCIINumber = (%d, %v), want (9, true)", end, ok)
	}
	if _, ok := ScanASCIINumber([]byte(`0`), -1); ok {
		t.Fatal("negative pos should fail")
	}
}

func TestSWARAndHexParity(t *testing.T) {
	quoteCases := []struct {
		in   string
		want string
	}{
		{"", `""`},
		{"hello", `"hello"`},
		{"0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ", `"0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"`},
		{"abcdefg\"h", `"abcdefg\"h"`},
		{"abcdefgh\\i", `"abcdefgh\\i"`},
		{"a\nb\rc\td\be\ff\x00\x1f", `"a\nb\rc\td\be\ff\u0000\u001f"`},
		{"utf8-αβγ-\u2028-\u2029-end", `"utf8-αβγ-\u2028-\u2029-end"`},
	}
	var dst [256]byte
	for _, tc := range quoteCases {
		got := string(vibejson.AppendStringBytes(dst[:0], []byte(tc.in)))
		if got != tc.want {
			t.Fatalf("AppendStringBytes(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	rawCases := []struct {
		raw  string
		want bool
	}{
		{`"0123456789abcdef0123456789abcdef"`, true},
		{`"hello\"world\n\r\t\b\f\\\u0001\u2028\u2029"`, true},
		{`"hello\/world"`, false},
		{`"hello\u000aworld"`, false},
		{`"hello\u001Fworld"`, false},
		{`"hello\u0020world"`, false},
		{`"01234567` + "\u2028" + `end"`, false},
		{`"01234567` + "\u2029" + `end"`, false},
	}
	for _, tc := range rawCases {
		if got := rawQuotedStringIsCanonical([]byte(tc.raw)); got != tc.want {
			t.Fatalf("rawQuotedStringIsCanonical(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}

	for _, tc := range []struct {
		in    string
		wantV int
		wantL bool
	}{
		{"0000", 0, true},
		{"2028", 0x2028, true},
		{"abcd", 0xabcd, true},
		{"abCd", 0xabcd, false},
		{"FFFF", 0xffff, false},
		{"000g", -1, false},
		{"000", -1, false},
	} {
		v, l := hex4Lower([]byte(tc.in))
		if v != tc.wantV || l != tc.wantL {
			t.Fatalf("hex4Lower(%q) = (%#x, %v), want (%#x, %v)", tc.in, v, l, tc.wantV, tc.wantL)
		}
	}

	// Warm zero-alloc gates.
	ascii := bytes.Repeat([]byte("vibejson-canonical-json-value-"), 4)
	quoted := append(append([]byte{'"'}, ascii...), '"')
	z3 := AppendZigzagVarint(nil, 12345)
	num := []byte("12345678901234567")
	for _, tc := range []struct {
		name string
		fn   func()
	}{
		{"append_string_bytes_ascii", func() { _ = vibejson.AppendStringBytes(dst[:0], ascii) }},
		{"raw_canonical_ascii", func() { _ = rawQuotedStringIsCanonical(quoted) }},
		{"decode_zigzag_3b", func() { _, _ = DecodeZigzagVarint(z3) }},
		{"int_value", func() { _, _ = IntValue(num) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if a := testing.AllocsPerRun(500, tc.fn); a != 0 {
				t.Fatalf("%s allocs = %.2f, want 0", tc.name, a)
			}
		})
	}
}

func TestExactDecimalInt64Value(t *testing.T) {
	tests := []struct {
		spelling string
		want     int64
		ok       bool
	}{
		{"", 0, false},
		{"-", 0, false},
		{"1e", 0, false},
		{"1e+", 0, false},
		{"1e-", 0, false},
		{"1e+a", 0, false},
		{"1e-a", 0, false},
		{"1e1x", 0, false},
		{"1e00a", 0, false},
		{"1e+/", 0, false},
		{"1e0000000000000000000", 1, true},
		{"0", 0, true}, {"-0.0e999999999999999999999", 0, true},
		{"1", 1, true}, {"1.0", 1, true}, {"10e-1", 1, true},
		{"0.001e3", 1, true}, {"120e-1", 12, true},
		{"1.2", 0, false}, {"1e-1", 0, false},
		{"9223372036854775807", 9223372036854775807, true},
		{"9223372036854775808", 0, false},
		{"-9223372036854775808", -9223372036854775808, true},
		{"-9223372036854775809", 0, false},
		{"1e999999999999999999999", 0, false},
	}
	for _, tc := range tests {
		got, ok := ExactDecimalInt64Value([]byte(tc.spelling))
		if got != tc.want || ok != tc.ok {
			t.Errorf("ExactDecimalInt64Value(%q) = (%d, %v), want (%d, %v)",
				tc.spelling, got, ok, tc.want, tc.ok)
		}
	}
}

func checkCanonicalIntRoundTrip(t testing.TB, spelling []byte, wantAdmit bool) {
	t.Helper()
	v, ok := IntValue(spelling)
	if ok != wantAdmit {
		t.Fatalf("IntValue(%q) admitted=%v, want %v", spelling, ok, wantAdmit)
	}
	if !ok {
		return
	}
	payload := AppendZigzagVarint(nil, v)
	decoded, n := DecodeZigzagVarint(payload)
	if n != len(payload) || decoded != v {
		t.Fatalf("zigzag round trip of %q: got (%d, %d), want (%d, %d)", spelling, decoded, n, v, len(payload))
	}
	regen := AppendInt(nil, decoded)
	if !bytes.Equal(regen, spelling) {
		t.Fatalf("regeneration of %q produced %q", spelling, regen)
	}
}

func TestCanonicalIntHandcrafted(t *testing.T) {
	for _, s := range []string{
		"0", "1", "-1", "9", "10", "-10", "42", "100000",
		"999999999999999999", "-999999999999999999",
		"123456789012345678", "-123456789012345678",
	} {
		checkCanonicalIntRoundTrip(t, []byte(s), true)
	}
	for _, s := range []string{
		"-0", "00", "01", "007", "-01", "0123456789",
		"1000000000000000000", "-1000000000000000000",
		"9223372036854775807", "-9223372036854775808",
		"99999999999999999999",
		"+5", "1e3", "1E3", "1e+3", "5e-1", "1.0", "0.5", "-0.0", "1.",
		"", "-", " 5", "5 ", "0x10", "٥", "1_000", "--1", "1-",
	} {
		checkCanonicalIntRoundTrip(t, []byte(s), false)
	}
}

func TestCanonicalIntGenerative(t *testing.T) {
	rng := rand.New(rand.NewPCG(0x7040, 0xE45))
	const maxAdmitted = int64(999999999999999999)
	for range 200000 {
		digits := 1 + rng.IntN(18)
		lo := int64(1)
		for d := 1; d < digits; d++ {
			lo *= 10
		}
		hi := lo*10 - 1
		if hi > maxAdmitted || hi < 0 {
			hi = maxAdmitted
		}
		v := lo + rng.Int64N(hi-lo+1)
		if digits == 1 {
			v = rng.Int64N(10)
		}
		if rng.IntN(2) == 0 && v != 0 {
			v = -v
		}
		spelling := strconv.AppendInt(nil, v, 10)
		checkCanonicalIntRoundTrip(t, spelling, true)
		neg := spelling[0] == '-'
		body := spelling
		if neg {
			body = spelling[1:]
		}
		withPrefix := func(p string) []byte {
			var m []byte
			if neg {
				m = append(m, '-')
			}
			m = append(m, p...)
			return append(m, body...)
		}
		checkCanonicalIntRoundTrip(t, withPrefix("0"), false)
		checkCanonicalIntRoundTrip(t, append([]byte("+"), spelling...), false)
		checkCanonicalIntRoundTrip(t, append(append([]byte{}, spelling...), ".0"...), false)
		checkCanonicalIntRoundTrip(t, append(append([]byte{}, spelling...), 'e', '1'), false)
		if len(body) == 18 {
			checkCanonicalIntRoundTrip(t, append(append([]byte{}, spelling...), '1'), false)
		}
	}
}

func TestAppendUint6AndFixedUint8(t *testing.T) {
	var buf [16]byte
	for _, v := range []uint64{0, 1, 9, 10, 99, 100, 999, 1000, 9999, 10000, 99999, 100000, 999999} {
		got := string(AppendUint6(buf[:0], v))
		want := strconv.FormatUint(v, 10)
		if got != want {
			t.Fatalf("AppendUint6(%d) = %q, want %q", v, got, want)
		}
	}
	for _, v := range []uint32{0, 1, 42, 9999, 12345, 99999999} {
		got := string(AppendFixedUint8(buf[:0], v))
		want := fmt.Sprintf("%08d", v)
		if got != want {
			t.Fatalf("AppendFixedUint8(%d) = %q, want %q", v, got, want)
		}
	}
}

func TestZigzagVarintEdges(t *testing.T) {
	values := []int64{
		0, 1, -1, 63, 64, -64, -65, 12345, -12345,
		math.MaxInt32, math.MinInt32, math.MaxInt64, math.MinInt64,
		999999999999999999, -999999999999999999,
	}
	for _, v := range values {
		payload := AppendZigzagVarint(nil, v)
		if len(payload) > 10 {
			t.Fatalf("varint of %d is %d bytes", v, len(payload))
		}
		decoded, n := DecodeZigzagVarint(payload)
		if n != len(payload) || decoded != v {
			t.Fatalf("round trip of %d: got (%d, %d), want (%d, %d)", v, decoded, n, v, len(payload))
		}
		for cut := range len(payload) - 1 {
			if payload[cut] < 0x80 {
				continue
			}
			if _, n := DecodeZigzagVarint(payload[:cut+1]); n != 0 {
				t.Fatalf("truncated varint of %d (cut %d) decoded with n=%d", v, cut, n)
			}
		}
	}
	for _, bad := range [][]byte{
		nil,
		{0x80},
		{0x80, 0x80},
		bytes.Repeat([]byte{0xff}, 11),
		append(bytes.Repeat([]byte{0x80}, 9), 0x02),
	} {
		if _, n := DecodeZigzagVarint(bad); n != 0 {
			t.Fatalf("malformed varint %x decoded with n=%d, want 0", bad, n)
		}
	}
}
