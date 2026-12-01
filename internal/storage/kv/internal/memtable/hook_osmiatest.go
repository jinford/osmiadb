//go:build osmiatest

package memtable

// onLinkLoaded runs after a seek loads a link, when it is not nil. A test
// sets it to run Insert at a chosen point of a read.
var onLinkLoaded func()

// linkLoaded runs onLinkLoaded.
func linkLoaded() {
	if onLinkLoaded != nil {
		onLinkLoaded()
	}
}
