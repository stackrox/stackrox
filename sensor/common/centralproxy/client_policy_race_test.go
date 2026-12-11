//go:build race

package centralproxy

// testInitializationPacingMultiplier widens the initialization attempt windows
// under the race detector: synchronizing the attempt's fresh informers against
// the fake client routinely needs several times its unsynchronized duration,
// and an attempt window that expires too early turns every retry into the
// same watch-sync timeout.
const testInitializationPacingMultiplier = 10
