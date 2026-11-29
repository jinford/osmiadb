package config

import (
	"bytes"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/jinford/osmiadb/internal/gen/defs/serverflags"
)

func TestEveryFlagHasAField(t *testing.T) {
	var tags []string
	for _, f := range fields() {
		tags = append(tags, f.Tag.Get("flag"))
	}
	var names []string
	for _, it := range serverflags.All() {
		names = append(names, it.Name())
		if !slices.Contains(tags, it.Name()) {
			t.Errorf("the flag %s has no field in Config", it.Name())
		}
	}
	for _, tag := range tags {
		if !slices.Contains(names, tag) {
			t.Errorf("the field with the tag %q names no flag", tag)
		}
	}
}

func TestLoadGivesTheDefaults(t *testing.T) {
	c, err := Load(nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:7600" || c.InMemory || c.LogLevel != slog.LevelInfo {
		t.Errorf("Load(nil) = %+v, want the defaults of the flags", c)
	}
}

func TestLoadReadsFlags(t *testing.T) {
	c, err := Load([]string{"--in-memory", "--listen", "127.0.0.1:1", "--log-level", "debug", "--admin-token", "s3cret"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !c.InMemory || c.Listen != "127.0.0.1:1" || c.LogLevel != slog.LevelDebug || c.AdminToken.Value() != "s3cret" {
		t.Errorf("Load = %+v, want the values of the flags", c)
	}
}

func TestLoadFailsOnBadArguments(t *testing.T) {
	for _, args := range [][]string{{"--no-such-flag"}, {"--log-level", "loud"}, {"serve"}} {
		if _, err := Load(args, nil, nil); err == nil {
			t.Errorf("Load(%q) returned no error", args)
		}
	}
}

func TestSecretDoesNotShowItsValue(t *testing.T) {
	c := Config{AdminToken: NewSecret("s3cret")}
	var b bytes.Buffer
	slog.New(slog.NewJSONHandler(&b, nil)).Info("x", "token", c.AdminToken, "settings", c.Settings())
	for _, s := range []string{c.AdminToken.String(), fmt.Sprintf("%v %+v %#v %s", c, c, c, c.AdminToken), b.String()} {
		if strings.Contains(s, "s3cret") {
			t.Errorf("the output shows the secret: %s", s)
		}
	}
}

func TestSettingsLeaveOutTheSecret(t *testing.T) {
	var keys []string
	for _, a := range (Config{}).Settings() {
		keys = append(keys, a.Key)
	}
	if slices.Contains(keys, "admin_token") || !slices.Contains(keys, "in_memory") || !slices.Contains(keys, "data_dir") {
		t.Errorf("Settings has the keys %q, want every setting except admin_token", keys)
	}
}
