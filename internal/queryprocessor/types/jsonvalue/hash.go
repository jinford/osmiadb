package jsonvalue

import (
	"encoding/json/jsontext"
	"errors"
	"hash/maphash"
	"io"
)

// WriteHash writes the text form doc to h, so that two documents that
// Equal finds equal write the same bytes: a number writes its value, so 1
// and 1.0 write the same bytes. doc is a text form, as Parse returns it.
// WriteHash panics when it is not.
func WriteHash(h *maphash.Hash, doc string) {
	dec := textFormDecoder(doc)
	for {
		tok, err := dec.ReadToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			panic("jsonvalue: WriteHash reads a text that is not a text form")
		}
		kind := tok.Kind()
		_ = h.WriteByte(byte(kind))
		switch kind {
		case jsontext.KindString:
			s := tok.String()
			maphash.WriteComparable(h, len(s))
			_, _ = h.WriteString(s)
		case jsontext.KindNumber:
			n := parseNumber(tok.String())
			maphash.WriteComparable(h, [2]bool{n.neg, n.exp.neg})
			maphash.WriteComparable(h, len(n.digits))
			_, _ = h.WriteString(n.digits)
			_, _ = h.WriteString(n.exp.digits)
		case jsontext.KindInvalid, jsontext.KindNull, jsontext.KindFalse, jsontext.KindTrue,
			jsontext.KindBeginObject, jsontext.KindEndObject, jsontext.KindBeginArray, jsontext.KindEndArray:
		}
	}
}
