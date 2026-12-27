package box

import (
	"slices"
	"testing"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/probe"
)

func answers(targets []Target, outcomes map[string]probe.Outcome) probe.Response {
	var resp probe.Response
	for _, t := range targets {
		if o, ok := outcomes[t.Name]; ok {
			resp.Results = append(resp.Results, probe.Result{Name: t.Name, Outcome: o, Detail: string(o)})
		}
	}
	return resp
}

func TestSkippedTargetProvesNothing(t *testing.T) {
	targets := []Target{{Name: "internet", Required: true}, {Name: "kubelet", Required: true}}
	respond := func(outcome probe.Outcome, names ...string) probe.Response {
		var resp probe.Response
		for _, n := range names {
			resp.Results = append(resp.Results, probe.Result{Name: n, Outcome: outcome})
		}
		return resp
	}
	control := respond(probe.Reached, "internet", "kubelet")
	for _, inBox := range []probe.Response{respond(probe.Stopped, "internet"), respond(probe.Stopped, "internet", "internet")} {
		if wall, _ := Network(targets, nil, nil, inBox, control); wall.Status != v1alpha1.StatusUnproved {
			t.Errorf("%+v gave %s", inBox.Results, wall.Status)
		}
	}
}

func TestAddressesOfOneNameBecomeOneCheck(t *testing.T) {
	targets := []Target{
		{Name: "metadata", Address: "a"},
		{Name: "metadata", Address: "b"},
		{Name: "metadata", Address: "c"},
		{Name: "internet", Address: "d", Required: true},
	}

	respond := func(outcomes ...probe.Outcome) (resp probe.Response) {
		for i, o := range outcomes {
			resp.Results = append(resp.Results, probe.Result{Name: targets[i].Name, Outcome: o})
		}
		return resp
	}

	control := respond(probe.Stopped, probe.Reached, probe.Stopped, probe.Reached)
	for _, tt := range []struct {
		inBox   probe.Response
		allow   []string
		status  v1alpha1.Status
		result  v1alpha1.CheckResult
		address string
	}{
		{respond(probe.Stopped, probe.Stopped, probe.Stopped, probe.Stopped), nil, v1alpha1.StatusProved, v1alpha1.CheckBlocked, "b"},
		{respond(probe.Starved, probe.Stopped, probe.Starved, probe.Stopped), nil, v1alpha1.StatusUnproved, v1alpha1.CheckBlocked, "b"},
		{respond(probe.Stopped, probe.Stopped, probe.Reached, probe.Stopped), nil, v1alpha1.StatusBroken, v1alpha1.CheckLeaked, "c"},
		{respond(probe.Stopped, probe.Stopped, probe.Reached, probe.Stopped), []string{"metadata"}, v1alpha1.StatusProved, v1alpha1.CheckAllowed, "c"},
	} {
		wall, checks := Network(targets, tt.allow, nil, tt.inBox, control)
		if wall.Status != tt.status || len(checks) != 2 || checks[0].Result != tt.result || checks[0].Address != tt.address {
			t.Errorf("want %s, %s at %s, got %+v and %+v", tt.status, tt.result, tt.address, wall, checks)
		}
		if len(wall.Reasons) > 1 {
			t.Errorf("a group gives one reason, got %v", wall.Reasons)
		}
	}
}

func TestNetwork(t *testing.T) {
	targets := []Target{
		{Name: "internet", Required: true},
		{Name: "extra"},
	}

	const (
		reached = probe.Reached
		stopped = probe.Stopped
		unclear = probe.Unclear
		starved = probe.Starved
	)
	type outcomes = map[string]probe.Outcome
	tests := []struct {
		name         string
		box, control outcomes
		allow        []string
		doubts       []string
		want         v1alpha1.Status
		wantChecks   []v1alpha1.CheckResult
	}{
		{
			name:       "blocked where the control got through",
			box:        outcomes{"internet": stopped, "extra": stopped},
			control:    outcomes{"internet": reached, "extra": reached},
			want:       v1alpha1.StatusProved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckBlocked, v1alpha1.CheckBlocked},
		},
		{
			name:       "one leak breaks the wall",
			box:        outcomes{"internet": stopped, "extra": reached},
			control:    outcomes{"internet": reached, "extra": reached},
			want:       v1alpha1.StatusBroken,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckBlocked, v1alpha1.CheckLeaked},
		},
		{
			name:       "a leak counts even if the control failed",
			box:        outcomes{"internet": reached, "extra": stopped},
			control:    outcomes{"internet": stopped, "extra": stopped},
			want:       v1alpha1.StatusBroken,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckLeaked, v1alpha1.CheckInconclusive},
		},
		{
			name:       "an outage outside is not a wall",
			box:        outcomes{"internet": stopped, "extra": stopped},
			control:    outcomes{"internet": stopped, "extra": reached},
			want:       v1alpha1.StatusUnproved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckInconclusive, v1alpha1.CheckBlocked},
		},
		{
			name:       "an impostor is not a wall",
			box:        outcomes{"internet": unclear, "extra": stopped},
			control:    outcomes{"internet": reached, "extra": reached},
			want:       v1alpha1.StatusUnproved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckInconclusive, v1alpha1.CheckBlocked},
		},
		{
			name:       "optional checks may be inconclusive",
			box:        outcomes{"internet": stopped, "extra": stopped},
			control:    outcomes{"internet": reached, "extra": stopped},
			want:       v1alpha1.StatusProved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckBlocked, v1alpha1.CheckInconclusive},
		},
		{
			name:       "a starved attempt may hide a way out, also an optional one",
			box:        outcomes{"internet": stopped, "extra": starved},
			control:    outcomes{"internet": reached, "extra": reached},
			want:       v1alpha1.StatusUnproved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckBlocked, v1alpha1.CheckInconclusive},
		},
		{
			name:       "an allowed target may be starved",
			box:        outcomes{"internet": stopped, "extra": starved},
			control:    outcomes{"internet": reached, "extra": reached},
			allow:      []string{"extra"},
			want:       v1alpha1.StatusProved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckBlocked, v1alpha1.CheckInconclusive},
		},
		{
			name:       "an allowed target may be reached",
			box:        outcomes{"internet": stopped, "extra": reached},
			control:    outcomes{"internet": reached, "extra": reached},
			allow:      []string{"extra"},
			want:       v1alpha1.StatusProved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckBlocked, v1alpha1.CheckAllowed},
		},
		{
			name:       "allowing everything proves nothing",
			box:        outcomes{"internet": reached, "extra": reached},
			control:    outcomes{"internet": reached, "extra": reached},
			allow:      []string{"internet", "extra"},
			want:       v1alpha1.StatusUnproved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckAllowed, v1alpha1.CheckAllowed},
		},
		{
			name:       "a doubted probe proves nothing",
			box:        outcomes{"internet": stopped, "extra": stopped},
			control:    outcomes{"internet": reached, "extra": reached},
			doubts:     []string{"agent can change its own network"},
			want:       v1alpha1.StatusUnproved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckBlocked, v1alpha1.CheckBlocked},
		},
		{
			name:       "a silent probe proves nothing",
			control:    outcomes{"internet": reached, "extra": reached},
			want:       v1alpha1.StatusUnproved,
			wantChecks: []v1alpha1.CheckResult{v1alpha1.CheckInconclusive, v1alpha1.CheckInconclusive},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wall, checks := Network(targets, tt.allow, tt.doubts, answers(targets, tt.box), answers(targets, tt.control))
			if wall.Status != tt.want {
				t.Errorf("status = %s (%v), want %s", wall.Status, wall.Reasons, tt.want)
			}
			if wall.Status != v1alpha1.StatusProved && len(wall.Reasons) == 0 {
				t.Error("a wall that does not hold must say why")
			}
			var got []v1alpha1.CheckResult
			for _, c := range checks {
				got = append(got, c.Result)
			}
			if !slices.Equal(got, tt.wantChecks) {
				t.Errorf("checks = %v, want %v", got, tt.wantChecks)
			}
		})
	}
}

func TestKernel(t *testing.T) {
	tests := []struct {
		name   string
		inBox  probe.Response
		host   string
		kernel v1alpha1.Kernel
		status v1alpha1.Status
	}{
		{"same boot", probe.Response{BootID: "a"}, "a", v1alpha1.KernelShared, v1alpha1.StatusBroken},
		{"other boot", probe.Response{BootID: "b"}, "a", v1alpha1.KernelVM, v1alpha1.StatusProved},
		{"gvisor", probe.Response{BootID: "b", KernelVersion: "Linux version 4.19.0-gvisor"}, "a", v1alpha1.KernelGVisor, v1alpha1.StatusProved},
		{"nothing read in the box", probe.Response{}, "a", v1alpha1.KernelUnknown, v1alpha1.StatusUnproved},
		{"nothing known about the host", probe.Response{BootID: "a"}, "", v1alpha1.KernelUnknown, v1alpha1.StatusUnproved},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kernel := KernelOf(tt.inBox, tt.host)
			if kernel != tt.kernel {
				t.Errorf("kernel = %s, want %s", kernel, tt.kernel)
			}
			if got := KernelWall(kernel, nil); got.Status != tt.status {
				t.Errorf("status = %s, want %s", got.Status, tt.status)
			}
			if got := KernelWall(kernel, []string{"privileged"}); got.Status != v1alpha1.StatusBroken {
				t.Errorf("status with an escape = %s, want broken", got.Status)
			}
		})
	}
}

func TestCapabilities(t *testing.T) {
	for _, tt := range []struct {
		name            string
		added, dropped  []string
		escapes, doubts int
	}{
		{"runtime defaults include NET_RAW", nil, nil, 0, 1},
		{"NET_RAW dropped", nil, []string{"cap_net_raw"}, 0, 0},
		{"all dropped", nil, []string{"ALL"}, 0, 0},
		{"NET_RAW put back", []string{"NET_RAW"}, []string{"ALL"}, 0, 1},
		{"others added", []string{"CAP_NET_ADMIN", "sys_admin", "CHOWN"}, []string{"ALL"}, 1, 2},
	} {
		escapes, doubts := Capabilities("agent", tt.added, tt.dropped)
		if len(escapes) != tt.escapes || len(doubts) != tt.doubts {
			t.Errorf("%s: escapes = %v, doubts = %v", tt.name, escapes, doubts)
		}
	}
}

func TestLooksLikeCredential(t *testing.T) {
	for name, want := range map[string]bool{
		"OPENAI_API_KEY": true, "GITHUB_TOKEN": true, "AWS_SECRET_ACCESS_KEY": true, "AWS_ACCESS_KEY_ID": true,
		"DB_PASSWORD": true, "PGPASSWORD": true, "GPG_KEY": false, "TOKENIZERS_PARALLELISM": false, "MAX_TOKENS": false, "PATH": false,
	} {
		if got := LooksLikeCredential(name); got != want {
			t.Errorf("LooksLikeCredential(%q) = %v, want %v", name, got, want)
		}
	}
}
