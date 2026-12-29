package canonical

import (
	"bytes"
	"testing"

	"github.com/thesyncim/vibejson"
	"github.com/thesyncim/vibejson/document"
)

func FuzzAppendFastASCIISpans(f *testing.F) {
	for _, s := range []string{
		`{}`,
		`{"id":42,"name":"user-42","country":"PT","score":99,"active":true,"profile":{"tier":"pro","region":"eu","joined":"2024-01-02"},"tags":["a","b"],"note":"hello world"}`,
		`{"z":1,"a":[true,false,null,-0,1.25e-2,{}]}`,
		`{"a":"\\","b":"\/","c":"\u0001"}`,
		"{\"a\":\"\u2028\"}",
		`{"a":01}`,
		`{"a":1,"a":2}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1024 {
			return
		}
		checkFastCanonicalMatchesSlow(t, data)
	})
}

func FuzzAppendFastASCII(f *testing.F) {
	for _, s := range []string{
		`{}`,
		`{"b":1,"a":2,"b":3}`,
		`{"z":1,"a":[true,false,null,-0,1.25e-2,{}]}`,
		`{"a":"esc\n"}`,
		`{"a":01}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1024 {
			return
		}
		var dst [2048]byte
		out, isCanon, ok := AppendFastASCII(dst[:0], data, 8)
		if !ok {
			return
		}
		want, err := vibejson.AppendCanonicalize(nil, data)
		if err != nil {
			t.Fatalf("AppendFastASCII accepted invalid JSON %q: %v", data, err)
		}
		if !bytes.Equal(out, want) {
			t.Fatalf("AppendFastASCII(%q) = %q, want %q", data, out, want)
		}
		if isCanon && !bytes.Equal(data, want) {
			t.Fatalf("AppendFastASCII(%q) claimed isCanon=true but want=%q", data, want)
		}
	})
}

func FuzzCanonicalIndexed(f *testing.F) {
	for _, s := range []string{
		`{}`,
		`{"b":1,"a":2}`,
		`{"\u0063":1,"b":2}`,
		"{\"a\":\"x\u2028y\",\"\u2029\":[\"\\/\"]}",
		`{"a":1,"a":2,"b":[true,false,null,0,-0,1e9]}`,
	} {
		f.Add([]byte(s))
	}
	ws := &Workspace{}
	var entries [512]vibejson.IndexEntry
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1024 {
			return
		}
		index, err := vibejson.BuildIndexOptions(data, entries[:], document.IndexOptions{})
		if err != nil {
			return
		}
		want, err := vibejson.AppendCanonicalize(nil, data)
		if err != nil {
			t.Fatalf("AppendCanonicalize failed after BuildIndex succeeded on %q: %v", data, err)
		}
		got, err := AppendIndexed(nil, index, ws)
		if err != nil {
			t.Fatalf("AppendIndexed(%q): %v", data, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("AppendIndexed(%q) = %q, want %q", data, got, want)
		}
		if IndexIsCanonical(index, ws) != bytes.Equal(data, want) {
			t.Fatalf("IndexIsCanonical(%q) disagreed with canonical equality", data)
		}
		if IndexIsCanonicalValidatedTape(index, ws) != bytes.Equal(data, want) {
			t.Fatalf("IndexIsCanonicalValidatedTape(%q) disagreed with canonical equality", data)
		}
	})
}

func FuzzCanonicalIntAndZigzag(f *testing.F) {
	f.Add([]byte("0"), int64(0))
	f.Add([]byte("-42"), int64(-42))
	f.Add([]byte("999999999999999999"), int64(999999999999999999))
	f.Add([]byte("-0"), int64(-1))
	f.Fuzz(func(t *testing.T, spelling []byte, v int64) {
		if iv, ok := IntValue(spelling); ok {
			if regen := AppendInt(nil, iv); !bytes.Equal(regen, spelling) {
				t.Fatalf("IntValue(%q) -> %d -> %q", spelling, iv, regen)
			}
		}
		enc := AppendZigzagVarint(nil, v)
		got, n := DecodeZigzagVarint(enc)
		if n != len(enc) || got != v {
			t.Fatalf("zigzag(%d) -> %x -> (%d, %d)", v, enc, got, n)
		}
	})
}
