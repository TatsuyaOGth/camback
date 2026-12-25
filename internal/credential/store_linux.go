package credential

import (
	"errors"

	"github.com/godbus/dbus/v5"
)

// noStore reports whether err means that this PC has no Secret Service, as on
// a server without a desktop: no session bus, or nobody provides the service.
func noStore(err error) bool {
	var de dbus.Error
	if errors.As(err, &de) {
		return de.Name == "org.freedesktop.DBus.Error.ServiceUnknown" ||
			de.Name == "org.freedesktop.DBus.Error.NameHasNoOwner"
	}
	_, busErr := dbus.SessionBus() // shared connection, already open if there is a bus
	return busErr != nil
}
