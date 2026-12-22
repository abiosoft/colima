package cmd

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/abiosoft/colima/config"
)

func Test_mountsFromFlag(t *testing.T) {
	tests := []struct {
		mounts []string
		want   []config.Mount
	}{
		{
			mounts: []string{
				"~:w",
			},
			want: []config.Mount{
				{Location: "~", Writable: true},
			},
		},
		{
			mounts: []string{
				"~:W",
			},
			want: []config.Mount{
				{Location: "~", Writable: true},
			},
		},
		{
			mounts: []string{
				"~",
			},
			want: []config.Mount{
				{Location: "~"},
			},
		},
		{
			mounts: []string{
				"/home/users", "/home/another:w", "/tmp",
			},
			want: []config.Mount{
				{Location: "/home/users"},
				{Location: "/home/another", Writable: true},
				{Location: "/tmp"},
			},
		},
		{
			mounts: []string{
				"/home/users:/home/users", "/home/another:w", "/tmp:/users/tmp", "/tmp:/users/tmp:w",
			},
			want: []config.Mount{
				{Location: "/home/users", MountPoint: "/home/users"},
				{Location: "/home/another", Writable: true},
				{Location: "/tmp", MountPoint: "/users/tmp"},
				{Location: "/tmp", MountPoint: "/users/tmp", Writable: true},
			},
		},
		{
			mounts: []string{
				"/home/users:/home/users:W",
			},
			want: []config.Mount{
				{Location: "/home/users", MountPoint: "/home/users", Writable: true},
			},
		},
		{
			mounts: []string{
				"none",
			},
			want: nil,
		},
	}
	for i, tt := range tests {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			if got := mountsFromFlag(tt.mounts); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("mountsFromFlag() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func Test_withRegistryMirrors(t *testing.T) {
	tests := []struct {
		name    string
		docker  map[string]any
		mirrors []string
		want    map[string]any
	}{
		{
			name:    "nil map",
			docker:  nil,
			mirrors: []string{"https://mirror.gcr.io"},
			want: map[string]any{
				"registry-mirrors": []string{"https://mirror.gcr.io"},
			},
		},
		{
			name:    "existing keys preserved",
			docker:  map[string]any{"insecure-registries": []string{"host.docker.internal:5000"}},
			mirrors: []string{"https://mirror.gcr.io"},
			want: map[string]any{
				"insecure-registries": []string{"host.docker.internal:5000"},
				"registry-mirrors":    []string{"https://mirror.gcr.io"},
			},
		},
		{
			name:    "existing mirrors replaced",
			docker:  map[string]any{"registry-mirrors": []string{"https://old.mirror"}},
			mirrors: []string{"https://new.mirror"},
			want: map[string]any{
				"registry-mirrors": []string{"https://new.mirror"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := withRegistryMirrors(tt.docker, tt.mirrors); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("withRegistryMirrors() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func Test_dnsHostsFromFlag(t *testing.T) {
	tests := []struct {
		name  string
		hosts []string
		want  map[string]string
	}{
		{
			name:  "single valid entry",
			hosts: []string{"host.docker.internal=192.168.5.1"},
			want:  map[string]string{"host.docker.internal": "192.168.5.1"},
		},
		{
			name:  "multiple valid entries",
			hosts: []string{"a.com=1.2.3.4", "b.com=10.0.0.1"},
			want:  map[string]string{"a.com": "1.2.3.4", "b.com": "10.0.0.1"},
		},
		{
			name:  "whitespace around equals is trimmed",
			hosts: []string{"myhost = 192.168.1.1"},
			want:  map[string]string{"myhost": "192.168.1.1"},
		},
		{
			name:  "no equals separator is skipped",
			hosts: []string{"no-separator-here"},
			want:  map[string]string{},
		},
		{
			name:  "empty key is skipped",
			hosts: []string{"=192.168.1.1"},
			want:  map[string]string{},
		},
		{
			name:  "empty value is skipped",
			hosts: []string{"myhost="},
			want:  map[string]string{},
		},
		{
			name:  "whitespace-only key is skipped",
			hosts: []string{"   =192.168.1.1"},
			want:  map[string]string{},
		},
		{
			name:  "whitespace-only value is skipped",
			hosts: []string{"myhost=   "},
			want:  map[string]string{},
		},
		{
			name:  "valid mixed with invalid",
			hosts: []string{"good=1.2.3.4", "bad=", "=alsoBad", "spacey = 5.6.7.8"},
			want:  map[string]string{"good": "1.2.3.4", "spacey": "5.6.7.8"},
		},
		{
			name:  "empty input slice",
			hosts: []string{},
			want:  map[string]string{},
		},
		{
			name:  "nil input slice",
			hosts: nil,
			want:  map[string]string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := dnsHostsFromFlag(tt.hosts)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("dnsHostsFromFlag() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func Test_applySavedConfig(t *testing.T) {
	defaults := config.Config{
		CPU:     defaultCPU,
		Disk:    defaultDisk,
		Memory:  defaultMemory,
		Arch:    "aarch64",
		Runtime: "docker",
	}
	noneChanged := func(string) bool { return false }

	t.Run("minimal saved config keeps flag defaults", func(t *testing.T) {
		conf := defaults
		applySavedConfig(&conf, config.Config{Runtime: "docker"}, noneChanged)
		if !reflect.DeepEqual(conf, defaults) {
			t.Errorf("applySavedConfig() = %+v, want defaults %+v", conf, defaults)
		}
	})

	t.Run("saved values including disk image are merged", func(t *testing.T) {
		conf := defaults
		saved := config.Config{
			CPU:       4,
			Disk:      60,
			Memory:    8,
			Arch:      "x86_64",
			Runtime:   "containerd",
			DiskImage: "/path/to/image.qcow2",
		}
		applySavedConfig(&conf, saved, noneChanged)
		if !reflect.DeepEqual(conf, saved) {
			t.Errorf("applySavedConfig() = %+v, want %+v", conf, saved)
		}
	})

	t.Run("changed flags win over saved values", func(t *testing.T) {
		conf := defaults
		conf.Disk = 200
		conf.DiskImage = "/flag/image.qcow2"
		saved := config.Config{Disk: 60, DiskImage: "/saved/image.qcow2"}
		applySavedConfig(&conf, saved, func(name string) bool {
			return name == "disk" || name == "disk-image"
		})
		if conf.Disk != 200 || conf.DiskImage != "/flag/image.qcow2" {
			t.Errorf("applySavedConfig() = %+v, want flag values kept", conf)
		}
	})
}
