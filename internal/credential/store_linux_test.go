package credential

import (
	"errors"
	"testing"

	"github.com/godbus/dbus/v5"
	"github.com/zalando/go-keyring"
)

func TestNoSecretService(t *testing.T) {
	keyring.MockInitWithError(dbus.Error{Name: "org.freedesktop.DBus.Error.ServiceUnknown"})
	if _, err := Get("a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get = %v; without a store nothing can be saved", err)
	}
	if err := Set("a", "pw"); err == nil {
		t.Error("Set succeeded without a store")
	}

	keyring.MockInitWithError(dbus.Error{Name: "org.freedesktop.Secret.Error.IsLocked"})
	if _, err := Get("a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get = %v; a store that cannot be read must be reported", err)
	}
}
