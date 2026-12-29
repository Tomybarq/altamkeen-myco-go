package dashboard

// toInt64 converts a ClickHouse count to int64 for display, saturating at the
// int64 maximum instead of wrapping (counts never get near it in practice).
func toInt64(n uint64) int64 {
	const maxInt64 = 1<<63 - 1
	if n > maxInt64 {
		return maxInt64
	}
	return int64(n)
}
