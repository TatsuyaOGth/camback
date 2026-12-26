package credential

import (
	"errors"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestSetGetDelete(t *testing.T) {
	keyring.MockInit()
	const account = "me@nas.test:22"
	if _, err := Get(account); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get before Set: %v", err)
	}
	for _, pw := range []string{"first", "second 'ぱす'"} { // the second replaces the first
		if err := Set(account, pw); err != nil {
			t.Fatal(err)
		}
		if got, err := Get(account); got != pw || err != nil {
			t.Errorf("Get = %q, %v, want %q", got, err, pw)
		}
	}
	if _, err := Get("me@nas.test:2222"); !errors.Is(err, ErrNotFound) {
		t.Errorf("another port must be another account: %v", err)
	}
	if err := Delete(account); err != nil {
		t.Fatal(err)
	}
	if err := Delete(account); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Delete: %v", err)
	}
}
