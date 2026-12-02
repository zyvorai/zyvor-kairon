// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type fakeHost struct {
	out string
	err error
}

func (f fakeHost) Run(_ context.Context, script string) (string, error) {
	if !strings.Contains(script, "/proc/cmdline") {
		return "", errors.New("unexpected script")
	}
	return f.out, f.err
}

const tunedHost = `kernel=6.8.0-rt
rt=yes
cmdline=BOOT_IMAGE=/vmlinuz intel_iommu=on isolcpus=managed_irq,domain,2-15 nohz_full=2-15 rcu_nocbs=2-15
hp1g=8
governor=performance
iommu_groups=42
ptp=/dev/ptp0 /dev/ptp1
isolated=2-15
nohz_full=2-15
`

func hostStatuses(rep doctorReport) map[string]checkStatus {
	m := map[string]checkStatus{}
	for _, c := range rep.Checks {
		m[strings.TrimPrefix(c.Name, "Telecom w1 host: ")] = c.Status
	}
	return m
}

func TestTelecomHostChecks(t *testing.T) {
	labels := fakeTelecomNode("w1", "2-15", true).Metadata.Labels
	t.Run("tuned host", func(t *testing.T) {
		var rep doctorReport
		telecomHostChecks(context.Background(), &rep, "w1", labels, fakeHost{out: tunedHost})
		if rep.Warn != 0 || rep.Fail != 0 || rep.OK != 5 || rep.Info != 1 {
			t.Fatalf("%+v", rep)
		}
	})
	t.Run("untuned host", func(t *testing.T) {
		var rep doctorReport
		out := "kernel=5.15.0\nrt=no\ncmdline=BOOT_IMAGE=/vmlinuz ro\nhp1g=0\ngovernor=powersave\niommu_groups=0\nptp=\nisolated=\nnohz_full=\n"
		telecomHostChecks(context.Background(), &rep, "w1", labels, fakeHost{out: out})
		got := hostStatuses(rep)
		for _, a := range []string{"CPU isolation", "IOMMU", "1Gi hugepages", "cpufreq governor", "PTP"} {
			if got[a] != checkWarn {
				t.Errorf("%s: %v", a, got[a])
			}
		}
		if rep.Fail != 0 {
			t.Fatalf("gaps must only warn: %+v", rep)
		}
	})
	t.Run("pinnable CPUs outside isolation", func(t *testing.T) {
		var rep doctorReport
		out := strings.Replace(tunedHost, "rcu_nocbs=2-15", "rcu_nocbs=4-15", 1)
		out = strings.Replace(out, "isolated=2-15", "isolated=2-7", 1)
		out = strings.Replace(out, "isolcpus=managed_irq,domain,2-15", "isolcpus=2-7", 1)
		telecomHostChecks(context.Background(), &rep, "w1", labels, fakeHost{out: out})
		var detail string
		for _, c := range rep.Checks {
			if strings.HasSuffix(c.Name, "CPU isolation") {
				detail = c.Detail
				if c.Status != checkWarn {
					t.Fatalf("%+v", c)
				}
			}
		}
		for _, want := range []string{"not in isolcpus: 10,11,12,13,14,15", "not in rcu_nocbs: 2,3"} {
			if !strings.Contains(detail, want) {
				t.Errorf("missing %q in %s", want, detail)
			}
		}
	})
	t.Run("unreadable host", func(t *testing.T) {
		var rep doctorReport
		telecomHostChecks(context.Background(), &rep, "w1", labels, fakeHost{err: errors.New("permission denied")})
		if rep.Warn != 1 || len(rep.Checks) != 1 || !strings.Contains(rep.Checks[0].Detail, "permission denied") {
			t.Fatalf("%+v", rep)
		}
	})
	t.Run("garbage output", func(t *testing.T) {
		var rep doctorReport
		telecomHostChecks(context.Background(), &rep, "w1", labels, fakeHost{out: "nope"})
		if rep.Warn != 1 {
			t.Fatalf("%+v", rep)
		}
	})
}

func TestDoctorTelecomNodeSSH(t *testing.T) {
	old := newHostRunner
	var target string
	newHostRunner = func(tg string) hostRunner { target = tg; return fakeHost{out: tunedHost} }
	t.Cleanup(func() { newHostRunner = old })

	// Two capable nodes and no --node: ambiguous, a warning, no read.
	c := newFakeCluster()
	c.start(t)
	out, _ := runRoot(t, "doctor", "--telecom", "--node-ssh", "local", "-o", "json")
	var rep doctorReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	last := rep.Checks[len(rep.Checks)-1]
	if last.Name != "Telecom: host" || last.Status != checkWarn || target != "" {
		t.Fatalf("%+v (target %q)", last, target)
	}

	out, _ = runRoot(t, "doctor", "--telecom", "--node-ssh", "root@h1", "--node", "n1", "-o", "json")
	if target != "root@h1" || !strings.Contains(out, "Telecom n1 host: IOMMU") || strings.Contains(out, "Telecom: not checked") {
		t.Fatalf("target %q\n%s", target, out)
	}

	if _, err := runRoot(t, "doctor", "--node-ssh", "local"); err == nil {
		t.Fatal("--node-ssh without --telecom must be refused")
	}
}
