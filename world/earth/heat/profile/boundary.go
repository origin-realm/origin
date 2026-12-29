package profile

// AppliedGasWPerM2 makes the active recipe's zero radiative contribution
// inspectable. ForcingRelativeTo remains a diagnostic and has no store mutator.
// A future active longwave implementation requires a separate recipe identity,
// profile/flux closure, and acceptance; it cannot enable this mode by a flag.
func (c Config) AppliedGasWPerM2() (float64, error) {
	if err := c.Validate(); err != nil {
		return 0, err
	}
	return 0, nil
}
