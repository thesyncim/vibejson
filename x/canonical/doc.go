// Package canonical provides zero-allocation canonical JSON rendering,
// canonicality checking, scalar-hole span certification, single-pass ASCII
// fast paths, and canonical integer / zigzag-varint helpers over validated
// vibejson structural indexes.
//
// The canonical form matches [vibejson.AppendCanonicalize]: object members are
// stably sorted by the UTF-8 bytes of their decoded key, duplicate members
// retain their original relative order, arrays stay in order, insignificant
// whitespace is stripped, string escapes are normalized to the single spelling
// [vibejson.AppendStringBytes] emits (including escaping U+2028/U+2029 and
// leaving solidus raw), and number spellings are preserved verbatim.
//
// This is a deterministic vibejson storage form, not RFC 8785 (JCS).
//
// Callers must pass already-validated inputs where documented (for example
// tapes returned by [vibejson.BuildIndex] or [vibejson.BuildIndexOptions]),
// and writable destination capacities must not overlap source slices.
//
// This package is exported for sibling engines such as vibedb and is explicitly
// unstable. Applications should prefer [vibejson.Canonicalize] and
// [vibejson.AppendCanonicalize] in the root vibejson package.
package canonical
