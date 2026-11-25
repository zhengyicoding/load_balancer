// Package hashring implements consistent hashing with virtual nodes.
//
// A Ring is immutable once built. Points are xxhash values of
// id + "\x00" + decimal(vnode) for each backend id, kept in a sorted []uint64
// and searched with binary search, wrapping around past the largest point.
// Ownership depends only on the ids, never on their order, so the same
// membership always yields the same ring.
package hashring
