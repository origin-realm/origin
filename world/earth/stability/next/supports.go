package nextgate

import "fmt"

var wetRoles = []string{"wet-liquid", "pure-salt-ice", "supported-floating-snow", "detached-floating-snow", "iceberg", "wet-liquid-sensible", "pure-salt-ice-cold", "supported-floating-snow-cold", "detached-floating-snow-cold", "iceberg-cold", "mixed-layer-temperature-proxy"}
var retentionClasses = []string{"shore-held", "bounded-pond", "above-known-volume", "no-measured-capacity"}

func (o *Observer) checkSupportClasses() error {
	n := len(o.plan.Grid.Cells)
	areas := map[string][]int64{}
	for _, node := range o.plan.WetNodes {
		if node.Cell < 0 || node.Cell >= n || node.AreaM2 <= 0 || (node.SourceClass != "wet-class/1" && node.SourceClass != "wet-class/2" && node.SourceClass != "wet-class/3") {
			return fmt.Errorf("next gate: invalid independently decoded wet support")
		}
		if areas[node.SourceClass] == nil {
			areas[node.SourceClass] = make([]int64, n)
		}
		areas[node.SourceClass][node.Cell] += node.AreaM2
	}
	for class, area := range areas {
		for _, role := range wetRoles {
			found := false
			for _, f := range o.plan.Fields {
				if f.Role != role || f.SupportClass != class || !f.Available {
					continue
				}
				found = true
				for cell, value := range area {
					if f.AreaM2[cell] != value {
						return fmt.Errorf("next gate: wet class/area reinterpreted at %s", f.ID)
					}
				}
			}
			if !found {
				o.missing("support."+class+"."+role, "required certified/unknown/under-shelf pool not separately decoded")
			}
		}
	}
	for _, f := range o.plan.Fields {
		if !f.Available {
			continue
		}
		for _, role := range wetRoles {
			if f.Role == role && areas[f.SupportClass] == nil {
				return fmt.Errorf("next gate: whole-cell/unknown class substituted for a real wet support")
			}
		}
	}
	classes := retentionClasses
	if o.plan.TerrainMode == "d4-source-graph" {
		classes = []string{"terrain-d4"}
	}
	for _, class := range classes {
		area := o.plan.RetentionAreaByClass[class]
		if len(area) != n {
			o.missing("retention."+class, "true fixed shore/basin area unavailable; no whole-cell denominator")
			continue
		}
		var total int64
		for cell, a := range area {
			if a < 0 || a > o.plan.Grid.Cells[cell].AreaM2 {
				return fmt.Errorf("next gate: invalid retained-water applicability")
			}
			total += a
		}
		if total == 0 {
			continue
		} // Only the independent source binding may establish this zero.
		for _, role := range []string{"retained-liquid", "retained-liquid-sensible"} {
			found := false
			for _, f := range o.plan.Fields {
				if f.Role != role || f.SupportClass != class || !f.Available {
					continue
				}
				found = true
				for cell, a := range area {
					if f.AreaM2[cell] != a {
						return fmt.Errorf("next gate: retained support class changed at %s", f.ID)
					}
				}
			}
			if !found {
				o.missing("retention."+class+"."+role, "required distinct actual held pool/enthalpy missing")
			}
		}
	}
	return nil
}
