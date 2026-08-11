package main

import "testing"

func TestValidateListenAddressRequiresLoopback(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8080", "[::1]:8080", "localhost:8080"} {
		if err := validateListenAddress(address); err != nil {
			t.Errorf("validateListenAddress(%q) = %v, want nil", address, err)
		}
	}
	for _, address := range []string{"0.0.0.0:8080", "192.0.2.10:8080", "bad-address"} {
		if err := validateListenAddress(address); err == nil {
			t.Errorf("validateListenAddress(%q) unexpectedly succeeded", address)
		}
	}
}
