package keyenc

import "github.com/osmiadb/osmia/internal/gen/defs/keys"

// firstPart is the encoding of the first part after the tag of a kind of
// keys, for Group.
type firstPart uint8

const (
	// noPart is a kind whose group is its tag alone: the kind has no part,
	// or its parts are not specified, or its first part is not an ID or a
	// tenant ID.
	noPart firstPart = iota + 1
	// idPart is a first part that is an ID, as AppendUint writes it.
	idPart
	// tenantPart is a first part that is a tenant ID, as AppendTenantID
	// writes it.
	tenantPart
)

// firstParts holds the first part of each kind of keys. Each kind of the
// list of the kinds has an entry, so a new kind needs a choice here.
var firstParts = map[keys.Kind]firstPart{
	keys.TableRow:       idPart, // table ID
	keys.IndexEntry:     idPart, // table ID
	keys.UniqueEntry:    idPart, // table ID
	keys.AutoIncrement:  idPart, // table ID
	keys.IdempotencyKey: tenantPart,
	keys.Job:            idPart, // job ID
	keys.StatementStats: noPart, // start of period
	keys.Descriptor:     idPart, // object ID
	keys.Name:           idPart, // namespace ID
	keys.IdCounter:      noPart, // no part
	keys.ConsumerState:  idPart, // consumer ID
	keys.StreamState:    idPart, // stream ID
	keys.StreamEnd:      idPart, // stream ID
	keys.Role:           noPart, // unspecified parts
	keys.Grant:          noPart, // unspecified parts
	keys.Token:          idPart, // token ID
	keys.Issuer:         noPart, // unspecified parts
	keys.TokenHash:      noPart, // hash of the value of a token
	keys.ClusterState:   noPart, // no part
}

// Group returns the length of the prefix of key that names the group of key
// in the storage engine of the Table / State layer: the tag of the kind of
// key and the first part after the tag. So the rows of one table are one
// group, and the entries of one index of that table are another. The storage
// engine puts the large values of a group into value files of that group
// alone, so that the delete of the range of a table removes its value files
// without a read.
//
// The first part of a kind is an ID, which AppendUint writes, or a tenant ID.
// The group of a kind whose first part is neither is its tag alone: the kinds
// with no part, the kinds whose parts are not specified, the start of the
// period of the statement statistics, and the hash of a token. The group of
// a key that no tag begins is the empty prefix, and a key that ends inside
// its first part, or whose first part is not a valid encoding, has the group
// of its tag. Group returns the same length for the same key, from 0 to
// len(key). The group changes no read of the storage engine.
func Group(key []byte) int {
	kind, ok := keys.KindOf(key)
	if !ok {
		return 0
	}
	tag := len(kind.Tag())
	var rest []byte
	var err error
	switch firstParts[kind] {
	case idPart:
		_, rest, err = DecodeUint(key[tag:])
	case tenantPart:
		_, rest, err = DecodeTenantID(key[tag:])
	case noPart:
		return tag
	default:
		return tag
	}
	if err != nil {
		return tag
	}
	return len(key) - len(rest)
}
