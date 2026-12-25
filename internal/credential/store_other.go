//go:build !linux

package credential

import (
	"errors"

	"github.com/zalando/go-keyring"
)

// noStore reports whether err means that this PC has no credential store.
// macOS and Windows always have one.
func noStore(err error) bool { return errors.Is(err, keyring.ErrUnsupportedPlatform) }
