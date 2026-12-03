package catalog

import "github.com/osmiadb/osmia/internal/format/keyspace"

// Scan reads the keys of the state from lower up to upper, in the order of
// the keys, and calls fn with each key and its value. lower is in the range,
// and upper is not. fn does not keep key or value after it returns. Scan
// stops at the first error of fn, and returns it.
//
// Its methods list the objects of the catalog with it.
type Scan func(lower, upper []byte, fn func(key, value []byte) error) error

// Names calls fn with the name and the object of each name in the namespace
// ns, in the order of the name keys, which is the byte order of the names.
// The names of the namespaces are in NoNamespace. Names stops at the first
// error of fn, and returns it.
func (s Scan) Names(ns ObjectID, fn func(name string, target NameTarget) error) error {
	span := keyspace.NameGroupSpan(uint64(ns))
	return s(span.Start, span.End, func(key, value []byte) error {
		_, name, err := DecodeNameKey(key)
		if err != nil {
			return err
		}
		target, err := DecodeNameTarget(value)
		if err != nil {
			return err
		}
		return fn(name, target)
	})
}

// Bytes returns the size of the catalog of the state: the sum of the sizes of
// the encoded definitions of its objects, which are the values of the
// descriptor keys.
func (s Scan) Bytes() (int64, error) {
	span := keyspace.DescriptorSpan()
	var n int64
	err := s(span.Start, span.End, func(_, value []byte) error {
		n += int64(len(value))
		return nil
	})
	return n, err
}
