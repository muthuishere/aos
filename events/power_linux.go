package events

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const powerSupplyDir = "/sys/class/power_supply"

// ReadPower reads the power source and the battery.
func ReadPower() (Power, error) {
	state := Power{Percent: -1}
	entries, err := os.ReadDir(powerSupplyDir)
	if err != nil {
		return state, err
	}
	for _, entry := range entries {
		dir := filepath.Join(powerSupplyDir, entry.Name())
		switch sysfs(dir, "type") {
		case "Battery":
			state.HasBattery = true
			if percent, err := strconv.Atoi(sysfs(dir, "capacity")); err == nil {
				state.Percent = percent
			}
			if status := sysfs(dir, "status"); status != "" {
				state.Status = strings.ToLower(status)
			}
		case "Mains", "USB":
			if sysfs(dir, "online") == "1" {
				state.OnAC = true
			}
		}
	}
	if !state.HasBattery {
		state.OnAC = true
	}
	return state, nil
}

func sysfs(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
