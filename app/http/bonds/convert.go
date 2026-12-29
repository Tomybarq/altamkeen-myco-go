package bonds

// toUint64 converts a validated (positive) association id for the views;
// a negative value, which routing never lets through, maps to 0.
func toUint64(n int64) uint64 {
	if n < 0 {
		return 0
	}
	return uint64(n)
}
