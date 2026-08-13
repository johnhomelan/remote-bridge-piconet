package bridge

import (
	"strings"
	"testing"
)

func TestParseSemver(t *testing.T) {
	v, err := parseSemver("2.1.0")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if v != (semver{major: 2, minor: 1, patch: 0}) {
		t.Errorf("unexpected parse result: %+v", v)
	}

	if _, err := parseSemver("2.1"); err == nil {
		t.Error("expected error for version with too few parts")
	}

	if _, err := parseSemver("2.x.0"); err == nil {
		t.Error("expected error for non-numeric version part")
	}
}

func TestSemverAtLeast(t *testing.T) {
	cases := []struct {
		v, other semver
		want     bool
	}{
		{semver{2, 1, 0}, semver{2, 1, 0}, true},
		{semver{2, 1, 1}, semver{2, 1, 0}, true},
		{semver{2, 2, 0}, semver{2, 1, 0}, true},
		{semver{3, 0, 0}, semver{2, 1, 0}, true},
		{semver{2, 0, 20}, semver{2, 1, 0}, false},
		{semver{1, 99, 99}, semver{2, 1, 0}, false},
	}

	for _, c := range cases {
		if got := c.v.atLeast(c.other); got != c.want {
			t.Errorf("%s.atLeast(%s) = %v, want %v", c.v, c.other, got, c.want)
		}
	}
}

func TestCheckFirmwareVersionAcceptsCompatibleVersion(t *testing.T) {
	if err := checkFirmwareVersion("STATUS 2.1.0 128 C0 1"); err != nil {
		t.Errorf("unexpected error for compatible version: %v", err)
	}

	if err := checkFirmwareVersion("STATUS 2.5.3 128 C0 1"); err != nil {
		t.Errorf("unexpected error for newer compatible version: %v", err)
	}
}

func TestCheckFirmwareVersionRejectsOldVersion(t *testing.T) {
	err := checkFirmwareVersion("STATUS 2.0.20 128 C0 1")
	if err == nil {
		t.Fatal("expected error for firmware version older than required")
	}

	msg := err.Error()
	for _, want := range []string{"2.0.20", "2.1.0", requiredPiconetFeature, piconetRepoURL} {
		if !strings.Contains(msg, want) {
			t.Errorf("expected error message to mention %q, got: %s", want, msg)
		}
	}
}

func TestCheckFirmwareVersionRejectsMalformedStatus(t *testing.T) {
	if err := checkFirmwareVersion("STATUS"); err == nil {
		t.Error("expected error for STATUS line missing version field")
	}

	if err := checkFirmwareVersion("STATUS not-a-version 128 C0 1"); err == nil {
		t.Error("expected error for STATUS line with unparseable version")
	}
}
