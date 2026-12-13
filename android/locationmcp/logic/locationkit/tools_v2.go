//go:build !v1

package main

import (
	"encoding/json"
	"fmt"
	"math"
)

func tools() any {
	obj := func(props map[string]any) map[string]any { return map[string]any{"type": "object", "properties": props} }
	return []any{
		map[string]any{"name": "logic_location_digest",
			"description": "A ready-to-use summary of where the phone is: text, rounded position, geohash, a suggested search radius and a confidence word (high/medium/low). Use it before searching for places nearby.",
			"inputSchema": obj(map[string]any{"max_age_seconds": map[string]any{"type": "integer"}})},
		map[string]any{"name": "logic_distance_m",
			"description": "Straight-line distance in metres from the phone's current position to latitude/longitude.",
			"inputSchema": map[string]any{"type": "object", "required": []string{"latitude", "longitude"}, "properties": map[string]any{
				"latitude": map[string]any{"type": "number"}, "longitude": map[string]any{"type": "number"}}}},
	}
}

func callTool(name string, args json.RawMessage) any {
	if mode == "hang" { // test module for the deadline and rollback path; never published
		for {
		}
	}
	var a struct {
		MaxAge    *uint32  `json:"max_age_seconds"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
	}
	_ = json.Unmarshal(args, &a)
	maxAge := uint32(30)
	if a.MaxAge != nil && *a.MaxAge <= 600 {
		maxAge = *a.MaxAge
	}
	loc := location(maxAge)
	lat, latOK := loc["latitude"].(float64)
	lon, lonOK := loc["longitude"].(float64)
	switch name {
	case "logic_location_digest":
		data := map[string]any{"logic_version": version, "status": loc["status"]}
		if !latOK || !lonOK {
			data["text"] = fmt.Sprintf("No usable position (%v).", loc["status"])
			return map[string]any{"text": data["text"], "data": data}
		}
		acc, _ := loc["accuracy_m"].(float64)
		age, _ := loc["age_s"].(float64)
		conf := "low"
		switch {
		case acc < 30:
			conf = "high"
		case acc < 150:
			conf = "medium"
		}
		radius := math.Max(500, math.Ceil(acc*2/100)*100)
		data["latitude"], data["longitude"] = round(lat, 5), round(lon, 5)
		data["accuracy_m"], data["age_s"] = acc, age
		data["geohash"] = geohash(lat, lon, 7)
		data["suggested_search_radius_m"] = radius
		data["confidence"] = conf
		data["text"] = fmt.Sprintf("%.5f, %.5f (±%d m, %d s old, %s confidence); search within %d m", lat, lon, int(acc), int(age), conf, int(radius))
		return map[string]any{"text": data["text"], "data": data}
	case "logic_distance_m":
		if a.Latitude == nil || a.Longitude == nil {
			return map[string]any{"error": "latitude and longitude are required"}
		}
		if !latOK || !lonOK {
			return map[string]any{"error": fmt.Sprintf("no usable position (%v)", loc["status"])}
		}
		d := haversine(lat, lon, *a.Latitude, *a.Longitude)
		data := map[string]any{"logic_version": version, "distance_m": math.Round(d), "from_status": loc["status"]}
		return map[string]any{"text": fmt.Sprintf("%d m", int(math.Round(d))), "data": data}
	}
	return map[string]any{"error": "unknown tool: " + name}
}

func round(v float64, places int) float64 { p := math.Pow(10, float64(places)); return math.Round(v*p) / p }

func haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371000.0
	p1, p2 := lat1*math.Pi/180, lat2*math.Pi/180
	dp, dl := (lat2-lat1)*math.Pi/180, (lon2-lon1)*math.Pi/180
	h := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * r * math.Asin(math.Sqrt(h))
}

func geohash(lat, lon float64, n int) string {
	const b32 = "0123456789bcdefghjkmnpqrstuvwxyz"
	latR, lonR := [2]float64{-90, 90}, [2]float64{-180, 180}
	out, bit, ch, even := make([]byte, 0, n), 0, 0, true
	for len(out) < n {
		r, v := &lonR, lon
		if !even {
			r, v = &latR, lat
		}
		mid := (r[0] + r[1]) / 2
		ch <<= 1
		if v >= mid {
			ch |= 1
			r[0] = mid
		} else {
			r[1] = mid
		}
		even = !even
		if bit++; bit == 5 {
			out = append(out, b32[ch])
			bit, ch = 0, 0
		}
	}
	return string(out)
}
