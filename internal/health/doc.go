// Package health tracks each backend's health and publishes it in pool
// snapshots.
//
// Step is the pure state machine (UP → SUSPECT → DOWN → RECOVERING → UP) driven
// by three events: an active probe success, an active probe failure, and a
// passive failure reported by the proxy. Checker is the single goroutine that
// owns every backend's Tracker, runs the active probes, consumes passive
// reports, and swaps in a new snapshot whenever a backend's state changes. The
// same states and transitions are modelled in tla/LoadBalancer.tla (M7);
// change both together.
package health
