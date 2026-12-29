package wetstep

// SimpleDryCapacityKg is the authored 1025/917 kg/m³ Archimedes bound;
// the optical 900 kg/m² conversion is not the ice density. Rearranging
// the integer quotient avoids overflow even for an entire int64 stock.
func SimpleDryCapacityKg(iceKg int64) int64 {
	if iceKg <= 0 {
		return 0
	}
	return iceKg/917*108 + iceKg%917*108/917
}
