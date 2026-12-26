package sysmon

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// TempSensorMetric represents a single hardware temperature sensor reading.
type TempSensorMetric struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Chip     string   `json:"chip"`
	Category string   `json:"category"` // cpu | gpu | disk | memory | system | network | other
	TempC    float64  `json:"tempC"`
	HighC    *float64 `json:"highC,omitempty"`
	CritC    *float64 `json:"critC,omitempty"`
}

// ThermalMetrics aggregates host hardware temperature readings.
type ThermalMetrics struct {
	Available bool               `json:"available"`
	PrimaryC  *float64           `json:"primaryC,omitempty"`
	Primary   string             `json:"primary,omitempty"`
	CPUC      *float64           `json:"cpuC,omitempty"`
	MaxC      *float64           `json:"maxC,omitempty"`
	MaxSensor string             `json:"maxSensor,omitempty"`
	Sensors   []TempSensorMetric `json:"sensors"`
}

func readThermalMetrics() ThermalMetrics {
	return readThermalFromSysfs("/sys/class/hwmon", "/sys/class/thermal")
}

func readThermalFromSysfs(hwmonRoot, thermalRoot string) ThermalMetrics {
	out := ThermalMetrics{
		Sensors: []TempSensorMetric{},
	}

	seenChips := make(map[string]bool)
	hwmonSensors := readHwmonSensors(hwmonRoot, seenChips)
	thermalSensors := readThermalZoneSensors(thermalRoot, seenChips)

	sensors := make([]TempSensorMetric, 0, len(hwmonSensors)+len(thermalSensors))
	sensors = append(sensors, hwmonSensors...)
	sensors = append(sensors, thermalSensors...)
	if len(sensors) == 0 {
		return out
	}

	disambiguateSensorNames(sensors)
	sortThermalSensors(sensors)

	out.Available = true
	out.Sensors = sensors

	// Select primary CPU sensor (highest priority CPU sensor) and overall max sensor.
	bestCPUPrio := -1
	var bestCPU *TempSensorMetric
	var maxSensor *TempSensorMetric

	for i := range sensors {
		s := &sensors[i]
		if s.Category == "cpu" {
			prio := cpuSensorPriority(*s)
			if bestCPU == nil || prio > bestCPUPrio || (prio == bestCPUPrio && s.TempC > bestCPU.TempC) {
				bestCPU = s
				bestCPUPrio = prio
			}
		}
		if maxSensor == nil || s.TempC > maxSensor.TempC {
			maxSensor = s
		}
	}

	if bestCPU != nil {
		out.CPUC = float64Ptr(bestCPU.TempC)
		out.PrimaryC = float64Ptr(bestCPU.TempC)
		out.Primary = bestCPU.Name
	} else if maxSensor != nil {
		out.PrimaryC = float64Ptr(maxSensor.TempC)
		out.Primary = maxSensor.Name
	}
	if maxSensor != nil {
		out.MaxC = float64Ptr(maxSensor.TempC)
		out.MaxSensor = maxSensor.Name
	}

	return out
}

func readHwmonSensors(hwmonRoot string, seenChips map[string]bool) []TempSensorMetric {
	entries, err := os.ReadDir(hwmonRoot)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "hwmon") {
			names = append(names, e.Name())
		}
	}
	sortNumericSuffix(names, "hwmon")

	var sensors []TempSensorMetric
	for _, hwName := range names {
		dir := filepath.Join(hwmonRoot, hwName)
		chip := readTrimmedFile(filepath.Join(dir, "name"))
		if chip == "" {
			chip = hwName
		}

		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var tempIndices []int
		for _, f := range files {
			fname := f.Name()
			if strings.HasPrefix(fname, "temp") && strings.HasSuffix(fname, "_input") {
				numStr := strings.TrimSuffix(strings.TrimPrefix(fname, "temp"), "_input")
				if idx, err := strconv.Atoi(numStr); err == nil && idx > 0 {
					tempIndices = append(tempIndices, idx)
				}
			}
		}
		sort.Ints(tempIndices)

		chipAdded := false
		for _, idx := range tempIndices {
			prefix := filepath.Join(dir, fmt.Sprintf("temp%d", idx))
			if enableRaw := readTrimmedFile(prefix + "_enable"); enableRaw == "0" {
				continue
			}
			tempC, ok := parseMilliCelsius(readTrimmedFile(prefix + "_input"))
			if !ok {
				continue
			}

			rawLabel := readTrimmedFile(prefix + "_label")
			category := classifyThermalSensor(chip, rawLabel)
			displayName := defaultSensorName(chip, rawLabel)

			var highC, critC *float64
			if v, ok := parseThresholdMilliCelsius(readTrimmedFile(prefix + "_max")); ok {
				highC = float64Ptr(v)
			}
			if v, ok := parseThresholdMilliCelsius(readTrimmedFile(prefix + "_crit")); ok {
				critC = float64Ptr(v)
			}
			// Drop nonsensical high threshold if it exceeds critical threshold.
			if highC != nil && critC != nil && *highC > *critC {
				highC = nil
			}

			sensors = append(sensors, TempSensorMetric{
				ID:       fmt.Sprintf("%s:temp%d", hwName, idx),
				Name:     displayName,
				Chip:     chip,
				Category: category,
				TempC:    tempC,
				HighC:    highC,
				CritC:    critC,
			})
			chipAdded = true
		}

		if chipAdded {
			seenChips[normalizeChipKey(chip)] = true
		}
	}
	return sensors
}

func readThermalZoneSensors(thermalRoot string, seenChips map[string]bool) []TempSensorMetric {
	entries, err := os.ReadDir(thermalRoot)
	if err != nil {
		return nil
	}
	zones := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "thermal_zone") {
			zones = append(zones, e.Name())
		}
	}
	sortNumericSuffix(zones, "thermal_zone")

	var sensors []TempSensorMetric
	for _, zone := range zones {
		dir := filepath.Join(thermalRoot, zone)
		if mode := readTrimmedFile(filepath.Join(dir, "mode")); strings.EqualFold(mode, "disabled") {
			continue
		}
		zoneType := readTrimmedFile(filepath.Join(dir, "type"))
		if zoneType == "" {
			zoneType = zone
		}
		if seenChips[normalizeChipKey(zoneType)] {
			continue
		}
		tempC, ok := parseMilliCelsius(readTrimmedFile(filepath.Join(dir, "temp")))
		if !ok {
			continue
		}

		highC, critC := readThermalZoneTrips(dir)
		category := classifyThermalSensor(zoneType, "")
		sensors = append(sensors, TempSensorMetric{
			ID:       zone,
			Name:     defaultSensorName(zoneType, ""),
			Chip:     zoneType,
			Category: category,
			TempC:    tempC,
			HighC:    highC,
			CritC:    critC,
		})
	}
	return sensors
}

func readThermalZoneTrips(dir string) (highC, critC *float64) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	for _, f := range files {
		fname := f.Name()
		if !strings.HasPrefix(fname, "trip_point_") || !strings.HasSuffix(fname, "_type") {
			continue
		}
		tripType := strings.ToLower(readTrimmedFile(filepath.Join(dir, fname)))
		tempFile := strings.TrimSuffix(fname, "_type") + "_temp"
		v, ok := parseThresholdMilliCelsius(readTrimmedFile(filepath.Join(dir, tempFile)))
		if !ok {
			continue
		}
		switch tripType {
		case "critical":
			if critC == nil || v < *critC {
				critC = float64Ptr(v)
			}
		case "hot", "passive":
			if highC == nil || v < *highC {
				highC = float64Ptr(v)
			}
		}
	}
	if highC != nil && critC != nil && *highC > *critC {
		highC = nil
	}
	return highC, critC
}

func parseMilliCelsius(raw string) (float64, bool) {
	if raw == "" {
		return 0, false
	}
	milli, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	c := float64(milli) / 1000.0
	// Reject disconnected / sentinel sensor readings (e.g. -273.1°C or >150°C).
	if c <= -40.0 || c >= 150.0 {
		return 0, false
	}
	return math.Round(c*10) / 10, true
}

func parseThresholdMilliCelsius(raw string) (float64, bool) {
	if raw == "" {
		return 0, false
	}
	milli, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, false
	}
	c := float64(milli) / 1000.0
	// Hardware high/critical thresholds should be realistic positive ceilings.
	if c < 25.0 || c >= 200.0 {
		return 0, false
	}
	return math.Round(c*10) / 10, true
}

func normalizeChipKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func classifyThermalSensor(chip, label string) string {
	c := strings.ToLower(strings.TrimSpace(chip))
	l := strings.ToLower(strings.TrimSpace(label))

	switch {
	case hasAnyPrefix(c, "k10temp", "coretemp", "zenpower", "k8temp", "cpu_thermal", "cpu-thermal", "x86_pkg_temp", "soc_thermal", "soc-thermal", "cputemp", "cpu_pkg", "fam15h"):
		return "cpu"
	case hasAnyPrefix(c, "amdgpu", "nouveau", "radeon", "i915", "xe", "nvidia", "panfrost", "mali", "gpu_thermal", "gpu-thermal"):
		return "gpu"
	case hasAnyPrefix(c, "nvme", "drivetemp", "sata"):
		return "disk"
	case hasAnyPrefix(c, "spd5118", "jc42", "ddr", "dimm"):
		return "memory"
	case hasAnyPrefix(c, "iwlwifi", "r8169", "r8125", "r8152", "igc", "igb", "ixgbe", "e1000", "mlx", "mt79", "ath", "rtw", "bnxt", "aqc"):
		return "network"
	}

	// Multi-domain EC / SuperIO / motherboard sensors: classify using label first.
	if l != "" {
		switch {
		case hasAnySubstr(l, "cpu", "tctl", "tdie", "package", "core", "soc"):
			return "cpu"
		case hasAnySubstr(l, "gpu", "vga", "graphics"):
			return "gpu"
		case hasAnySubstr(l, "nvme", "ssd", "hdd", "disk", "drive"):
			return "disk"
		case hasAnySubstr(l, "dimm", "ram", "ddr", "mem"):
			return "memory"
		case hasAnySubstr(l, "wifi", "wlan", "nic", "eth"):
			return "network"
		case hasAnySubstr(l, "sys", "board", "mb", "pch", "vrm", "chassis", "ambient", "case", "mos", "chipset", "acpi"):
			return "system"
		}
	}

	if hasAnyPrefix(c, "acpitz", "acpi", "pch", "nct", "it87", "f718", "w83", "asus", "gigabyte", "dell_smm", "thinkpad", "applesmc", "corsair") || strings.Contains(c, "_ec") || strings.HasSuffix(c, "ec") {
		return "system"
	}
	return "other"
}

func defaultSensorName(chip, rawLabel string) string {
	if rawLabel != "" {
		return rawLabel
	}
	c := strings.TrimSpace(chip)
	cl := strings.ToLower(c)
	switch {
	case strings.HasPrefix(cl, "spd5118"), strings.HasPrefix(cl, "jc42"):
		return "DIMM"
	case cl == "acpitz":
		return "ACPI"
	case strings.HasPrefix(cl, "iwlwifi"):
		return "Wi-Fi"
	case strings.HasPrefix(cl, "r8169"), strings.HasPrefix(cl, "r8125"), strings.HasPrefix(cl, "igc"), strings.HasPrefix(cl, "igb"), strings.HasPrefix(cl, "ixgbe"):
		if i := strings.IndexByte(c, '_'); i > 0 {
			return c[:i]
		}
		return c
	case cl == "cpu_thermal" || cl == "cpu-thermal" || cl == "x86_pkg_temp":
		return "CPU"
	case cl == "gpu_thermal" || cl == "gpu-thermal":
		return "GPU"
	}
	return c
}

func disambiguateSensorNames(sensors []TempSensorMetric) {
	type nameKey struct {
		category string
		name     string
	}
	counts := make(map[nameKey]int, len(sensors))
	for _, s := range sensors {
		counts[nameKey{s.Category, s.Name}]++
	}
	seen := make(map[nameKey]int, len(sensors))
	for i := range sensors {
		k := nameKey{sensors[i].Category, sensors[i].Name}
		if counts[k] > 1 {
			seen[k]++
			sensors[i].Name = fmt.Sprintf("%s #%d", sensors[i].Name, seen[k])
		}
	}
}

func categoryRank(cat string) int {
	switch cat {
	case "cpu":
		return 0
	case "gpu":
		return 1
	case "disk":
		return 2
	case "memory":
		return 3
	case "system":
		return 4
	case "network":
		return 5
	default:
		return 6
	}
}

func cpuSensorPriority(s TempSensorMetric) int {
	c := strings.ToLower(s.Chip)
	l := strings.ToLower(s.Name)
	dedicatedCPU := hasAnyPrefix(c, "k10temp", "coretemp", "zenpower", "k8temp", "cpu_thermal", "cpu-thermal", "x86_pkg_temp", "soc_thermal", "soc-thermal")

	if dedicatedCPU {
		switch {
		case strings.Contains(l, "tdie"):
			return 110
		case strings.Contains(l, "tctl"), strings.Contains(l, "package"), l == "cpu":
			return 100
		case strings.HasPrefix(l, "core"):
			return 75
		default:
			return 85
		}
	}
	// EC / SuperIO CPU readings rank below direct CPU die sensors.
	if strings.Contains(l, "cpu") {
		return 60
	}
	return 50
}

func sensorWithinCategoryPriority(s TempSensorMetric) int {
	if s.Category == "cpu" {
		return cpuSensorPriority(s)
	}
	l := strings.ToLower(s.Name)
	switch s.Category {
	case "gpu":
		if strings.Contains(l, "edge") || strings.Contains(l, "junction") || l == "gpu" {
			return 90
		}
	case "disk":
		if strings.Contains(l, "composite") {
			return 90
		}
	case "system":
		if strings.Contains(l, "system") || strings.Contains(l, "board") {
			return 80
		}
		if strings.EqualFold(s.Chip, "acpitz") {
			return 20
		}
	}
	return 50
}

func sortThermalSensors(sensors []TempSensorMetric) {
	sort.SliceStable(sensors, func(i, j int) bool {
		a, b := sensors[i], sensors[j]
		ra, rb := categoryRank(a.Category), categoryRank(b.Category)
		if ra != rb {
			return ra < rb
		}
		pa, pb := sensorWithinCategoryPriority(a), sensorWithinCategoryPriority(b)
		if pa != pb {
			return pa > pb
		}
		if a.Chip != b.Chip {
			return a.Chip < b.Chip
		}
		return a.ID < b.ID
	})
}

func sortNumericSuffix(names []string, prefix string) {
	sort.Slice(names, func(i, j int) bool {
		ai, errA := strconv.Atoi(strings.TrimPrefix(names[i], prefix))
		aj, errB := strconv.Atoi(strings.TrimPrefix(names[j], prefix))
		if errA == nil && errB == nil && ai != aj {
			return ai < aj
		}
		return names[i] < names[j]
	})
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func hasAnySubstr(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func readTrimmedFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func float64Ptr(v float64) *float64 {
	return &v
}

func cloneFloat64Ptr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneThermalMetrics(t ThermalMetrics) ThermalMetrics {
	cp := ThermalMetrics{
		Available: t.Available,
		PrimaryC:  cloneFloat64Ptr(t.PrimaryC),
		Primary:   t.Primary,
		CPUC:      cloneFloat64Ptr(t.CPUC),
		MaxC:      cloneFloat64Ptr(t.MaxC),
		MaxSensor: t.MaxSensor,
		Sensors:   make([]TempSensorMetric, len(t.Sensors)),
	}
	for i, s := range t.Sensors {
		cp.Sensors[i] = TempSensorMetric{
			ID:       s.ID,
			Name:     s.Name,
			Chip:     s.Chip,
			Category: s.Category,
			TempC:    s.TempC,
			HighC:    cloneFloat64Ptr(s.HighC),
			CritC:    cloneFloat64Ptr(s.CritC),
		}
	}
	return cp
}
