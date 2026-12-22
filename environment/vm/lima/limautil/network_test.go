package limautil

import "testing"

func Test_resolveReachableIPAddress(t *testing.T) {
	tests := []struct {
		name          string
		hasInterface  bool
		networkAddr   bool
		lookupIP      string
		want          string
		wantLookupRun bool
	}{
		{
			name:          "interface ready returns its address",
			hasInterface:  true,
			networkAddr:   true,
			lookupIP:      "192.168.5.2",
			want:          "192.168.5.2",
			wantLookupRun: true,
		},
		{
			name:          "interface present but address not assigned yet stays empty",
			hasInterface:  true,
			networkAddr:   true,
			lookupIP:      "",
			want:          "",
			wantLookupRun: true,
		},
		{
			name:         "network address enabled but interface not up yet is not ready",
			hasInterface: false,
			networkAddr:  true,
			want:         "",
		},
		{
			name:         "no reachable address configured falls back to loopback",
			hasInterface: false,
			networkAddr:  false,
			want:         "127.0.0.1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookupRun := false
			got := resolveReachableIPAddress(tt.hasInterface, tt.networkAddr, func() string {
				lookupRun = true
				return tt.lookupIP
			})
			if got != tt.want {
				t.Errorf("resolveReachableIPAddress() = %q, want %q", got, tt.want)
			}
			if lookupRun != tt.wantLookupRun {
				t.Errorf("lookup run = %v, want %v", lookupRun, tt.wantLookupRun)
			}
		})
	}
}
