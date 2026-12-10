package zpool

import "testing"

func TestHostExec_FSRoot(t *testing.T) {
	tests := []struct {
		name string
		h    HostExec
		want string
	}{
		{"none", HostExec{}, ""},
		{"nsenter default pid", HostExec{Mode: HostExecNsenter}, "/proc/1/root"},
		{"nsenter custom pid", HostExec{Mode: HostExecNsenter, TargetPID: 42}, "/proc/42/root"},
		{"chroot default root", HostExec{Mode: HostExecChroot}, "/host"},
		{"chroot custom root", HostExec{Mode: HostExecChroot, HostRoot: "/hostfs"}, "/hostfs"},
	}
	for _, tt := range tests {
		if got := tt.h.FSRoot(); got != tt.want {
			t.Errorf("%s: FSRoot() = %q, want %q", tt.name, got, tt.want)
		}
	}
}
