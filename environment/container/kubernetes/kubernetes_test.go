package kubernetes

import (
	"testing"

	"github.com/abiosoft/colima/config"
	"github.com/abiosoft/colima/environment"
)

func Test_kubernetesConfigEqual(t *testing.T) {
	tests := []struct {
		name    string
		stored  config.Kubernetes
		desired config.Kubernetes
		want    bool
	}{
		{
			name:    "identical",
			stored:  config.Kubernetes{Version: "v1.35.0+k3s1", K3sArgs: []string{"--disable=traefik"}, Port: 6443},
			desired: config.Kubernetes{Version: "v1.35.0+k3s1", K3sArgs: []string{"--disable=traefik"}, Port: 6443},
			want:    true,
		},
		{
			name:    "version changed",
			stored:  config.Kubernetes{Version: "v1.35.0+k3s1"},
			desired: config.Kubernetes{Version: "v1.36.0+k3s1"},
			want:    false,
		},
		{
			name:    "args changed",
			stored:  config.Kubernetes{Version: "v1.35.0+k3s1"},
			desired: config.Kubernetes{Version: "v1.35.0+k3s1", K3sArgs: []string{"--disable=traefik"}},
			want:    false,
		},
		{
			name:    "explicit port changed",
			stored:  config.Kubernetes{Version: "v1.35.0+k3s1", Port: 6443},
			desired: config.Kubernetes{Version: "v1.35.0+k3s1", Port: 6444},
			want:    false,
		},
		{
			name:    "unspecified port keeps stored port",
			stored:  config.Kubernetes{Version: "v1.35.0+k3s1", Port: 6443},
			desired: config.Kubernetes{Version: "v1.35.0+k3s1"},
			want:    true,
		},
		{
			name:    "empty versions mean default",
			stored:  config.Kubernetes{},
			desired: config.Kubernetes{Version: DefaultVersion},
			want:    true,
		},
		{
			name:    "nil and empty args are equal",
			stored:  config.Kubernetes{Version: "v1.35.0+k3s1", K3sArgs: []string{}},
			desired: config.Kubernetes{Version: "v1.35.0+k3s1"},
			want:    true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := kubernetesConfigEqual(tt.stored, tt.desired); got != tt.want {
				t.Errorf("kubernetesConfigEqual(%+v, %+v) = %v, want %v", tt.stored, tt.desired, got, tt.want)
			}
		})
	}
}

type fakeGuest struct {
	environment.GuestActions
	store map[string]string
}

func (f *fakeGuest) Get(key string) string { return f.store[key] }

func (f *fakeGuest) Set(key, value string) error {
	f.store[key] = value
	return nil
}

func Test_getPortNumber(t *testing.T) {
	// explicit port wins over the previously stored one and is persisted
	guest := &fakeGuest{store: map[string]string{listenPortKey: "6443"}}
	port, err := getPortNumber(guest, 6444)
	if err != nil {
		t.Fatal(err)
	}
	if port != 6444 {
		t.Errorf("getPortNumber with explicit port = %d, want 6444", port)
	}
	if guest.store[listenPortKey] != "6444" {
		t.Errorf("stored port = %q, want %q", guest.store[listenPortKey], "6444")
	}

	// unspecified port reuses the stored one
	port, err = getPortNumber(guest, 0)
	if err != nil {
		t.Fatal(err)
	}
	if port != 6444 {
		t.Errorf("getPortNumber without explicit port = %d, want stored 6444", port)
	}
}
