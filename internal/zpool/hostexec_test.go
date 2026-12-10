package zpool

import (
	"strings"
	"testing"
)

func TestHostExec_FSRoot(t *testing.T) {
	tests := []struct {
		name string
		h    HostExec
		want string
	}{
		{"none", HostExec{}, ""},
		{"nsenter default pid", HostExec{Mode: HostExecNsenter}, "/proc/1/root"},
		{"nsenter custom pid", HostExec{Mode: HostExecNsenter, TargetPID: 42}, "/proc/42/root"},
	}
	for _, tt := range tests {
		if got := tt.h.FSRoot(); got != tt.want {
			t.Errorf("%s: FSRoot() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestHostExec_Validate(t *testing.T) {
	for _, mode := range []string{"", "none", HostExecNsenter} {
		if err := (HostExec{Mode: mode}).Validate(); err != nil {
			t.Errorf("mode %q: unexpected error %v", mode, err)
		}
	}
	if err := (HostExec{Mode: "chroot"}).Validate(); err == nil || !strings.Contains(err.Error(), "removed") {
		t.Errorf("chroot: want a 'removed' error, got %v", err)
	}
	if err := (HostExec{Mode: "bogus"}).Validate(); err == nil {
		t.Error("unknown mode: want error")
	}
}
