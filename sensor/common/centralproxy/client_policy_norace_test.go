//go:build !race

package centralproxy

// testInitializationPacingMultiplier widens the initialization attempt windows
// under the race detector; without the detector the unsynchronized durations
// suffice. See client_policy_race_test.go.
const testInitializationPacingMultiplier = 1
