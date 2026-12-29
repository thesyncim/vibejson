package canonical

import (
	"bytes"
	"testing"

	"github.com/thesyncim/vibejson"
	"github.com/thesyncim/vibejson/document"
)

func BenchmarkAppendIndexedCompetitive(b *testing.B) {
	src := []byte(competitiveShapeJSON)
	index := buildTestIndex(b, src)
	ws := &Workspace{}
	dst := make([]byte, 0, 2*len(src))
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		var err error
		dst, err = AppendIndexed(dst[:0], index, ws)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAppendIndexedAlreadyCanonical(b *testing.B) {
	ws := &Workspace{}
	canon, err := vibejson.AppendCanonicalize(nil, []byte(competitiveShapeJSON))
	if err != nil {
		b.Fatal(err)
	}
	index := buildTestIndex(b, canon)
	dst := make([]byte, 0, 2*len(canon))
	b.SetBytes(int64(len(canon)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		dst, err = AppendIndexed(dst[:0], index, ws)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkIndexIsCanonical(b *testing.B) {
	canon, err := vibejson.AppendCanonicalize(nil, []byte(competitiveShapeJSON))
	if err != nil {
		b.Fatal(err)
	}
	index := buildTestIndex(b, canon)
	ws := &Workspace{}
	b.Run("public", func(b *testing.B) {
		b.SetBytes(int64(len(canon)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			if !IndexIsCanonical(index, ws) {
				b.Fatal("canonical input rejected")
			}
		}
	})
	b.Run("validated_tape", func(b *testing.B) {
		b.SetBytes(int64(len(canon)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			if !IndexIsCanonicalValidatedTape(index, ws) {
				b.Fatal("canonical input rejected")
			}
		}
	})
	nonCanon := buildTestIndex(b, []byte(competitiveShapeJSON))
	b.Run("non_canonical", func(b *testing.B) {
		b.SetBytes(int64(len(competitiveShapeJSON)))
		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			if IndexIsCanonical(nonCanon, ws) {
				b.Fatal("non-canonical input accepted")
			}
		}
	})
}

func BenchmarkFastVsSlowASCII(b *testing.B) {
	sample := []byte(`{"id":42,"name":"user-42","country":"PT","score":99,"active":true,"profile":{"tier":"pro","region":"eu","joined":"2024-01-02"},"tags":["a","b"],"note":"hello world"}`)
	var indexBuf [512]vibejson.IndexEntry
	var spans [512]TokenSpan
	var dst [2048]byte
	ws := NewWorkspace(512, 2048)

	b.Run("slow_build_and_render", func(b *testing.B) {
		b.SetBytes(int64(len(sample)))
		b.ReportAllocs()
		for b.Loop() {
			index, err := vibejson.BuildIndexOptions(sample, indexBuf[:], document.IndexOptions{})
			if err != nil {
				b.Fatal(err)
			}
			if _, ok := SpanIndexOf(index, &ws, spans[:0]); !ok {
				if _, _, err := AppendIndexedSpans(dst[:0], index, &ws, spans[:0]); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("fast_ascii_spans", func(b *testing.B) {
		b.SetBytes(int64(len(sample)))
		b.ReportAllocs()
		for b.Loop() {
			if _, _, ok := AppendFastASCIISpans(dst[:0], sample, spans[:0], 0); !ok {
				b.Fatal("rejected")
			}
		}
	})
	b.Run("fast_ascii", func(b *testing.B) {
		b.SetBytes(int64(len(sample)))
		b.ReportAllocs()
		for b.Loop() {
			if _, _, ok := AppendFastASCII(dst[:0], sample, 8); !ok {
				b.Fatal("rejected")
			}
		}
	})
}

func BenchmarkPrimitives(b *testing.B) {
	ascii := bytes.Repeat([]byte("vibejson-canonical-json-value-"), 5)
	quoted := append(append([]byte{'"'}, ascii...), '"')
	hexIn := []byte("202a")
	z1 := AppendZigzagVarint(nil, 42)
	z3 := AppendZigzagVarint(nil, 54321)
	num := []byte("12345678901234567")

	b.Run("raw_canonical_ascii", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = rawQuotedStringIsCanonical(quoted)
		}
	})
	b.Run("hex4_lower", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = hex4Lower(hexIn)
		}
	})
	b.Run("decode_zigzag_1b", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = DecodeZigzagVarint(z1)
		}
	})
	b.Run("decode_zigzag_3b", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = DecodeZigzagVarint(z3)
		}
	})
	b.Run("int_value", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = IntValue(num)
		}
	})
}
