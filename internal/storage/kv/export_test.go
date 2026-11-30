package kv

// Checkpoint makes a checkpoint of the Pebble under s in the directory dir:
// a copy of the files of Pebble at one point. The Store makes no checkpoint
// itself, so the contract test reaches Pebble through this function.
func Checkpoint(s Store, dir string) error { return s.(*pebbleStore).db.Checkpoint(dir) }
