package harness

import (
	"bytes"
	"fmt"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"maps"
	"slices"

	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
)

// CheckDroppedTables checks TX-2 on the keys of the dropped tables. commits
// are the committed entries in LSN order. state is a state of the State
// Machine of the run, and layers is the content of its two layers.
//
// A committed entry up to the LSN of state that deletes the descriptor of an
// object drops the object. The DB never gives an object ID again, so from
// that entry on, the Table / State layer holds no key that begins with the ID
// of the object: no row, no index entry, no unique entry, and no counter. It
// also holds no descriptor of the object, and no name of it. A key that
// remains is a part of the mutation of the drop that did not appear.
//
// The check reads the keys of the layer, and not its files. A View that the
// DB took before the drop still reads the keys, and the files keep their
// bytes until such Views close. A read after the drop sees no key.
func CheckDroppedTables(commits []Commit, state State, layers Model) []Violation {
	var vs []Violation
	add := func(format string, args ...any) {
		vs = append(vs, Violation{Check: CheckNameHistory, Invariant: "TX-2", Message: fmt.Sprintf(format, args...)})
	}
	// dropped holds the LSN of the entry that dropped each object.
	dropped := map[catalog.ObjectID]logentry.LSN{}
	for _, c := range commits {
		if c.LSN > state.LSN {
			break
		}
		e, err := logentry.DecodeEntry(c.LSN, c.Data)
		if err != nil {
			add("the committed entry at LSN %d does not decode, so the check does not know whether it drops a table: %v", c.LSN, err)
			continue
		}
		for _, eff := range e.Mutations {
			d, ok := eff.(logentry.TableDelete)
			if !ok || !bytes.HasPrefix(d.Key, keys.Descriptor.Tag()) {
				continue
			}
			id, err := catalog.DecodeDescriptorKey(d.Key)
			if err != nil {
				add("the committed entry at LSN %d deletes the descriptor key %x, which does not decode: %v", c.LSN, d.Key, err)
				continue
			}
			if _, ok := dropped[id]; !ok {
				dropped[id] = c.LSN
			}
		}
	}
	if len(dropped) == 0 {
		return vs
	}
	sorted := slices.Sorted(maps.Keys(layers.Tables))
	for _, id := range slices.Sorted(maps.Keys(dropped)) {
		lsn := dropped[id]
		for _, span := range access.TableSpans(id) {
			i, _ := slices.BinarySearch(sorted, string(span.Start))
			for ; i < len(sorted) && span.Contains([]byte(sorted[i])); i++ {
				add("the state at LSN %d has the key %x of the table %d, which the committed entry at LSN %d dropped", state.LSN, sorted[i], id, lsn)
			}
		}
		if _, ok := layers.Tables[string(catalog.DescriptorKey(id))]; ok {
			add("the state at LSN %d has the descriptor of the table %d, which the committed entry at LSN %d dropped", state.LSN, id, lsn)
		}
	}
	// CheckState reports a name that does not decode.
	i, _ := slices.BinarySearch(sorted, string(keys.Name.Tag()))
	for ; i < len(sorted) && bytes.HasPrefix([]byte(sorted[i]), keys.Name.Tag()); i++ {
		_, name, err := catalog.DecodeNameKey([]byte(sorted[i]))
		if err != nil {
			continue
		}
		target, err := catalog.DecodeNameTarget([]byte(layers.Tables[sorted[i]]))
		if err != nil {
			continue
		}
		if lsn, ok := dropped[target.ID]; ok {
			add("the state at LSN %d has the name %s of the table %d, which the committed entry at LSN %d dropped", state.LSN, name, target.ID, lsn)
		}
	}
	return vs
}
