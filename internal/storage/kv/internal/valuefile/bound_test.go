package valuefile

import (
	"math/rand/v2"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
)

// TestTheSizeOfAValueFileIsItsRecordsKeysAndOverheads writes value files of
// values of sizes around the chunk size, and of empty values. Each file has
// exactly the records and the keys of its values, ValueOverhead for each
// value, and FileOverhead bytes. A record is the value and 4 bytes for each
// of its chunks.
func TestTheSizeOfAValueFileIsItsRecordsKeysAndOverheads(t *testing.T) {
	rng := rand.New(rand.NewPCG(31, 32))
	const chunk = 64
	for _, sizes := range [][]int{{0}, {1, chunk - 1, chunk, chunk + 1}, {5 * chunk, 3*chunk + 7}} {
		vals := randomValues(rng, 9, sizes...)
		w := writeValues(t, vfs.NewMem(), "v", options(chunk), vals)
		want := int64(FileOverhead)
		for _, v := range vals {
			chunks := (len(v.value) + chunk - 1) / chunk
			want += int64(len(v.value)+4*chunks+len(v.key)) + ValueOverhead
		}
		if w.res.Size != want {
			t.Errorf("a value file of values of the sizes %v has %d bytes, want %d", sizes, w.res.Size, want)
		}
	}
}
