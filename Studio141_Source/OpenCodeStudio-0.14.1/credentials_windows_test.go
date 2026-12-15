//go:build windows

package main

import "testing"

func TestWindowsDPAPIRoundTrip(t *testing.T) {
	codec := platformKeyCodec()
	secret := "test-credential-only"
	scope := "test-scope"
	blob, e := codec.seal(secret, scope)
	if e != nil || blob == secret {
		t.Fatal("seal failed", e)
	}
	p, e := codec.open(blob, scope)
	if e != nil || p != secret {
		t.Fatal("unseal failed", e)
	}
	if _, e = codec.open(blob, "other-scope"); e == nil {
		t.Fatal("scope mismatch should fail")
	}
}
