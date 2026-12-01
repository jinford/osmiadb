package manifest

import (
	"fmt"
	"strconv"
	"strings"
)

// The names in the directory of the storage engine, other than the names of
// the data files and the value files.
const (
	// LockName is the name of the lock file, which keeps a second process
	// out of the directory.
	LockName = "lock"
	// TempDir is the name of the temporary area: a directory that the open
	// empties.
	TempDir = "tmp"
	// TempSuffix is the suffix of the name of a file that is not written to
	// its end. The open removes each such file.
	TempSuffix = ".tmp"
	// manifestSuffix is the suffix of the name of a manifest.
	manifestSuffix = ".manifest"
	// genDigits is the number of the decimal digits of the generation in
	// the name of a manifest.
	genDigits = 20
)

// Name returns the name of the manifest of the generation gen: gen as 20
// decimal digits, and ".manifest". The names of the manifests sort in the
// order of their generations.
func Name(gen uint64) string { return fmt.Sprintf("%0*d%s", genDigits, gen, manifestSuffix) }

// ParseName returns the generation of the manifest whose name is s. ok is
// false when s is not the name of a manifest.
func ParseName(s string) (gen uint64, ok bool) {
	digits, found := strings.CutSuffix(s, manifestSuffix)
	if !found || len(digits) != genDigits {
		return 0, false
	}
	for i := range len(digits) {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	gen, err := strconv.ParseUint(digits, 10, 64)
	if err != nil {
		return 0, false
	}
	return gen, true
}
