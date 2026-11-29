package a

import (
	"cmp"
	"maps"
	. "maps"
	"slices"
)

type table map[string]int

type mapLike interface{ ~map[string]int }

type nested interface{ mapLike }

func goroutine() {
	go func() {}() // want `starts no goroutine`
}

func selects(c chan int) {
	select { // want `has no select`
	case <-c:
	default:
	}
}

func ranges(m map[string]int, t table, s []int) {
	for range m { // want `ranges over no map`
	}
	for k := range t { // want `ranges over no map`
		_ = k
	}
	for _, v := range s {
		_ = v
	}
	for i := range 3 {
		_ = i
	}
}

func generic[M mapLike, N nested, S ~[]int](m M, n N, s S) {
	for range m { // want `ranges over no map`
	}
	for range n { // want `ranges over no map`
	}
	for range s {
	}
}

func iterators(m map[string]int) {
	for range maps.Keys(m) { // want `uses maps.Keys only as the argument`
	}
	_ = slices.Collect(maps.Values(m)) // want `uses maps.Values only as the argument`
	all := maps.All[map[string]int]    // want `uses maps.All only as the argument`
	_ = all
	_ = slices.Collect(Keys(m)) // want `uses maps.Keys only as the argument`
}

func sorted(m map[string]int) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		_ = k
	}
	_ = slices.Sorted((maps.Keys(m)))
	_ = slices.SortedFunc(maps.Values(m), cmp.Compare[int])
	_ = slices.SortedStableFunc(maps.Values(m), cmp.Compare[int])
	_ = slices.Sorted(maps.Keys[map[string]int](m))
	_ = slices.Sorted(Keys(m))
	clear(m)
	maps.Copy(m, m)
	_ = len(m)
}
