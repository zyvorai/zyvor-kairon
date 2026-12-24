// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package metrics

import "github.com/prometheus/client_golang/prometheus"

// rootDiskMetrics counts the powered-off FluxVM VMs holding disks on a node.
type rootDiskMetrics struct{ kept, orphaned prometheus.Gauge }

func newRootDiskMetrics(reg *prometheus.Registry) *rootDiskMetrics {
	m := &rootDiskMetrics{
		kept: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "kairon_node_kept_root_disks",
			Help: "Powered-off Machines whose image-booted root disk this node keeps.",
		}),
		orphaned: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "kairon_node_orphaned_vms",
			Help: "Powered-off kairon- FluxVM VMs on this node that no Machine claims.",
		}),
	}
	reg.MustRegister(m.kept, m.orphaned)
	return m
}

// ObserveRootDisks records the last root disk sweep.
func (r *Recorder) ObserveRootDisks(kept, orphaned int) {
	if r == nil || r.rootDisks == nil {
		return
	}
	r.rootDisks.kept.Set(float64(kept))
	r.rootDisks.orphaned.Set(float64(orphaned))
}
