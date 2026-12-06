package client

import "testing"

func TestNewDbcClientRejectsBadURL(t *testing.T) {
	for _, u := range []string{"", "localhost:8899", "ws://127.0.0.1:8900", "http://", "://x"} {
		if _, err := NewDbcClient(u); err == nil {
			t.Errorf("NewDbcClient(%q) succeeded, want error", u)
		}
	}
	if _, err := NewDbcClient("http://127.0.0.1:8899"); err != nil {
		t.Errorf("NewDbcClient(local): %v", err)
	}
}
