package textsearch

import (
	"sort"
	"strings"
)

// PathDepth counts parent components of a slash-separated, root-relative hit.
// A catalog entry's recorded depth may be relative to a different root.
func PathDepth(relative string) int {
	return strings.Count(relative, "/")
}

// FolderDepth returns the number of levels below the root for a relative folder.
func FolderDepth(folder string) int {
	if folder == "" || folder == "." {
		return 0
	}
	return 1 + PathDepth(folder)
}

// SortTree orders search hits by distance from the search root. Relevance
// breaks ties only within a level. With no tie-breaker, retain source order.
func SortTree[T any](hits []T, depth func(i int) int, less func(i, j int) bool) {
	if len(hits) < 2 {
		return
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := depth(i), depth(j)
		if a != b {
			return a < b
		}
		return less != nil && less(i, j)
	})
}
