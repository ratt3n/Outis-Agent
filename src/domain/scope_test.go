package domain

import "testing"

func TestScopeAllowsExactHostOnly(t *testing.T) {
	scope, err := NewScope("App.Example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}

	allowed := []string{
		"https://app.example.com/",
		"http://APP.EXAMPLE.COM/login?next=1",
	}
	for _, raw := range allowed {
		if err := scope.AllowsURL(raw); err != nil {
			t.Errorf("AllowsURL(%q): %v", raw, err)
		}
	}

	rejected := []string{
		"https://api.app.example.com/",
		"https://example.com/",
		"https://app.example.com.evil.test/",
		"https://user:password@app.example.com/",
		"not a url",
	}
	for _, raw := range rejected {
		if err := scope.AllowsURL(raw); err == nil {
			t.Errorf("AllowsURL(%q) unexpectedly succeeded", raw)
		}
	}
}

func TestNewScopeRejectsEmptyHost(t *testing.T) {
	if _, err := NewScope(" "); err == nil {
		t.Fatal("NewScope(empty) unexpectedly succeeded")
	}
}

func TestNewScopeRejectsWildcardAndURLLikeValues(t *testing.T) {
	for _, value := range []string{"*.example.com", "https://app.example.com", "app.example.com/path", "user@app.example.com"} {
		if _, err := NewScope(value); err == nil {
			t.Fatalf("NewScope(%q) unexpectedly succeeded", value)
		}
	}
}
