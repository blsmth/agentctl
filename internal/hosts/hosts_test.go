package hosts

import (
	"strings"
	"testing"
)

func TestValidateName(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"homelab", true},
		{"h", true},
		{"build-box-2", true},
		{"a" + strings.Repeat("b", 30), true},
		{"a" + strings.Repeat("b", 31), false},
		{"local", false},
		{"", false},
		{"Homelab", false},
		{"2box", false},
		{"-box", false},
		{"box_1", false},
		{"box.lan", false},
		{"../x", false},
		{"box:1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ValidateName(tt.name); (err == nil) != tt.ok {
				t.Errorf("ValidateName(%q) = %v, want ok %v", tt.name, err, tt.ok)
			}
		})
	}
}

func TestNormalizeURL(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"https://homelab.local:8443", "https://homelab.local:8443"},
		{"https://homelab.local:8443/", "https://homelab.local:8443"},
		{" https://10.0.0.5:8443 ", "https://10.0.0.5:8443"},
		{"https://[fd00::1]:8443", "https://[fd00::1]:8443"},
		{"http://homelab.local:8443", ""},
		{"homelab.local:8443", ""},
		{"https://", ""},
		{"https://u:p@homelab.local", ""},
		{"https://homelab.local/v1", ""},
		{"https://homelab.local/?x=1", ""},
		{"https://homelab.local/#x", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := NormalizeURL(tt.in)
			if tt.want == "" {
				if err == nil {
					t.Fatalf("NormalizeURL(%q) = %q, want an error", tt.in, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("NormalizeURL(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestNormalizeFingerprint(t *testing.T) {
	const canon = "AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89"
	plain := strings.ReplaceAll(canon, ":", "")
	tests := []struct {
		in   string
		want string
	}{
		{canon, canon},
		{strings.ToLower(canon), canon},
		{plain, canon},
		{"sha256:" + plain, canon},
		{"SHA256:" + canon, canon},
		{"  " + canon + "\n", canon},
		{canon[:len(canon)-3], ""},
		{canon + ":00", ""},
		{"zz" + plain[2:], ""},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := NormalizeFingerprint(tt.in)
			if tt.want == "" {
				if err == nil {
					t.Fatalf("NormalizeFingerprint(%q) = %q, want an error", tt.in, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("NormalizeFingerprint(%q) = %q, %v", tt.in, got, err)
			}
		})
	}
}

func TestParseRef(t *testing.T) {
	configured := []string{"homelab", "build"}
	tests := []struct {
		in       string
		host     string
		ref      string
		isRemote bool
	}{
		{"homelab:@12", "homelab", "@12", true},
		{"homelab:a3f9", "homelab", "a3f9", true},
		{"build:agentctl-x:@3", "build", "agentctl-x:@3", true},
		{"@12", "", "@12", false},
		{"a3f9", "", "a3f9", false},
		// A tmux session prefix is not a host unless one is configured
		// under that name.
		{"agentctl-x:@3", "", "agentctl-x:@3", false},
		{"homelab:", "", "homelab:", false},
		{":@12", "", ":@12", false},
		{"Homelab:@12", "", "Homelab:@12", false},
		{"", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			host, ref, ok := ParseRef(tt.in, configured)
			if host != tt.host || ref != tt.ref || ok != tt.isRemote {
				t.Errorf("ParseRef(%q) = %q, %q, %v; want %q, %q, %v", tt.in, host, ref, ok, tt.host, tt.ref, tt.isRemote)
			}
		})
	}
}
