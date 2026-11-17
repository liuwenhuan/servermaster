package core

import (
	"errors"
	"log"
)

// FallbackSecrets reads credentials from Primary and, when a key is missing there, from the Legacy keychains (the
// service names of the app before it was renamed). A value found in a legacy keychain is written to Primary and the
// legacy entry stays where it is. Delete removes the key everywhere, so a deleted credential does not come back.
type FallbackSecrets struct {
	Primary Secrets
	Legacy  []Secrets
}

func (f FallbackSecrets) Get(k string) ([]byte, error) {
	v, err := f.Primary.Get(k)
	if err == nil || !errors.Is(err, ErrNoSecret) {
		return v, err
	}
	for _, l := range f.Legacy {
		old, lerr := l.Get(k)
		if lerr != nil {
			continue
		}
		if serr := f.Primary.Set(k, old); serr != nil {
			log.Printf("keychain: copy %q to the new service: %v", k, serr)
		} else {
			log.Printf("keychain: copied %q from the old service", k)
		}
		return old, nil
	}
	return nil, ErrNoSecret
}

func (f FallbackSecrets) Set(k string, v []byte) error { return f.Primary.Set(k, v) }

func (f FallbackSecrets) Delete(k string) error {
	err := f.Primary.Delete(k)
	for _, l := range f.Legacy {
		_ = l.Delete(k)
	}
	return err
}
