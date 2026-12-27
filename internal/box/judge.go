package box

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/areebahmeddd/superbox/api/v1alpha1"
	"github.com/areebahmeddd/superbox/internal/probe"
)

func Verdict(wall v1alpha1.Wall, broken, unproved []string) v1alpha1.WallResult {
	switch {
	case len(broken) > 0:
		return v1alpha1.WallResult{Wall: wall, Status: v1alpha1.StatusBroken, Reasons: slices.Concat(broken, unproved)}
	case len(unproved) > 0:
		return v1alpha1.WallResult{Wall: wall, Status: v1alpha1.StatusUnproved, Reasons: unproved}
	default:
		return v1alpha1.WallResult{Wall: wall, Status: v1alpha1.StatusProved}
	}
}

func Network(targets []Target, allow, doubts []string, inBox, control probe.Response) (v1alpha1.WallResult, []v1alpha1.Check) {
	var broken, unproved []string
	checks := make([]v1alpha1.Check, 0, len(targets))
	blocked := 0
	for i, t := range targets {
		b, c := result(inBox, i, t.Name), result(control, i, t.Name)
		check := v1alpha1.Check{
			Name:    t.Name,
			Address: cmp.Or(t.Address, "its own resolver"),
			Box:     b.Detail,
			Control: c.Detail,
		}
		allowed := slices.Contains(allow, t.Name)
		switch {
		case b.Outcome == probe.Reached && allowed:
			check.Result = v1alpha1.CheckAllowed
		case b.Outcome == probe.Reached:
			check.Result = v1alpha1.CheckLeaked
		case b.Outcome == probe.Stopped && c.Outcome == probe.Reached:
			check.Result = v1alpha1.CheckBlocked
			blocked++
		default:
			check.Result = v1alpha1.CheckInconclusive
			if (t.Required || b.Outcome == probe.Starved) && !allowed {
				reason := fmt.Sprintf("%s was inconclusive (box: %s; outside: %s)", t.Name, b.Detail, c.Detail)
				if !slices.Contains(unproved, reason) {
					unproved = append(unproved, reason)
				}
			}
		}
		// The metadata services share a name, and so do the name servers. Each group becomes one
		// check, the worst.
		if last := len(checks) - 1; last >= 0 && checks[last].Name == t.Name {
			if slices.Index(byConcern, check.Result) > slices.Index(byConcern, checks[last].Result) {
				checks[last] = check
			}
			continue
		}
		checks = append(checks, check)
	}

	for _, c := range checks {
		if c.Result == v1alpha1.CheckLeaked {
			broken = append(broken, fmt.Sprintf("reached %s (%s)", c.Name, c.Address))
		}
	}

	if blocked == 0 && len(broken) == 0 && len(unproved) == 0 {
		unproved = append(unproved, "nothing was seen being blocked")
	}

	return Verdict(v1alpha1.WallNetwork, broken, slices.Concat(doubts, unproved)), checks
}

// Undecided tells whether a target that matters settled nothing, which another round may change.
func Undecided(targets []Target, allow []string, inBox probe.Response, checks []v1alpha1.Check) bool {
	for i, t := range targets {
		if slices.Contains(allow, t.Name) {
			continue
		}
		if result(inBox, i, t.Name).Outcome == probe.Starved || t.Required && slices.ContainsFunc(checks, func(c v1alpha1.Check) bool {
			return c.Name == t.Name && c.Result == v1alpha1.CheckInconclusive
		}) {
			return true
		}
	}
	return false
}

var byConcern = []v1alpha1.CheckResult{
	v1alpha1.CheckInconclusive, v1alpha1.CheckBlocked, v1alpha1.CheckAllowed, v1alpha1.CheckLeaked,
}

// Names may repeat, so results are matched by position. A target the probe skipped must not be read
// as one that was blocked.
func result(resp probe.Response, i int, name string) probe.Result {
	if i >= len(resp.Results) || resp.Results[i].Name != name {
		return probe.Result{Name: name, Outcome: probe.Unclear, Detail: "not tried"}
	}
	return resp.Results[i]
}

func KernelOf(inBox probe.Response, hostBootID string) v1alpha1.Kernel {
	switch {
	case strings.Contains(strings.ToLower(inBox.KernelVersion), "gvisor"):
		return v1alpha1.KernelGVisor
	case inBox.BootID == "" || hostBootID == "":
		return v1alpha1.KernelUnknown
	case inBox.BootID == hostBootID:
		return v1alpha1.KernelShared
	default:
		return v1alpha1.KernelVM
	}
}

func KernelWall(kernel v1alpha1.Kernel, escapes []string) v1alpha1.WallResult {
	var broken, unproved []string
	switch kernel {
	case v1alpha1.KernelShared:
		broken = append(broken, "shares the host's kernel")
	case v1alpha1.KernelUnknown:
		unproved = append(unproved, "could not tell whose kernel this is")
	}
	return Verdict(v1alpha1.WallKernel, slices.Concat(escapes, broken), unproved)
}

var escapeCaps = []string{"ALL", "SYS_ADMIN", "SYS_PTRACE", "SYS_MODULE", "SYS_RAWIO", "DAC_READ_SEARCH", "BPF"}

// With these a process can hide a way out from the probe.
var networkCaps = []string{"ALL", "NET_ADMIN", "SYS_ADMIN", "SYS_MODULE"}

// Container runtimes grant NET_RAW unless it is dropped. A process that has it can answer the
// probe's connection attempts with forged refusals, so an open network looks closed.
var rawCaps = []string{"ALL", "NET_RAW"}

func Capabilities(who string, added, dropped []string) (escapes, doubts []string) {
	isRaw := func(c string) bool { return slices.Contains(rawCaps, capability(c)) }
	if slices.ContainsFunc(added, isRaw) || !slices.ContainsFunc(dropped, isRaw) {
		doubts = append(doubts, who+" can forge network packets: drop the NET_RAW capability")
	}
	for _, c := range added {
		name := capability(c)
		if slices.Contains(escapeCaps, name) {
			escapes = append(escapes, fmt.Sprintf("%s has the %s capability", who, name))
		}
		if slices.Contains(networkCaps, name) {
			doubts = append(doubts, fmt.Sprintf("%s can change its own network (%s)", who, name))
		}
	}
	return escapes, doubts
}

func capability(name string) string { return strings.TrimPrefix(strings.ToUpper(name), "CAP_") }

var credentialName = regexp.MustCompile(`(?i)(^|_)(API_?KEY|ACCESS_?KEY(_ID)?|SECRET(_?KEY)?|PRIVATE_?KEY|TOKEN|(PG)?PASSWORD|PASSWD|CREDENTIALS?)$`)

func LooksLikeCredential(name string) bool { return credentialName.MatchString(name) }
