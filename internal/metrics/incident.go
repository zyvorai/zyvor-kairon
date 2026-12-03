// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package metrics

import (
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Label values of the incident bundle metrics. Every combination is created
// at zero so increase() sees the first occurrence.
var (
	incidentStartResults = []string{"started", "refused", "error"}
	incidentJobResults   = []string{"done", "failed", "lost"}
	incidentSections     = []string{"vm", "logs", "qmp", "network", "pcap", "host", "memory-dump", "other"}
	incidentOperations   = []string{"start", "status", "delete", "bundle", "memory_dump"}
	incidentUIResults    = []string{"ok", "denied", "refused", "error"}
)

// incidentNodeMetrics covers the incident bundles kairon-node's relay
// starts on its FluxVM -- registered by NewNodeRecorder only.
type incidentNodeMetrics struct {
	requests      *prometheus.CounterVec
	jobs          *prometheus.CounterVec
	duration      *prometheus.HistogramVec
	size          *prometheus.HistogramVec
	sectionErrors *prometheus.CounterVec
}

func newIncidentNodeMetrics(reg *prometheus.Registry) *incidentNodeMetrics {
	m := &incidentNodeMetrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kairon_node_incident_bundle_requests_total",
			Help: "Incident bundle start requests kairon-node relayed to FluxVM, by result: started, refused (FluxVM 4xx, " +
				"for example a bundle already running or a memory dump it will not take), error (FluxVM unreachable or 5xx).",
		}, []string{"result"}),
		jobs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kairon_node_incident_bundle_jobs_total",
			Help: "Finished incident bundle jobs, by result: done, failed, lost (kairon-node could no longer read the job, " +
				"or it was still running at the watch deadline).",
		}, []string{"result"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "kairon_node_incident_bundle_duration_seconds",
			Help:    "Time FluxVM took to collect an incident bundle, by result (done, failed).",
			Buckets: []float64{1, 2, 5, 10, 20, 30, 60, 120, 300, 600, 1200, 1800},
		}, []string{"result"}),
		size: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "kairon_node_incident_bundle_size_bytes",
			Help:    "Size of what a done incident bundle job left on the node, by artifact (bundle, memory_dump).",
			Buckets: prometheus.ExponentialBuckets(16<<10, 4, 11),
		}, []string{"artifact"}),
		sectionErrors: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "kairon_node_incident_bundle_section_errors_total",
			Help: "Parts of an incident bundle FluxVM could not collect, by section group. Some are expected on a given " +
				"host (qmp without a balloon device, pcap without the eBPF dataplane).",
		}, []string{"section"}),
	}
	for _, r := range incidentStartResults {
		m.requests.WithLabelValues(r)
	}
	for _, r := range incidentJobResults {
		m.jobs.WithLabelValues(r)
	}
	for _, s := range incidentSections {
		m.sectionErrors.WithLabelValues(s)
	}
	reg.MustRegister(m.requests, m.jobs, m.duration, m.size, m.sectionErrors)
	return m
}

func newIncidentUIMetric(reg *prometheus.Registry) *prometheus.CounterVec {
	c := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "kairon_ui_incident_bundle_requests_total",
		Help: "kairon-ui incident bundle requests, by operation and result: ok, denied (401/403), refused (other 4xx, " +
			"or 501 when the node console relay is not configured), error (the node or FluxVM could not be reached or failed).",
	}, []string{"operation", "result"})
	for _, op := range incidentOperations {
		for _, r := range incidentUIResults {
			c.WithLabelValues(op, r)
		}
	}
	reg.MustRegister(c)
	return c
}

// ObserveIncidentStart counts one relayed start request: started, refused or
// error.
func (r *Recorder) ObserveIncidentStart(result string) {
	if r == nil || r.incident == nil {
		return
	}
	r.incident.requests.WithLabelValues(result).Inc()
}

// ObserveIncidentJob records one finished bundle job. result is done, failed
// or lost; a lost job has no duration. Sizes of zero are not recorded.
func (r *Recorder) ObserveIncidentJob(result string, took time.Duration, bundleBytes, dumpBytes int64) {
	if r == nil || r.incident == nil {
		return
	}
	r.incident.jobs.WithLabelValues(result).Inc()
	if result != "lost" && took >= 0 {
		r.incident.duration.WithLabelValues(result).Observe(took.Seconds())
	}
	if bundleBytes > 0 {
		r.incident.size.WithLabelValues("bundle").Observe(float64(bundleBytes))
	}
	if dumpBytes > 0 {
		r.incident.size.WithLabelValues("memory_dump").Observe(float64(dumpBytes))
	}
}

// ObserveIncidentSectionError counts one section FluxVM listed as not
// collected, by its group, so the label stays bounded.
func (r *Recorder) ObserveIncidentSectionError(name string) {
	if r == nil || r.incident == nil {
		return
	}
	r.incident.sectionErrors.WithLabelValues(incidentSectionGroup(name)).Inc()
}

func incidentSectionGroup(name string) string {
	if name == "network/capture.pcap" {
		return "pcap"
	}
	group, _, _ := strings.Cut(name, "/")
	switch group {
	case "vm", "logs", "qmp", "network", "host", "memory-dump":
		return group
	}
	return "other"
}

// ObserveIncidentUIRequest counts one kairon-ui incident bundle request by
// the HTTP status it answered with.
func (r *Recorder) ObserveIncidentUIRequest(operation string, status int) {
	if r == nil || r.incidentUI == nil {
		return
	}
	result := "ok"
	switch {
	case status == 401 || status == 403:
		result = "denied"
	case status == 501 || (status >= 400 && status < 500):
		result = "refused"
	case status >= 500:
		result = "error"
	}
	r.incidentUI.WithLabelValues(operation, result).Inc()
}
