package imagepreview

import (
	"encoding/binary"
	"hash/maphash"
)

// Two independent, process-private seeds keep cache identities compact even
// for embedded data URIs. These keys are never persisted or used to authorize
// a read, verify a disk snapshot or identify a file across machines.
var seeds = [2]maphash.Seed{maphash.MakeSeed(), maphash.MakeSeed()}

// ContentKey identifies immutable bytes in a rendering cache.
func ContentKey(data []byte) string {
	return digest(maphash.Bytes(seeds[0], data), maphash.Bytes(seeds[1], data))
}

// TextKey is ContentKey without a string-to-byte copy.
func TextKey(text string) string {
	return digest(maphash.String(seeds[0], text), maphash.String(seeds[1], text))
}

func digest(a, b uint64) string {
	var key [16]byte
	binary.LittleEndian.PutUint64(key[:], a)
	binary.LittleEndian.PutUint64(key[8:], b)
	return string(key[:])
}
