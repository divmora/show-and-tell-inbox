package license

import lg "github.com/divmora/license-go/pkg/license"

// publicKeys are the Divmora licence signing keys this build trusts.
var publicKeys = []string{
	"o5nIs/8K/bCGz6jRB33Ig1h0ONr37yvVHpddzNnL46U=",
}

// DefaultKeyRing returns the built-in Divmora key ring.
func DefaultKeyRing() *lg.KeyRing {
	var ring *lg.KeyRing
	for _, b64 := range publicKeys {
		pub, err := lg.ParsePublicKeyFromBase64(b64)
		if err != nil {
			panic("license: bad built-in public key: " + err.Error())
		}
		if ring == nil {
			ring = lg.NewKeyRing(pub)
		} else if _, err := ring.AddKey(pub); err != nil {
			panic("license: " + err.Error())
		}
	}
	return ring
}

// Default returns a Manager that trusts the built-in Divmora keys.
func Default() *Manager {
	v, err := NewValidator(DefaultKeyRing())
	if err != nil {
		panic("license: " + err.Error())
	}
	return New(v)
}
