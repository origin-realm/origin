package installation

import (
	"cmp"
	"slices"
)

// OfferDescription describes an exact registered tuple without its factories.
type OfferDescription struct {
	World           string `json:"world"`
	ResidentProfile string `json:"resident_profile"`
	DeviceProfile   string `json:"device_profile"`
	Version         string `json:"version"`
	MinimumPhases   int    `json:"minimum_phases"`
	MaximumPhases   int    `json:"maximum_phases"`
}

// Offers returns an independent slice in world, resident profile, device
// profile order. It describes registered metadata without assembling a realm
// or constructing a provider. An empty catalog returns an empty slice.
func (catalog InstallationCatalog) Offers() []OfferDescription {
	descriptions := make([]OfferDescription, 0, len(catalog.offers))
	for _, offer := range catalog.offers {
		descriptions = append(descriptions, OfferDescription{
			World:           offer.World,
			ResidentProfile: offer.ResidentProfile,
			DeviceProfile:   offer.DeviceProfile,
			Version:         offer.Version,
			MinimumPhases:   offer.MinimumPhases,
			MaximumPhases:   offer.MaximumPhases,
		})
	}
	slices.SortFunc(descriptions, func(left, right OfferDescription) int {
		return cmp.Or(
			cmp.Compare(left.World, right.World),
			cmp.Compare(left.ResidentProfile, right.ResidentProfile),
			cmp.Compare(left.DeviceProfile, right.DeviceProfile),
		)
	})
	return descriptions
}
