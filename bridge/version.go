package bridge

import (
	"fmt"
	"strconv"
	"strings"
)

// requiredPiconetVersion is the minimum Piconet firmware version required by this bridge.
// It relies on the per-packet source station/network override added to the firmware's TX
// command in that release, without which relayed packets would incorrectly appear to
// originate from the bridge's own configured station rather than their true remote origin.
var requiredPiconetVersion = semver{major: 2, minor: 1, patch: 0}

const (
	requiredPiconetFeature = "overriding the source station/network on a per-packet basis via the TX command"
	// piconetRepoURL points to the fork carrying this feature, since it is not yet merged
	// upstream into https://github.com/jprayner/piconet. Update this once it lands there.
	piconetRepoURL = "https://github.com/johnhomelan/piconet"
)

type semver struct {
	major, minor, patch int
}

func (v semver) String() string {
	return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch)
}

// atLeast returns true if v is equal to or greater than other, comparing major, then
// minor, then patch.
func (v semver) atLeast(other semver) bool {
	if v.major != other.major {
		return v.major > other.major
	}
	if v.minor != other.minor {
		return v.minor > other.minor
	}
	return v.patch >= other.patch
}

func parseSemver(s string) (semver, error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, fmt.Errorf("expected a version in major.minor.patch format, got %q", s)
	}

	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	patch, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return semver{}, fmt.Errorf("expected a version in major.minor.patch format, got %q", s)
	}

	return semver{major: major, minor: minor, patch: patch}, nil
}

// checkFirmwareVersion parses the firmware version out of a STATUS response line and
// verifies it meets requiredPiconetVersion, returning a descriptive error naming the
// feature that requires it, the version required, and where to fetch an update if not.
func checkFirmwareVersion(statusLine string) error {
	parts := strings.Fields(statusLine)
	if len(parts) < 2 {
		return fmt.Errorf("could not determine Piconet firmware version from STATUS response: %q", statusLine)
	}

	boardVersion, err := parseSemver(parts[1])
	if err != nil {
		return fmt.Errorf("could not parse Piconet firmware version from STATUS response %q: %v", statusLine, err)
	}

	if !boardVersion.atLeast(requiredPiconetVersion) {
		return fmt.Errorf(
			"Piconet firmware version %s is too old: this bridge requires firmware version %s or greater for %s; "+
				"please update the firmware, available from %s",
			boardVersion, requiredPiconetVersion, requiredPiconetFeature, piconetRepoURL,
		)
	}

	return nil
}
