// Package keyenc encodes the parts of the keys of the Table / State layer.
//
// Each encoding keeps the order of the values. For two values a and b of one
// kind, bytes.Compare of their encodings has the sign of the comparison of a
// and b. No encoding of a value begins the encoding of another value of the
// same kind. So the keys that begin with a tag and with the encodings of
// some parts are one range, and that range holds only the keys with those
// values in those parts.
//
// Each Decode function takes bytes that begin with the encoding of one part.
// It returns the value, and the bytes after the encoding. It refuses the
// bytes that the Append function of the kind does not write, so that the
// encoding of the value it returns is the bytes it read.
package keyenc

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/bits"
	"strings"
)

// maxOneByte is the highest unsigned integer that AppendUint writes as one
// byte. A first byte above it gives the number of bytes that follow: 1 for
// maxOneByte+1, up to 8 for ff.
const maxOneByte = 0xf7

// AppendUint appends the encoding of the unsigned integer v, such as an
// object ID, to dst. A value up to f7 is one byte. A larger value is a byte
// that gives the number n of its bytes, and then the n bytes in big-endian
// order. A larger value has a larger first byte, so the encoding keeps the
// order, and the first byte gives the length, so no encoding begins another.
func AppendUint(dst []byte, v uint64) []byte {
	if v <= maxOneByte {
		return append(dst, byte(v))
	}
	n := uintBytes(v)
	dst = append(dst, byte(maxOneByte+n))
	for i := n - 1; i >= 0; i-- {
		dst = append(dst, byte(v>>(8*i)))
	}
	return dst
}

// uintBytes returns the number of bytes that hold v in big-endian order,
// without the zero bytes at the start.
func uintBytes(v uint64) int { return (bits.Len64(v) + 7) / 8 }

// DecodeUint decodes an unsigned integer that AppendUint wrote at the start
// of src.
func DecodeUint(src []byte) (v uint64, rest []byte, err error) {
	if len(src) == 0 {
		return 0, nil, fmt.Errorf("decode an unsigned integer: the key ends before the integer")
	}
	first := src[0]
	if first <= maxOneByte {
		return uint64(first), src[1:], nil
	}
	n := int(first - maxOneByte)
	if len(src)-1 < n {
		return 0, nil, fmt.Errorf("decode an unsigned integer: the integer has %d bytes after its first byte, and its first byte gives %d", len(src)-1, n)
	}
	for _, b := range src[1 : 1+n] {
		v = v<<8 | uint64(b)
	}
	if v <= maxOneByte || uintBytes(v) != n {
		return 0, nil, fmt.Errorf("decode an unsigned integer: the integer has %d bytes, which is more than its value needs", n)
	}
	return v, src[1+n:], nil
}

// AppendInt64 appends the encoding of v to dst: 8 bytes in big-endian
// order, with the sign bit inverted, so that a negative value is before a
// positive one.
func AppendInt64(dst []byte, v int64) []byte {
	return binary.BigEndian.AppendUint64(dst, uint64(v)^(1<<63))
}

// DecodeInt64 decodes an integer that AppendInt64 wrote at the start of src.
func DecodeInt64(src []byte) (v int64, rest []byte, err error) {
	if len(src) < 8 {
		return 0, nil, fmt.Errorf("decode an INT64 value: the key has %d bytes for the value, want 8", len(src))
	}
	return int64(binary.BigEndian.Uint64(src) ^ (1 << 63)), src[8:], nil
}

// AppendBool appends the encoding of v to dst: the byte 00 for false, and 01
// for true.
func AppendBool(dst []byte, v bool) []byte {
	if v {
		return append(dst, 1)
	}
	return append(dst, 0)
}

// DecodeBool decodes a truth value that AppendBool wrote at the start of
// src.
func DecodeBool(src []byte) (v bool, rest []byte, err error) {
	if len(src) == 0 {
		return false, nil, fmt.Errorf("decode a BOOL value: the key ends before the value")
	}
	switch src[0] {
	case 0:
		return false, src[1:], nil
	case 1:
		return true, src[1:], nil
	}
	return false, nil, fmt.Errorf("decode a BOOL value: the byte of the value is neither 00 nor 01")
}

// The bytes of the encoding of a string. In the encoding, the byte 00 is
// followed by escapedZero when the string has a 00 there, and by stringEnd at
// the end of the string.
const (
	escapedZero = 0xff
	stringEnd   = 0x01
)

// AppendString appends the encoding of the bytes of s to dst: each byte of s
// as it is, with each 00 written as 00 ff, and then 00 01. The byte after a
// 00 is 01 only at the end, and 01 is before ff, so a string is before every
// longer string that begins with it. s can be any bytes, such as a STRING
// value or a name.
func AppendString(dst []byte, s string) []byte {
	for {
		i := strings.IndexByte(s, 0)
		if i < 0 {
			break
		}
		dst = append(append(dst, s[:i]...), 0, escapedZero)
		s = s[i+1:]
	}
	return append(append(dst, s...), 0, stringEnd)
}

// DecodeString decodes a string that AppendString wrote at the start of src.
func DecodeString(src []byte) (s string, rest []byte, err error) {
	var buf []byte
	escaped := false
	for pos := 0; ; {
		i := bytes.IndexByte(src[pos:], 0)
		if i < 0 || pos+i+1 == len(src) {
			return "", nil, fmt.Errorf("decode a string: the key ends before the end of the string")
		}
		zero := pos + i
		switch src[zero+1] {
		case stringEnd:
			if !escaped {
				return string(src[:zero]), src[zero+2:], nil
			}
			return string(append(buf, src[pos:zero]...)), src[zero+2:], nil
		case escapedZero:
			buf = append(append(buf, src[pos:zero]...), 0)
			escaped = true
			pos = zero + 2
		default:
			return "", nil, fmt.Errorf("decode a string: the byte 00 at the position %d of the encoding is followed by a byte other than 01 and ff", zero)
		}
	}
}

// TenantEnd is the byte that ends the encoding of a tenant ID. A tenant ID
// cannot have it.
const TenantEnd = 0x00

// AppendTenantID appends the encoding of the tenant ID id to dst: the bytes
// of id, and then TenantEnd. TenantEnd is before every byte of a tenant ID,
// so a tenant ID is before every longer tenant ID that begins with it, and
// the range of a tenant ID holds no key of a longer one. An empty id gives
// TenantEnd alone. AppendTenantID fails when id has the byte TenantEnd.
func AppendTenantID(dst []byte, id string) ([]byte, error) {
	if i := strings.IndexByte(id, TenantEnd); i >= 0 {
		return nil, fmt.Errorf("encode a tenant ID: the tenant ID has the byte 00 at the position %d, and the byte 00 ends a tenant ID in a key", i)
	}
	return append(append(dst, id...), TenantEnd), nil
}

// DecodeTenantID decodes a tenant ID that AppendTenantID wrote at the start
// of src.
func DecodeTenantID(src []byte) (id string, rest []byte, err error) {
	i := bytes.IndexByte(src, TenantEnd)
	if i < 0 {
		return "", nil, fmt.Errorf("decode a tenant ID: the key ends before the end of the tenant ID")
	}
	return string(src[:i]), src[i+1:], nil
}

// PrefixEnd returns the first key after every key that begins with prefix:
// the upper bound of a scan or of a deletion of those keys. It returns nil
// when every byte of prefix is ff, because no key is after those keys then.
func PrefixEnd(prefix []byte) []byte {
	for i := len(prefix) - 1; i >= 0; i-- {
		if prefix[i] != 0xff {
			end := append([]byte{}, prefix[:i+1]...)
			end[i]++
			return end
		}
	}
	return nil
}
