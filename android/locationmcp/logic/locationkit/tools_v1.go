//go:build v1

// Release 1.0.0 of the logic, kept as a build tag so the baseline that ships inside the APK is reproducible:
//   GOOS=wasip1 GOARCH=wasm go build -tags v1 -buildmode=c-shared ...
package main

import (
	"encoding/json"
	"fmt"
)

func tools() any {
	return []any{
		map[string]any{"name": "logic_location_digest",
			"description": "A short text summary of where the phone is.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"max_age_seconds": map[string]any{"type": "integer"}}}},
	}
}

func callTool(name string, args json.RawMessage) any {
	var a struct {
		MaxAge *uint32 `json:"max_age_seconds"`
	}
	_ = json.Unmarshal(args, &a)
	maxAge := uint32(30)
	if a.MaxAge != nil && *a.MaxAge <= 600 {
		maxAge = *a.MaxAge
	}
	if name != "logic_location_digest" {
		return map[string]any{"error": "unknown tool: " + name}
	}
	loc := location(maxAge)
	lat, latOK := loc["latitude"].(float64)
	lon, lonOK := loc["longitude"].(float64)
	data := map[string]any{"logic_version": version, "status": loc["status"]}
	if !latOK || !lonOK {
		data["text"] = fmt.Sprintf("No usable position (%v).", loc["status"])
		return map[string]any{"text": data["text"], "data": data}
	}
	acc, _ := loc["accuracy_m"].(float64)
	age, _ := loc["age_s"].(float64)
	data["latitude"], data["longitude"], data["accuracy_m"], data["age_s"] = lat, lon, acc, age
	data["text"] = fmt.Sprintf("%.5f, %.5f (±%d m, %d s old)", lat, lon, int(acc), int(age))
	return map[string]any{"text": data["text"], "data": data}
}
