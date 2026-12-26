package sysmon

import (
	"os"
	"path/filepath"
	"testing"
)

func writeSysFile(t *testing.T, root string, rel string, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func TestReadThermalFromSysfs_HwmonAndDeduplicatedThermalZones(t *testing.T) {
	tmp := t.TempDir()
	hwmon := filepath.Join(tmp, "hwmon")
	thermal := filepath.Join(tmp, "thermal")

	// hwmon0: acpitz
	writeSysFile(t, hwmon, "hwmon0/name", "acpitz\n")
	writeSysFile(t, hwmon, "hwmon0/temp1_input", "20000\n")

	// hwmon1: nvme with max and crit
	writeSysFile(t, hwmon, "hwmon1/name", "nvme\n")
	writeSysFile(t, hwmon, "hwmon1/temp1_label", "Composite\n")
	writeSysFile(t, hwmon, "hwmon1/temp1_input", "47850\n")
	writeSysFile(t, hwmon, "hwmon1/temp1_max", "82850\n")
	writeSysFile(t, hwmon, "hwmon1/temp1_crit", "84850\n")

	// hwmon2: amdgpu
	writeSysFile(t, hwmon, "hwmon2/name", "amdgpu\n")
	writeSysFile(t, hwmon, "hwmon2/temp1_label", "edge\n")
	writeSysFile(t, hwmon, "hwmon2/temp1_input", "51500\n")

	// hwmon3: minisforum_ec (multi-domain: EC CPU + EC System)
	writeSysFile(t, hwmon, "hwmon3/name", "minisforum_ec\n")
	writeSysFile(t, hwmon, "hwmon3/temp1_label", "EC CPU\n")
	writeSysFile(t, hwmon, "hwmon3/temp1_input", "88000\n")
	writeSysFile(t, hwmon, "hwmon3/temp2_label", "EC System\n")
	writeSysFile(t, hwmon, "hwmon3/temp2_input", "38000\n")

	// hwmon5: k10temp (direct CPU die, should beat EC CPU as primary)
	writeSysFile(t, hwmon, "hwmon5/name", "k10temp\n")
	writeSysFile(t, hwmon, "hwmon5/temp1_label", "Tctl\n")
	writeSysFile(t, hwmon, "hwmon5/temp1_input", "91200\n")

	// hwmon6 & hwmon7: dual DDR5 DIMMs (spd5118), should disambiguate to DIMM #1 / DIMM #2
	writeSysFile(t, hwmon, "hwmon6/name", "spd5118\n")
	writeSysFile(t, hwmon, "hwmon6/temp1_enable", "1\n")
	writeSysFile(t, hwmon, "hwmon6/temp1_input", "40000\n")
	writeSysFile(t, hwmon, "hwmon6/temp1_max", "55000\n")
	writeSysFile(t, hwmon, "hwmon6/temp1_crit", "85000\n")

	writeSysFile(t, hwmon, "hwmon7/name", "spd5118\n")
	writeSysFile(t, hwmon, "hwmon7/temp1_enable", "1\n")
	writeSysFile(t, hwmon, "hwmon7/temp1_input", "36000\n")
	writeSysFile(t, hwmon, "hwmon7/temp1_max", "55000\n")
	writeSysFile(t, hwmon, "hwmon7/temp1_crit", "85000\n")

	// hwmon8: disabled sensor & invalid sentinel sensor must be skipped
	writeSysFile(t, hwmon, "hwmon8/name", "fake_disabled\n")
	writeSysFile(t, hwmon, "hwmon8/temp1_enable", "0\n")
	writeSysFile(t, hwmon, "hwmon8/temp1_input", "45000\n")
	writeSysFile(t, hwmon, "hwmon8/temp2_input", "-273150\n")

	// thermal_zone0: duplicate acpitz -> must be deduplicated
	writeSysFile(t, thermal, "thermal_zone0/type", "acpitz\n")
	writeSysFile(t, thermal, "thermal_zone0/temp", "20000\n")
	// thermal_zone1: unique zone not present in hwmon -> should be included
	writeSysFile(t, thermal, "thermal_zone1/type", "iwlwifi_1\n")
	writeSysFile(t, thermal, "thermal_zone1/temp", "50000\n")

	res := readThermalFromSysfs(hwmon, thermal)
	if !res.Available {
		t.Fatal("expected thermal metrics available")
	}
	if res.CPUC == nil || *res.CPUC != 91.2 {
		t.Fatalf("expected CPUC=91.2 from k10temp, got %v", res.CPUC)
	}
	if res.PrimaryC == nil || *res.PrimaryC != 91.2 || res.Primary != "Tctl" {
		t.Fatalf("expected PrimaryC=91.2 Primary=Tctl, got %v %q", res.PrimaryC, res.Primary)
	}
	if res.MaxC == nil || *res.MaxC != 91.2 || res.MaxSensor != "Tctl" {
		t.Fatalf("expected MaxC=91.2 MaxSensor=Tctl, got %v %q", res.MaxC, res.MaxSensor)
	}
	// Expected 9 sensors total: Tctl, EC CPU, edge, Composite, DIMM #1, DIMM #2, EC System, ACPI, Wi-Fi
	if len(res.Sensors) != 9 {
		t.Fatalf("expected 9 sensors, got %d: %+v", len(res.Sensors), res.Sensors)
	}
	if res.Sensors[0].Name != "Tctl" || res.Sensors[0].Category != "cpu" {
		t.Fatalf("expected first sensor to be CPU Tctl, got %+v", res.Sensors[0])
	}
	if res.Sensors[1].Name != "EC CPU" || res.Sensors[1].Category != "cpu" {
		t.Fatalf("expected second sensor to be EC CPU, got %+v", res.Sensors[1])
	}
	if res.Sensors[2].Name != "edge" || res.Sensors[2].Category != "gpu" {
		t.Fatalf("expected third sensor to be GPU edge, got %+v", res.Sensors[2])
	}
	if res.Sensors[3].Name != "Composite" || res.Sensors[3].Category != "disk" {
		t.Fatalf("expected fourth sensor to be NVMe Composite, got %+v", res.Sensors[3])
	}
	if res.Sensors[3].HighC == nil || *res.Sensors[3].HighC != 82.9 || res.Sensors[3].CritC == nil || *res.Sensors[3].CritC != 84.9 {
		t.Fatalf("unexpected nvme thresholds: high=%v crit=%v", res.Sensors[3].HighC, res.Sensors[3].CritC)
	}
	if res.Sensors[4].Name != "DIMM #1" || res.Sensors[5].Name != "DIMM #2" {
		t.Fatalf("expected disambiguated DIMM names, got %q and %q", res.Sensors[4].Name, res.Sensors[5].Name)
	}
	if res.Sensors[6].Name != "EC System" || res.Sensors[7].Name != "ACPI" {
		t.Fatalf("expected EC System before ACPI, got %q and %q", res.Sensors[6].Name, res.Sensors[7].Name)
	}
	if res.Sensors[8].Name != "Wi-Fi" || res.Sensors[8].Category != "network" {
		t.Fatalf("expected deduplicated thermal_zone Wi-Fi last, got %+v", res.Sensors[8])
	}
}

func TestReadThermalFromSysfs_ThermalZoneFallbackAndTrips(t *testing.T) {
	tmp := t.TempDir()
	hwmon := filepath.Join(tmp, "missing-hwmon")
	thermal := filepath.Join(tmp, "thermal")

	writeSysFile(t, thermal, "thermal_zone0/type", "cpu-thermal\n")
	writeSysFile(t, thermal, "thermal_zone0/temp", "63400\n")
	writeSysFile(t, thermal, "thermal_zone0/trip_point_0_type", "passive\n")
	writeSysFile(t, thermal, "thermal_zone0/trip_point_0_temp", "75000\n")
	writeSysFile(t, thermal, "thermal_zone0/trip_point_1_type", "critical\n")
	writeSysFile(t, thermal, "thermal_zone0/trip_point_1_temp", "95000\n")

	writeSysFile(t, thermal, "thermal_zone1/type", "disabled-zone\n")
	writeSysFile(t, thermal, "thermal_zone1/mode", "disabled\n")
	writeSysFile(t, thermal, "thermal_zone1/temp", "55000\n")

	res := readThermalFromSysfs(hwmon, thermal)
	if !res.Available || len(res.Sensors) != 1 {
		t.Fatalf("expected 1 thermal_zone sensor, got %+v", res)
	}
	s := res.Sensors[0]
	if s.Category != "cpu" || s.Name != "CPU" || s.TempC != 63.4 {
		t.Fatalf("unexpected zone sensor: %+v", s)
	}
	if s.HighC == nil || *s.HighC != 75.0 || s.CritC == nil || *s.CritC != 95.0 {
		t.Fatalf("expected trip thresholds 75/95, got high=%v crit=%v", s.HighC, s.CritC)
	}
	if res.CPUC == nil || *res.CPUC != 63.4 {
		t.Fatalf("expected CPUC=63.4, got %v", res.CPUC)
	}
}

func TestReadThermalFromSysfs_EmptyGraceful(t *testing.T) {
	tmp := t.TempDir()
	res := readThermalFromSysfs(filepath.Join(tmp, "no-hwmon"), filepath.Join(tmp, "no-thermal"))
	if res.Available {
		t.Fatal("expected Available=false when no sensors exist")
	}
	if res.Sensors == nil || len(res.Sensors) != 0 {
		t.Fatalf("expected non-nil empty sensors slice, got %#v", res.Sensors)
	}
	if res.PrimaryC != nil || res.CPUC != nil || res.MaxC != nil {
		t.Fatalf("expected nil headline temperatures when unavailable, got %+v", res)
	}
}

func TestCloneThermalMetrics_DeepCopy(t *testing.T) {
	c := 72.5
	h := 80.0
	cr := 95.0
	orig := ThermalMetrics{
		Available: true,
		PrimaryC:  &c,
		Primary:   "Tctl",
		CPUC:      &c,
		MaxC:      &c,
		MaxSensor: "Tctl",
		Sensors: []TempSensorMetric{
			{ID: "hwmon0:temp1", Name: "Tctl", Chip: "k10temp", Category: "cpu", TempC: 72.5, HighC: &h, CritC: &cr},
		},
	}
	cp := cloneThermalMetrics(orig)
	*cp.PrimaryC = 10.0
	*cp.Sensors[0].HighC = 10.0
	cp.Sensors[0].TempC = 10.0

	if *orig.PrimaryC != 72.5 || *orig.Sensors[0].HighC != 80.0 || orig.Sensors[0].TempC != 72.5 {
		t.Fatalf("mutating clone affected original: %+v", orig)
	}
}
