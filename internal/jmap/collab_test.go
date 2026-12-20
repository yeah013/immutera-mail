package jmap

import "testing"

func TestISODurationRoundTrip(t *testing.T) {
	cases := []struct {
		s    string
		want string
		min  int
	}{
		{"PT1H", "PT1H", 60},
		{"PT1H30M", "PT1H30M", 90},
		{"PT45M", "PT45M", 45},
		{"PT60S", "PT1M", 1},
	}
	for _, c := range cases {
		d, ok := parseISODuration(c.s)
		if !ok {
			t.Fatalf("parseISODuration(%q) failed", c.s)
		}
		if int(d.Minutes()) != c.min {
			t.Fatalf("parseISODuration(%q) = %v min, want %d", c.s, d.Minutes(), c.min)
		}
		if got := formatISODuration(d); got != c.want {
			t.Fatalf("formatISODuration(%v) = %q, want %q", d, got, c.want)
		}
	}
	if _, ok := parseISODuration("1H"); ok {
		t.Fatal("duration without PT prefix must be rejected")
	}
}

func TestParseEventComputesEnd(t *testing.T) {
	e := parseEvent(map[string]any{
		"id":          "e1",
		"title":       "周会",
		"start":       "2026-12-21T09:00:00",
		"duration":    "PT1H30M",
		"timeZone":    "Asia/Shanghai",
		"calendarIds": map[string]any{"cal1": true},
		"locations":   map[string]any{"l1": map[string]any{"@type": "Location", "name": "会议室A"}},
	})
	if e.End != "2026-12-21T10:30:00" || e.DurationMin != 90 {
		t.Fatalf("end/duration = %q/%d, want 10:30/90", e.End, e.DurationMin)
	}
	if e.Location != "会议室A" || e.CalendarID != "cal1" {
		t.Fatalf("location/calendar = %q/%q", e.Location, e.CalendarID)
	}
}

func TestParseContactFlattensFields(t *testing.T) {
	c := parseContact(map[string]any{
		"id":            "c1",
		"uid":           "urn:uuid:1",
		"name":          map[string]any{"full": "张三"},
		"emails":        map[string]any{"e1": map[string]any{"address": "zhang@example.org"}},
		"phones":        map[string]any{"p1": map[string]any{"number": "13800138000"}},
		"organizations": map[string]any{"o1": map[string]any{"name": "优思迪"}},
		"notes":         map[string]any{"n1": map[string]any{"note": "重要客户"}},
	})
	if c.Name != "张三" || c.Email != "zhang@example.org" || c.Phone != "13800138000" || c.Org != "优思迪" || c.Note != "重要客户" {
		t.Fatalf("unexpected parsed contact: %+v", c)
	}
}
