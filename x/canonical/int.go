package canonical

import "strconv"

// IntMaxDigits is the digit cap that makes the int64 fit proof
// one-directional: 999999999999999999 < 2^63-1.
const IntMaxDigits = 18

const decimalPairs = "" +
	"00010203040506070809" +
	"10111213141516171819" +
	"20212223242526272829" +
	"30313233343536373839" +
	"40414243444546474849" +
	"50515253545556575859" +
	"60616263646566676869" +
	"70717273747576777879" +
	"80818283848586878889" +
	"90919293949596979899"

// IntValue reports whether spelling matches -?(0|[1-9][0-9]{0,17}) (excluding
// -0) and, when it does, returns the int64 value whose [AppendInt] spelling
// is byte-identical to spelling. Every other spelling stays a verbatim literal
// in canonical storage.
func IntValue(spelling []byte) (int64, bool) {
	digits := spelling
	neg := false
	if len(digits) > 0 && digits[0] == '-' {
		neg = true
		digits = digits[1:]
	}
	if len(digits) == 0 || len(digits) > IntMaxDigits {
		return 0, false
	}
	if digits[0] == '0' {
		if len(digits) != 1 || neg {
			return 0, false
		}
		return 0, true
	}
	var v uint64
	for _, c := range digits {
		d := uint64(c - '0')
		if d > 9 {
			return 0, false
		}
		// No overflow possible: 18 digits max stays under 2^63.
		v = v*10 + d
	}
	if neg {
		return -int64(v), true
	}
	return int64(v), true
}

// ExactDecimalInt64Value reports whether a validated JSON number denotes an
// exact int64 value, regardless of spelling. Unlike [IntValue], it accepts
// fractions and exponents when their mathematical value is integral, so 1.0,
// 10e-1, and 1e0 all return 1.
func ExactDecimalInt64Value(spelling []byte) (int64, bool) {
	if len(spelling) == 0 {
		return 0, false
	}
	i := 0
	neg := false
	if spelling[i] == '-' {
		neg = true
		i++
		if i >= len(spelling) {
			return 0, false
		}
	}
	mantissaStart := i
	mantissaEnd := len(spelling)
	dot := -1
	totalDigits := 0
	fractionDigits := 0
	nonzero := false
	for i < len(spelling) && spelling[i] != 'e' && spelling[i] != 'E' {
		if spelling[i] == '.' {
			dot = i
		} else {
			totalDigits++
			if dot >= 0 {
				fractionDigits++
			}
			nonzero = nonzero || spelling[i] != '0'
		}
		i++
	}
	if i < len(spelling) {
		mantissaEnd = i
	}
	if !nonzero {
		return 0, true
	}

	var exponent int64
	if i < len(spelling) {
		i++
		if i >= len(spelling) {
			return 0, false
		}
		exponentNeg := false
		if spelling[i] == '+' || spelling[i] == '-' {
			exponentNeg = spelling[i] == '-'
			i++
		}
		if i >= len(spelling) {
			return 0, false
		}
		for i < len(spelling) && spelling[i] == '0' {
			i++
		}
		if len(spelling)-i > 18 {
			return 0, false
		}
		for ; i < len(spelling); i++ {
			d := spelling[i] - '0'
			if d > 9 {
				return 0, false
			}
			exponent = exponent*10 + int64(d)
		}
		if exponentNeg {
			exponent = -exponent
		}
	}
	scale := exponent - int64(fractionDigits)
	keepDigits := totalDigits
	if scale < 0 {
		drop := -scale
		if drop > int64(totalDigits) {
			return 0, false
		}
		trailing := int64(0)
		for at := mantissaEnd - 1; at >= mantissaStart; at-- {
			if spelling[at] == '.' {
				continue
			}
			if spelling[at] != '0' {
				break
			}
			trailing++
		}
		if trailing < drop {
			return 0, false
		}
		keepDigits -= int(drop)
		scale = 0
	}
	if scale > 19 {
		return 0, false
	}

	limit := uint64(^uint64(0) >> 1)
	if neg {
		limit++
	}
	var magnitude uint64
	seen := 0
	for at := mantissaStart; at < mantissaEnd && seen < keepDigits; at++ {
		if spelling[at] == '.' {
			continue
		}
		digit := uint64(spelling[at] - '0')
		if magnitude > (limit-digit)/10 {
			return 0, false
		}
		magnitude = magnitude*10 + digit
		seen++
	}
	for ; scale > 0; scale-- {
		if magnitude > limit/10 {
			return 0, false
		}
		magnitude *= 10
	}
	if neg {
		if magnitude == uint64(1)<<63 {
			return -1 << 63, true
		}
		return -int64(magnitude), true
	}
	return int64(magnitude), true
}

// AppendInt appends the minimal base-10 spelling of v. For any (v, true)
// returned by [IntValue], the output is byte-identical to the admitted
// spelling.
func AppendInt(dst []byte, v int64) []byte {
	if v >= 0 && v < 1_000_000 {
		return AppendUint6(dst, uint64(v))
	}
	if v < 0 && v > -1_000_000 {
		dst = append(dst, '-')
		return AppendUint6(dst, uint64(-v))
	}
	return strconv.AppendInt(dst, v, 10)
}

// AppendUint6 appends the minimal base-10 spelling of a sub-1,000,000 value
// using a fixed digit-pair table. Callers must ensure v < 1_000_000.
func AppendUint6(dst []byte, v uint64) []byte {
	pair := func(value uint64) (byte, byte) {
		at := value * 2
		return decimalPairs[at], decimalPairs[at+1]
	}
	switch {
	case v < 10:
		return append(dst, byte(v)+'0')
	case v < 100:
		a, b := pair(v)
		return append(dst, a, b)
	case v < 1_000:
		rest := v % 100
		a, b := pair(rest)
		return append(dst, byte(v/100)+'0', a, b)
	case v < 10_000:
		leading, rest := v/100, v%100
		a, b := pair(leading)
		c, d := pair(rest)
		return append(dst, a, b, c, d)
	case v < 100_000:
		leading, rest := v/10_000, v%10_000
		middle, trailing := rest/100, rest%100
		a, b := pair(middle)
		c, d := pair(trailing)
		return append(dst, byte(leading)+'0', a, b, c, d)
	default:
		leading, rest := v/10_000, v%10_000
		middle, trailing := rest/100, rest%100
		a, b := pair(leading)
		c, d := pair(middle)
		e, f := pair(trailing)
		return append(dst, a, b, c, d, e, f)
	}
}

// AppendFixedUint8 appends a zero-padded 8-digit decimal spelling for a
// sub-100,000,000 value. Callers must ensure v < 100_000_000.
func AppendFixedUint8(dst []byte, v uint32) []byte {
	pair := func(value uint32) (byte, byte) {
		at := value * 2
		return decimalPairs[at], decimalPairs[at+1]
	}
	hi := v / 10_000
	lo := v - hi*10_000
	a := hi / 100
	b := hi - a*100
	c := lo / 100
	d := lo - c*100
	a0, a1 := pair(a)
	b0, b1 := pair(b)
	c0, c1 := pair(c)
	d0, d1 := pair(d)
	return append(dst, a0, a1, b0, b1, c0, c1, d0, d1)
}

// AppendZigzagVarint appends v encoded with zigzag mapping followed by a
// little-endian base-128 varint (at most 10 bytes).
func AppendZigzagVarint(dst []byte, v int64) []byte {
	u := uint64(v)<<1 ^ uint64(v>>63)
	for u >= 0x80 {
		dst = append(dst, byte(u)|0x80)
		u >>= 7
	}
	return append(dst, byte(u))
}

// DecodeZigzagVarint decodes one zigzag varint from the front of b, returning
// the value and the number of bytes consumed. Truncated, oversized (more than
// 10 bytes), or overflowing tenth-byte inputs return (0, 0).
func DecodeZigzagVarint(b []byte) (v int64, n int) {
	if len(b) == 0 {
		return 0, 0
	}
	c0 := b[0]
	if c0 < 0x80 {
		u := uint64(c0)
		return int64(u>>1) ^ -int64(u&1), 1
	}
	if len(b) < 2 {
		return 0, 0
	}
	c1 := b[1]
	if c1 < 0x80 {
		u := uint64(c0&0x7f) | uint64(c1)<<7
		return int64(u>>1) ^ -int64(u&1), 2
	}
	if len(b) < 3 {
		return 0, 0
	}
	c2 := b[2]
	if c2 < 0x80 {
		u := uint64(c0&0x7f) | uint64(c1&0x7f)<<7 | uint64(c2)<<14
		return int64(u>>1) ^ -int64(u&1), 3
	}
	u := uint64(c0&0x7f) | uint64(c1&0x7f)<<7 | uint64(c2&0x7f)<<14
	shift := uint(21)
	for i := 3; i < len(b); i++ {
		c := b[i]
		if shift == 63 && c > 1 {
			return 0, 0
		}
		u |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return int64(u>>1) ^ -int64(u&1), i + 1
		}
		shift += 7
		if shift > 63 {
			return 0, 0
		}
	}
	return 0, 0
}
