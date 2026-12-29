package resident

import (
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

func captureLatestPercept(runtime *kernel.Runtime, request Request) (spec.WorldMoment, spec.Percept, error) {
	moment, delivery, err := LatestDelivery(runtime, request)
	if err != nil {
		return 0, spec.Percept{}, err
	}
	return moment, ownPercept(delivery.Percept), nil
}

func validateSavedPercept(runtime *kernel.Runtime, record Record) error {
	_, err := DeliveryForRecord(runtime, record)
	return err
}

func perceptFromDeed(deed chronos.AionDecree, value any, run spec.RunID, scripture spec.Hash) (spec.Percept, error) {
	delivery, err := deliveryFromDeed(deed, value, run, scripture)
	if err != nil {
		return spec.Percept{}, err
	}
	return ownPercept(delivery.Percept), nil
}
