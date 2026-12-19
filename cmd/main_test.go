package main

import "testing"

func TestValidateOptionalURL(t *testing.T) {
	for _, valid := range []string{"", "http://dashboard.example.com", "https://api.example.com:6443/path"} {
		if err := validateOptionalURL("TEST_URL", valid); err != nil {
			t.Errorf("validateOptionalURL(%q) error = %v", valid, err)
		}
	}
	for _, invalid := range []string{"javascript:alert(1)", "example.com", "https://", "ftp://example.com"} {
		if err := validateOptionalURL("TEST_URL", invalid); err == nil {
			t.Errorf("validateOptionalURL(%q) returned nil error", invalid)
		}
	}
}
