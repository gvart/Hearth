// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/gvart/hearth/pkg/sdk"
)

func bigDevices(n int) []sdk.Device {
	devs := make([]sdk.Device, n)
	for i := range devs {
		devs[i] = sdk.Device{ID: fmt.Sprint("d", i), Instance: fmt.Sprint("d", i), Name: strings.Repeat("n", 128), Kind: "esphome"}
		devs[i].Entities = []sdk.Entity{{ID: "status", Kind: "status", State: "online"}, {ID: "error", Kind: "text"}}
		for j := range maxEntities {
			devs[i].Entities = append(devs[i].Entities, sdk.Entity{
				ID: fmt.Sprintf("sensor.s%02d_%s", j, strings.Repeat("x", 40)), Name: strings.Repeat("N", 100), Kind: kindSensor, Unit: "°C", State: 21.5,
			})
		}
	}
	return devs
}

// 256 devices of 62 entities with long names are more than the hub takes
// in one line: their own entities are trimmed, as many for each, until the
// devices message fits; status and error stay. A few devices stay whole.
func TestFitDevices(t *testing.T) {
	got := fitDevices(bigDevices(256))
	b, _ := json.Marshal(got)
	if len(b) > maxDevicesJSON {
		t.Fatalf("%d bytes, want at most %d", len(b), maxDevicesJSON)
	}
	for _, d := range got {
		if len(d.Entities) < 3 || len(d.Entities) >= 2+maxEntities || d.Entities[0].ID != "status" || d.Entities[1].ID != "error" ||
			len(d.Entities) != len(got[0].Entities) {
			t.Fatalf("device %s: %d entities", d.ID, len(d.Entities))
		}
	}
	if few := fitDevices(bigDevices(3)); len(few[0].Entities) != 2+maxEntities {
		t.Errorf("3 devices trimmed to %d entities", len(few[0].Entities))
	}
}
