package config

import "testing"

func TestEnvBoolParsing(t *testing.T) {
	t.Setenv("IM_ARCHIVE_ENABLED", "false")
	t.Setenv("IM_S3_PATH_STYLE", "false")
	t.Setenv("IM_DEV", "yes")
	t.Setenv("IM_FORCE_HTTPS", "1")
	c := Load()
	if c.ArchiveEnabled {
		t.Fatal("IM_ARCHIVE_ENABLED=false should disable archive")
	}
	if c.S3PathStyle {
		t.Fatal("IM_S3_PATH_STYLE=false should disable path style")
	}
	if c.DevMode {
		t.Fatal("invalid boolean should fall back to default false")
	}
	if !c.ForceHTTPS {
		t.Fatal("IM_FORCE_HTTPS=1 should enable force https")
	}
}
