package main

import (
	"strings"
	"testing"
	"time"
)

func TestParseInterval(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"14 days", 14 * 24 * time.Hour},
		{"1 day", 24 * time.Hour},
		{"30 minutes", 30 * time.Minute},
		{"1 day 2 hours 30 seconds", 26*time.Hour + 30*time.Second},
		{"1.5 seconds", 1500 * time.Millisecond},
		{"-1 hour -30 minutes", -90 * time.Minute},
		{"2 milliseconds 3 microseconds", 2003 * time.Microsecond},
	}
	for _, c := range cases {
		got, err := parseInterval(c.in)
		if err != nil || got != c.want {
			t.Errorf("parseInterval(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}
	for in, want := range map[string]string{
		"":                             "an interval is terms",
		"14":                           "an interval is terms",
		"14  days":                     "an interval is terms",
		"1.5 microseconds":             "finer than a microsecond",
		"1 Day":                        "is not a decimal number and one of the units",
		"x days":                       "is not a decimal number and one of the units",
		"99999999999999999999 s":       "is not a decimal number and one of the units",
		"99999999999999999999 seconds": "value out of range",
	} {
		if _, err := parseInterval(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("parseInterval(%q) error = %v, want %q", in, err, want)
		}
	}
}

func TestParsePeers(t *testing.T) {
	if err := parsePeers("n1=10.0.0.11:7601,n2=10.0.0.12:7601"); err != nil {
		t.Error(err)
	}
	for in, want := range map[string]string{
		"=10.0.0.11:7601": `the peer "=10.0.0.11:7601" is not`,
		"n1=10.0.0.11":    `the peer "n1=10.0.0.11": `,
	} {
		if err := parsePeers(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("parsePeers(%q) error = %v, want %q", in, err, want)
		}
	}
}

func TestParseURL(t *testing.T) {
	if err := parseURL("s3://bucket/path"); err != nil {
		t.Error(err)
	}
	if err := parseURL("://x"); err == nil {
		t.Error("parseURL accepts a URL that does not parse")
	}
}
