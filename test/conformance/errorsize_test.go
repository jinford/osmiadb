package conformance

import (
	"testing"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// errorSizeLimit is the limit on the bytes of the message and the metadata
// of one error: 2 KiB.
const errorSizeLimit = 2048

// errorSizeItem is the name of the limit in the list of limits.
const errorSizeItem = "エラー 1 つ（message と metadata の合計）"

// The defect switches of the test-only build that make each request fail with
// OBJECT_NOT_FOUND, whose message and metadata have exactly errorSizeLimit
// bytes, or one byte more.
const (
	errorAtSizeLimitDefect   = "error_at_size_limit"
	errorOverSizeLimitDefect = "error_over_size_limit"
)

// errorSize returns the bytes of the message and of each key and value of the
// metadata of w.
func errorSize(w wireError) int {
	n := len(w.message)
	for _, info := range w.infos {
		for k, v := range info.GetMetadata() {
			n += len(k) + len(v)
		}
	}
	return n
}

// An error of exactly the limit reaches the client whole. An error over the
// limit reaches the client cut to the limit, with the same code and reason.
func TestErrorsSizeLimitAtItsBoundary(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints: entryPoints,
		run: func(t *testing.T, c combination) {
			for _, tc := range []struct {
				defect string
				check  func(t *testing.T, size int)
				covers string
			}{
				{errorAtSizeLimitDefect, func(t *testing.T, size int) {
					if size != errorSizeLimit {
						t.Errorf("the error at the limit has %d bytes, want all of its %d bytes", size, errorSizeLimit)
					}
				}, "limit/at"},
				{errorOverSizeLimitDefect, func(t *testing.T, size int) {
					if size > errorSizeLimit {
						t.Errorf("the error over the limit has %d bytes, want at most %d", size, errorSizeLimit)
					}
				}, "limit/over"},
			} {
				t.Run(tc.defect, func(t *testing.T) {
					s, _ := startServerWithDefect(t, tc.defect)
					_, err := newClient(t, s, c.entryPoint).db.GetServerInfo(t.Context(), &osmiav1.GetServerInfoRequest{})
					w := decodeError(t, err)
					checkListed(t, w, reasons.ObjectNotFound)
					tc.check(t, errorSize(w))
					if !t.Failed() {
						t.Logf("covers %s %s", tc.covers, errorSizeItem)
					}
				})
			}
		},
	})
}
