// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/model"
)

// hostRunner runs a read-only shell script on the host a node runs on and
// returns its stdout. Tests inject a fake; production uses sshHostRunner.
type hostRunner interface {
	Run(ctx context.Context, script string) (string, error)
}

// newHostRunner builds the runner for a --node-ssh target. It is a variable
// so tests never shell out.
var newHostRunner = func(target string) hostRunner { return sshHostRunner{target: target} }

// sshHostRunner uses the system ssh with BatchMode (no prompts, no password
// or key handling here), or bash on this machine for target "local".
type sshHostRunner struct{ target string }

func (r sshHostRunner) Run(ctx context.Context, script string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if r.target == "local" {
		cmd = exec.CommandContext(ctx, "bash", "-s")
	} else {
		cmd = exec.CommandContext(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "--", r.target, "bash", "-s")
	}
	cmd.Stdin = strings.NewReader(script)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// hostProbeScript prints key=value lines. It only reads /proc and /sys (the
// same facts scripts/lab-telecom-baseline.sh reads); no sudo, no writes.
const hostProbeScript = `
kv() { printf '%s=%s\n' "$1" "$2"; }
kv kernel "$(uname -r)"
kv rt "$(uname -v | grep -qi PREEMPT_RT && echo yes || echo no)"
kv cmdline "$(cat /proc/cmdline)"
kv hp1g "$(cat /sys/kernel/mm/hugepages/hugepages-1048576kB/nr_hugepages 2>/dev/null || echo 0)"
kv governor "$(cat /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor 2>/dev/null || echo none)"
kv iommu_groups "$(ls /sys/kernel/iommu_groups 2>/dev/null | wc -l)"
kv ptp "$(ls /dev/ptp* 2>/dev/null | tr '\n' ' ')"
kv isolated "$(cat /sys/devices/system/cpu/isolated 2>/dev/null)"
kv nohz_full "$(cat /sys/devices/system/cpu/nohz_full 2>/dev/null)"
`

// hostFacts is what the probe reads from one host.
type hostFacts map[string]string

func parseHostFacts(out string) (hostFacts, error) {
	f := hostFacts{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, "="); ok {
			f[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if f["kernel"] == "" {
		return nil, fmt.Errorf("probe returned no kernel version")
	}
	return f, nil
}

// cmdlineParam returns the value of the last key=value kernel parameter.
func cmdlineParam(cmdline, key string) string {
	val := ""
	for _, f := range strings.Fields(cmdline) {
		if v, ok := strings.CutPrefix(f, key+"="); ok {
			val = v
		}
	}
	return val
}

// cpuSetFromParam parses a CPU list that may begin with flags, as in
// isolcpus=managed_irq,domain,2-15 or rcu_nocbs=2-15. Unparseable lists
// return an empty set.
func cpuSetFromParam(raw string) map[uint32]bool {
	var keep []string
	for _, tok := range strings.Split(raw, ",") {
		if tok != "" && tok[0] >= '0' && tok[0] <= '9' {
			keep = append(keep, tok)
		}
	}
	set := map[uint32]bool{}
	cpus, err := model.ParseCPUList(strings.Join(keep, ","))
	if err != nil {
		return set
	}
	for _, c := range cpus {
		set[c] = true
	}
	return set
}

func unionCPUs(sets ...map[uint32]bool) map[uint32]bool {
	u := map[uint32]bool{}
	for _, s := range sets {
		for c := range s {
			u[c] = true
		}
	}
	return u
}

// uncovered lists the pinnable CPUs absent from set.
func uncovered(pinnable []uint32, set map[uint32]bool) string {
	miss := make([]string, 0, len(pinnable))
	for _, c := range pinnable {
		if !set[c] {
			miss = append(miss, fmt.Sprint(c))
		}
	}
	sort.Strings(miss)
	return strings.Join(miss, ",")
}

// telecomHostChecks reports the host-level facts the node cannot publish.
// Gaps are warnings. labels are the node's labels, for the pinnable-cpus
// comparison.
func telecomHostChecks(ctx context.Context, rep *doctorReport, node string, labels map[string]string, run hostRunner) {
	name := func(aspect string) string { return "Telecom " + node + " host: " + aspect }
	out, err := run.Run(ctx, hostProbeScript)
	var f hostFacts
	if err == nil {
		f, err = parseHostFacts(out)
	}
	if err != nil {
		rep.add(doctorCheck{Name: name("read"), Status: checkWarn, Detail: "cannot read the host: " + err.Error(),
			Hint: "--node-ssh needs a key-based (BatchMode) ssh login, or 'local' on the node itself; the host must be the one " + node + " runs on"})
		return
	}

	// CPU isolation vs the pinnable-cpus label.
	isoRaw := cmdlineParam(f["cmdline"], "isolcpus")
	nohzRaw := cmdlineParam(f["cmdline"], "nohz_full")
	rcuRaw := cmdlineParam(f["cmdline"], "rcu_nocbs")
	iso := unionCPUs(cpuSetFromParam(isoRaw), cpuSetFromParam(f["isolated"]))
	nohz := unionCPUs(cpuSetFromParam(nohzRaw), cpuSetFromParam(f["nohz_full"]))
	rcu := cpuSetFromParam(rcuRaw)
	state := fmt.Sprintf("isolcpus '%s' (isolated '%s'), nohz_full '%s', rcu_nocbs '%s'", isoRaw, f["isolated"], nohzRaw, rcuRaw)
	hint := "add isolcpus=, nohz_full= and rcu_nocbs= for the pinnable CPUs to the kernel command line and reboot (docs/guides/machine-cpu-pinning.md)"
	if len(iso) == 0 && len(nohz) == 0 {
		rep.add(doctorCheck{Name: name("CPU isolation"), Status: checkWarn, Detail: "no isolcpus or nohz_full CPUs; " + state, Hint: hint})
	} else {
		var gaps []string
		if raw, ok := labels[model.PinnableCPUsLabel]; ok {
			if pin, perr := model.ParseCPUList(raw); perr == nil && len(pin) > 0 {
				sets := []struct {
					key string
					set map[uint32]bool
				}{{"isolcpus", iso}, {"nohz_full", nohz}, {"rcu_nocbs", rcu}}
				for _, c := range sets {
					if m := uncovered(pin, c.set); m != "" {
						gaps = append(gaps, "pinnable CPUs not in "+c.key+": "+m)
					}
				}
			}
		}
		if len(gaps) > 0 {
			rep.add(doctorCheck{Name: name("CPU isolation"), Status: checkWarn, Detail: strings.Join(gaps, "; ") + "; " + state, Hint: hint})
		} else {
			rep.add(doctorCheck{Name: name("CPU isolation"), Status: checkOK, Detail: state})
		}
	}

	groups := 0
	_, _ = fmt.Sscan(f["iommu_groups"], &groups)
	if groups > 0 {
		rep.add(doctorCheck{Name: name("IOMMU"), Status: checkOK, Detail: fmt.Sprintf("enabled, %d group(s)", groups)})
	} else {
		rep.add(doctorCheck{Name: name("IOMMU"), Status: checkWarn, Detail: "no IOMMU groups; IOMMU is off",
			Hint: "enable VT-d/AMD-Vi in firmware and add intel_iommu=on or amd_iommu=on (and iommu=pt) to the kernel command line"})
	}

	hp := 0
	_, _ = fmt.Sscan(f["hp1g"], &hp)
	if hp > 0 {
		rep.add(doctorCheck{Name: name("1Gi hugepages"), Status: checkOK, Detail: fmt.Sprintf("%d reserved", hp)})
	} else {
		rep.add(doctorCheck{Name: name("1Gi hugepages"), Status: checkWarn, Detail: "none reserved",
			Hint: "default_hugepagesz=1G hugepagesz=1G hugepages=N on the kernel command line"})
	}

	if gov := f["governor"]; gov == "performance" {
		rep.add(doctorCheck{Name: name("cpufreq governor"), Status: checkOK, Detail: gov})
	} else {
		if gov == "" {
			gov = "none"
		}
		rep.add(doctorCheck{Name: name("cpufreq governor"), Status: checkWarn, Detail: "governor is '" + gov + "', not performance",
			Hint: "cpupower frequency-set -g performance, or a tuned/cpupower profile that persists it"})
	}

	rt := "no"
	if f["rt"] == "yes" {
		rt = "yes"
	}
	ptp := strings.TrimSpace(f["ptp"])
	if ptp == "" {
		ptp = "none"
	}
	rep.add(doctorCheck{Name: name("RT kernel"), Status: checkInfo,
		Detail: fmt.Sprintf("kernel %s, PREEMPT_RT: %s", f["kernel"], rt)})
	if ptp == "none" {
		rep.add(doctorCheck{Name: name("PTP"), Status: checkWarn, Detail: "no /dev/ptp* device",
			Hint: "time-sensitive workloads need a NIC with a PTP hardware clock and ptp4l; see " + telecomDoc})
	} else {
		rep.add(doctorCheck{Name: name("PTP"), Status: checkOK, Detail: ptp})
	}
}
