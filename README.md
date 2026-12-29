# vibejson

[![CI](https://github.com/thesyncim/vibejson/actions/workflows/ci.yml/badge.svg)](https://github.com/thesyncim/vibejson/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/thesyncim/vibejson.svg)](https://pkg.go.dev/github.com/thesyncim/vibejson)

`vibejson` is a strict, allocation-conscious JSON library for Go applications
that need more control than a single `Marshal` or `Unmarshal` call provides. It
combines compiled typed codecs, streaming, JSON Pointer selection, caller-backed
structural indexes, and an owning ordered document model in one module.

The root module:

- has no dependencies outside the Go standard library;
- provides a portable implementation on supported Go releases;
- can enable Go-native SIMD with Go 1.27 and `GOEXPERIMENT=simd`; and
- makes ownership and borrowing rules explicit on every zero-copy surface.

The project is pre-v1. Public APIs may change, and the low-level `x/` packages
carry no compatibility promise. The repository also does not yet have a
project-wide license; see [Project status](#project-status) before redistributing
the code.

## Requirements

Go 1.27.0 is the minimum supported release. Use the latest Go 1.27 patch release:

```sh
go get github.com/thesyncim/vibejson@v0.1.0
```

Repository builds, tests, and focused benchmarks default to SIMD:

```sh
make build
make test
make bench
```

Use `GOEXPERIMENT=nosimd` with these targets for an explicit portable run.
When embedding the module or invoking Go directly, enable the experiment with
the released Go 1.27 toolchain:

```sh
GOEXPERIMENT=simd go test ./...
GOEXPERIMENT=simd go build ./...
```

The experiment must be enabled when building your application; dependencies
cannot set it through `go.mod`. Builds without it use the portable kernels.
Go 1.28 and later use portable kernels until their experimental API and code
are validated. CI also retains the compiler pinned by
[`scripts/bootstrap-gotip.sh`](scripts/bootstrap-gotip.sh) as a regression lane.

In the Go 1.27 SIMD lane, amd64 binaries select AVX2 string and structural
scanning at runtime, falling back to scalar code on older CPUs. `GOAMD64=v3`
builds call the structural AVX2 backend directly. Fixed-width integer arrays
also use batched SIMD conversion on ARM64 and AVX2-capable amd64 systems.

If you used the former module name or the database packages that previously
lived in this repository, follow [MIGRATION.md](MIGRATION.md).

## Quick start

`Marshal` and `Unmarshal` compile and cache a plan for each Go type:

```go
package main

import (
	"fmt"

	"github.com/thesyncim/vibejson"
)

type Event struct {
	ID      int      `json:"id"`
	Name    string   `json:"name"`
	Labels  []string `json:"labels,omitempty"`
	Enabled bool     `json:"enabled"`
}

func main() {
	var event Event
	if err := vibejson.Unmarshal(
		[]byte(`{"id":7,"name":"launch","enabled":true}`),
		&event,
	); err != nil {
		panic(err)
	}

	data, err := vibejson.Marshal(&event)
	if err != nil {
		panic(err)
	}
	fmt.Println(string(data))
}
```

For a repeated hot path, compile once and reuse both the codec and caller-owned
storage:

```go
decoder, err := vibejson.CompileDecoder[Event](vibejson.DecoderOptions{
	Replace: true,
})
if err != nil {
	return err
}
encoder, err := vibejson.CompileEncoder[Event](vibejson.EncoderOptions{})
if err != nil {
	return err
}

if err := decoder.Decode(src, &event); err != nil {
	return err
}
buf, err = encoder.AppendJSON(buf[:0], &event)
```

Compiled encoders and decoders are immutable and safe for concurrent use. Each
decode still needs a separately synchronized destination, and each encode needs
its own writable output slice.

## Choose an API

| Task | API | Result lifetime |
| --- | --- | --- |
| Occasional typed encode/decode | `Marshal`, `Unmarshal` | Owned |
| Repeated typed encode/decode | `CompileEncoder`, `CompileDecoder` | Configurable |
| Validate one complete value | `Valid`, `Validate` | No retained result |
| Compact, indent, or canonicalize | `AppendCompact`, `AppendIndent`, `AppendCanonicalize` | Caller-owned output |
| Process NDJSON or concatenated values | `Reader`, `DecodeNext`, `Writer`, `EncodeTo` | Reader values are borrowed |
| Select one RFC 6901 path | `GetRaw`, `CompilePointer` | Borrowed `RawValue` |
| Navigate one document repeatedly | `BuildIndex`, `Index`, `Node` | Borrows source and index storage |
| Keep an ordered dynamic document | `Parse`, `Value` | Owned by default |
| Scan arrays or objects once | `EachArray`, `EachObject` | Callback values are borrowed |
| Evaluate JSON containment | `RawContains`, `Node.Contains` | No retained result |

### Typed codec options

Default typed decoding follows `encoding/json` merge behavior: existing maps,
pointers, and struct state may be reused, and fields absent from the document
remain unchanged. `DecoderOptions.Replace` instead makes a reused destination
behave like a fresh zero value while retaining unique reusable storage where it
is safe to do so.

Other decoder options control:

- maximum nesting depth;
- owned versus zero-copy strings;
- unknown-field rejection;
- case-sensitive field matching;
- `json.Number` for dynamically typed numbers; and
- the opt-in `json:",inline"` catch-all extension.

Encoder options control HTML escaping and the matching `json:",inline"`
extension. Custom `json.Marshaler`, `json.Unmarshaler`,
`encoding.TextMarshaler`, and `encoding.TextUnmarshaler` methods are honored.
The native `MarshalerSimd` and `UnmarshalerSimd` hooks are advanced, pre-v1
interfaces; ordinary applications should start with the standard interfaces.

Native decode hooks use generic `DecodeCursor.Int`, `Uint`, `Float`, `Bool`,
`String`, and `NumberText` methods. Pass a pointer to the destination, including
named IDs or enums; its type determines the width and overflow checks. See the
[generic cursor migration](MIGRATION.md#generic-native-cursor-readers).

### Code generation (`cmd/vibejson-gen`)

For zero-`unsafe`, zero-reflection codecs on arbitrary application structs
(including nested structs, slices, fixed arrays, pointers, and `map[string]T`),
generate `MarshalerSimd` and `UnmarshalerSimd` methods with `cmd/vibejson-gen`:

```go
//go:generate go run github.com/thesyncim/vibejson/cmd/vibejson-gen -type=Order,Address
```

Generated codecs compile down to ordinary Go field assignments and direct
`TrustedAppender` / `DecodeCursor` calls, honoring `json` tags, `omitempty`,
HTML escaping, `ZeroCopy`, `CaseSensitive`, and `DisallowUnknownFields`.

## Streaming

`Reader` accepts whitespace-delimited, NDJSON, and directly concatenated
top-level JSON values. `DecodeNext` frames and decodes each value through a
compiled decoder:

```go
reader, err := vibejson.NewReaderWithOptions(input, vibejson.ReaderOptions{
	MaxValueBytes: 1 << 20,
})
if err != nil {
	return err
}

var event Event
for vibejson.DecodeNext(reader, decoder, &event) {
	handle(event)
}
if err := reader.Err(); err != nil {
	return err
}
```

A zero `MaxValueBytes` is unbounded. Set a positive limit for network or other
untrusted input. `Reader.Bytes`, `Reader.Cursor`, and zero-copy decoded values
may alias the rolling reader buffer and become invalid on the next advance.

`Writer` emits complete values from a compiled encoder through `EncodeTo`, or
builds values through state-checked token methods. Call `Writer.Newline`
between top-level values when producing NDJSON. Call `Reader.Reset(io.Reader)`
and `Writer.Reset(io.Writer)` to reuse streaming buffers across requests without
reallocating.

## Selection and document navigation

Use `GetRaw` for one RFC 6901 lookup:

```go
raw, ok, err := vibejson.GetRaw(src, "/profile/name")
if err != nil {
	return err
}
if !ok {
	return errors.New("profile name is missing")
}
name, ok, err := raw.Text()
if err != nil {
	return err
}
if !ok {
	return errors.New("profile name is not a JSON string")
}
use(name)
```

`RawValue` aliases `src`. Copy `raw.Bytes()` or call `raw.AppendJSON` when the
result must outlive the input.

For repeated or out-of-order navigation, validate once and build an index in
caller-provided storage:

```go
entries, err := vibejson.RequiredIndexEntries(src)
if err != nil {
	return err
}
storage := make([]vibejson.IndexEntry, 0, entries)
index, err := vibejson.BuildIndex(src, storage)
if err != nil {
	return err
}

profile, ok := index.Root().Get("profile")
```

`RequiredIndexEntries` performs its own complete validation pass. In a loop,
retaining storage and growing it only after `document.ErrIndexFull` avoids that
extra pass. The returned `Index` borrows both the JSON source and the index
entry slice.

Use `Parse` when the document and its ordered object members must own their
storage. `ParseOptions` with `Options.ZeroCopy` can opt back into borrowing the
source.

## Validation and transforms

`Valid` reports whether a byte slice contains exactly one strict JSON value.
`Validate` returns a `SyntaxError` with the failing byte offset.

The transform families validate while writing:

- `Compact` and `AppendCompact` remove insignificant whitespace;
- `Indent` and `AppendIndent` format with a caller-selected prefix and indent;
  and
- `Canonicalize` and `AppendCanonicalize` sort object members recursively by
  decoded UTF-8 key while preserving number spellings, array order, duplicate
  key order, and normalized string content.

The canonical form is deterministic but is not RFC 8785.

The `Append` forms reuse caller-owned capacity. On error, consult the function's
Go documentation for its output-prefix contract.

## Ownership and allocation

| Surface | Ownership rule |
| --- | --- |
| `Marshal`, `Compact`, `Indent`, `Canonicalize` | Return newly owned bytes |
| Default typed decoding | Returned strings and dynamic values do not alias input |
| `DecoderOptions.ZeroCopy` | Eligible strings and number spellings may borrow input |
| `RawValue`, `EachArray`, `EachObject` | Borrow the original JSON bytes |
| `BuildIndex` | Borrows both `src` and caller-provided entries |
| `Parse` | Owns source and index storage |
| `ParseOptions` with `ZeroCopy` | Borrows source; still owns its index |
| `Reader.Bytes`, `Reader.Cursor`, zero-copy `DecodeNext` | Borrow the rolling reader buffer |
| `Encoder.AppendJSON` and transform `Append` forms | Return caller-owned output, possibly reusing capacity |

Caller-buffered operations can avoid heap allocation after plans and buffers are
warm. Compilation, dynamic interface types, custom methods, buffer growth, and
new high-water marks have separate allocation behavior. Treat allocation as a
per-operation contract and verify the exact path you depend on.

## Packages

| Package | Purpose | Stability |
| --- | --- | --- |
| `github.com/thesyncim/vibejson` | High-level codecs, streams, selection, indexes, and values | Pre-v1 |
| `github.com/thesyncim/vibejson/document` | Shared document kinds, options, and errors | Pre-v1 |
| `github.com/thesyncim/vibejson/simd` | Numeric/time helpers and backend reporting | Pre-v1 |
| `github.com/thesyncim/vibejson/x/scanner` | Low-level JSON byte scanning | Unstable |
| `github.com/thesyncim/vibejson/x/kernels` | Structural and grammar kernels | Unstable |
| `github.com/thesyncim/vibejson/x/byteview` | Unsafe read-only byte/string views | Unstable |
| `github.com/thesyncim/vibejson/x/floatconv` | Decimal-to-binary conversion kernel | Unstable |
| `github.com/thesyncim/vibejson/x/jsoncmp` | Allocation-free JSON number/string comparison and escape streaming | Unstable |
| `github.com/thesyncim/vibejson/x/jsonfields` | `encoding/json`-compatible field resolution | Unstable |
| `github.com/thesyncim/vibejson/x/keyhash` | Object-key hashing and tape key-hash enrichment | Unstable |
| `github.com/thesyncim/vibejson/x/canonical` | Zero-alloc canonical JSON render/check, span certificates, fast ASCII SWAR path, and canonical int/varint helpers | Unstable |

The `x/` packages are exported so sibling engines such as
[vibedb](https://github.com/thesyncim/vibedb) can share the same low-level
contracts. They are not a second recommended application API.

### Canonical JSON helpers (`x/canonical`)

`x/canonical` provides the storage-boundary canonicalization primitives extracted
from `vibedb`:

- `AppendIndexed` / `AppendIndexedSpans` / `SpanIndexOf` render or certify a
  validated `vibejson.Index` using a caller-owned `Workspace` and `TokenSpan`
  slice with zero steady-state allocations;
- `IndexIsCanonical` / `IndexIsCanonicalValidatedTape` verify canonicality in a
  single positional pass over the tape;
- `AppendFastASCIISpans` / `AppendFastASCII` validate and canonicalize compact
  printable-ASCII JSON objects in a single zero-allocation SWAR pass (with
  `ScanPlainASCIIString` and `ScanASCIINumber` helpers); and
- `IntValue`, `ExactDecimalInt64Value`, `AppendInt`, `AppendUint6`,
  `AppendFixedUint8`, `AppendZigzagVarint`, and `DecodeZigzagVarint` handle
  minimal decimal integers and fail-closed zigzag-varint payloads.

Measured locally with `GOEXPERIMENT=simd go test -run '^$' -bench . -benchmem -benchtime=500ms -count=1 -cpu=1 ./x/canonical`
on `darwin/arm64` (Apple M4 Max):

| Benchmark | ns/op | MB/s | allocs/op |
| --- | ---: | ---: | ---: |
| `BenchmarkAppendIndexedCompetitive` | 5486 | 42.11 | 0 |
| `BenchmarkAppendIndexedAlreadyCanonical` | 3524 | 65.56 | 0 |
| `BenchmarkIndexIsCanonical/public` | 5198 | 44.44 | 0 |
| `BenchmarkIndexIsCanonical/validated_tape` | 2108 | 109.58 | 0 |
| `BenchmarkIndexIsCanonical/non_canonical` | 545.8 | 423.21 | 0 |
| `BenchmarkFastVsSlowASCII/slow_build_and_render` | 5539 | 29.79 | 0 |
| `BenchmarkFastVsSlowASCII/fast_ascii_spans` | 3099 | 53.25 | 0 |
| `BenchmarkFastVsSlowASCII/fast_ascii` | 3800 | 43.42 | 0 |
| `BenchmarkPrimitives/raw_canonical_ascii` | 298.1 | — | 0 |
| `BenchmarkPrimitives/hex4_lower` | 26.22 | — | 0 |
| `BenchmarkPrimitives/decode_zigzag_1b` | 17.77 | — | 0 |
| `BenchmarkPrimitives/decode_zigzag_3b` | 23.17 | — | 0 |
| `BenchmarkPrimitives/int_value` | 104.5 | — | 0 |

(Single-run local measurements captured under shared-host load; treat alloc counts
and relative fast-vs-slow ratios as the stable signal.)

## Performance and SIMD

`simd.Current()` reports structural, string-scanning, and numeric-format backends
and their vector widths. SIMD builds use NEON on arm64 and CPU-guarded AVX2
scanning and 32-byte structural vectors on amd64, including `GOAMD64=v1` builds.
AVX-512-capable CPUs retain the measured AVX2 routes.

Portable Go is the behavioral reference. The optional SIMD lane accelerates
selected scanning, structural, and homogeneous numeric-array paths; codec
semantics, ownership, errors, and output bytes remain identical.

Use `GOEXPERIMENT=simd go test ./...` to exercise the accelerated lane and
`GOEXPERIMENT=nosimd go test ./...` for the portable reference. The benchmark
publisher compares complete public operations with matching ownership and
allocation contracts; it records generated results locally rather than treating
one machine's measurements as a project-wide claim. See
[Benchmarking](docs/benchmarking.md) for the coverage matrix and regression
gate workflow.

## Documentation

- [Package documentation](https://pkg.go.dev/github.com/thesyncim/vibejson)
- [Architecture](docs/architecture.md)
- [Benchmarking](docs/benchmarking.md)
- [Migration guide](MIGRATION.md)
- [Security policy](SECURITY.md)
- [Source provenance](docs/provenance.md)
- [Generated unsafe-code inventory](UNSAFE.md)

## Project status

The exported Go documentation and tests define current behavior. The root and
`document`/`simd` APIs remain pre-v1; the `x/` packages are explicitly unstable.

There is no root project `LICENSE` yet. `LICENSE-GO` and `LICENSE-SIMDJSON`
apply only to the identified upstream-derived material recorded in
[docs/provenance.md](docs/provenance.md); they do not license the repository as
a whole. Security issues should be reported through the private process in
[SECURITY.md](SECURITY.md).
