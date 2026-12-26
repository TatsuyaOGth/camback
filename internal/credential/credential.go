// Package credential keeps the passwords the user asked camback to save in
// the OS's credential store: the macOS Keychain, the Windows Credential
// Manager or the Linux Secret Service (GNOME Keyring, KWallet).
package credential

import (
	"errors"

	"github.com/zalando/go-keyring"
)

// Service is the name camback's entries have in the store.
const Service = "camback"

// ErrNotFound is returned when no password is saved for an account.
var ErrNotFound = errors.New("no saved password")

// Get returns the password saved for account ("user@host:port"). A PC
// without a credential store has nothing saved: that is ErrNotFound too.
func Get(account string) (string, error) {
	pw, err := keyring.Get(Service, account)
	if err != nil {
		return "", classify(err)
	}
	return pw, nil
}

// Set saves the password for account, replacing an earlier one, and reads it
// back: macOS's security command can fail to save without reporting it.
func Set(account, password string) error {
	if err := keyring.Set(Service, account, password); err != nil {
		return err
	}
	got, err := keyring.Get(Service, account)
	if err != nil {
		return err
	}
	if got != password {
		return errors.New("the credential store returned a different password than the one saved")
	}
	return nil
}

// Delete removes the password saved for account.
func Delete(account string) error {
	if err := keyring.Delete(Service, account); err != nil {
		return classify(err)
	}
	return nil
}

func classify(err error) error {
	if errors.Is(err, keyring.ErrNotFound) || noStore(err) {
		return ErrNotFound
	}
	return err
}
