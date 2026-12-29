package v3

// IsJulyExchangeCell selects the four named five-degree diagnostics in the
// fixed 365-day calendar. It never changes the selected cell's thermal law.
func IsJulyExchangeCell(dayOfYear, cell int) bool {
	if dayOfYear < 182 || dayOfYear > 212 {
		return false
	}
	switch cell {
	case 1601, 1671, 1823, 2198:
		return true
	default:
		return false
	}
}
