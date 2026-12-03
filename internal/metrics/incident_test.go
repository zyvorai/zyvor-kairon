// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func scrape(t *testing.T, r *Recorder) string {
	t.Helper()
	rr := httptest.NewRecorder()
	r.Handler().ServeHTTP(rr, httptest.NewRequest("GET", "/metrics", nil))
	return rr.Body.String()
}

func wantLines(t *testing.T, body string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if !strings.Contains(body, l+"\n") {
			t.Errorf("missing %q", l)
		}
	}
}

func TestIncidentNodeMetrics(t *testing.T) {
	r := NewNodeRecorder()
	// Series exist at zero before anything happens, for increase().
	wantLines(t, scrape(t, r),
		`kairon_node_incident_bundle_requests_total{result="error"} 0`,
		`kairon_node_incident_bundle_jobs_total{result="failed"} 0`,
		`kairon_node_incident_bundle_section_errors_total{section="memory-dump"} 0`)

	r.ObserveIncidentStart("refused")
	r.ObserveIncidentJob("done", 8*time.Second, 40000, 1<<30)
	r.ObserveIncidentJob("lost", 0, 0, 0)
	for _, s := range []string{"qmp/query-balloon.json", "qmp", "network/capture.pcap", "network/flows.json", "vm/cgroup/io.stat", "memory-dump", "surprise/x"} {
		r.ObserveIncidentSectionError(s)
	}
	wantLines(t, scrape(t, r),
		`kairon_node_incident_bundle_requests_total{result="refused"} 1`,
		`kairon_node_incident_bundle_jobs_total{result="done"} 1`,
		`kairon_node_incident_bundle_jobs_total{result="lost"} 1`,
		`kairon_node_incident_bundle_duration_seconds_count{result="done"} 1`,
		`kairon_node_incident_bundle_duration_seconds_sum{result="done"} 8`,
		`kairon_node_incident_bundle_size_bytes_count{artifact="bundle"} 1`,
		`kairon_node_incident_bundle_size_bytes_count{artifact="memory_dump"} 1`,
		`kairon_node_incident_bundle_section_errors_total{section="qmp"} 2`,
		`kairon_node_incident_bundle_section_errors_total{section="pcap"} 1`,
		`kairon_node_incident_bundle_section_errors_total{section="network"} 1`,
		`kairon_node_incident_bundle_section_errors_total{section="vm"} 1`,
		`kairon_node_incident_bundle_section_errors_total{section="memory-dump"} 1`,
		`kairon_node_incident_bundle_section_errors_total{section="other"} 1`)
	if strings.Contains(scrape(t, r), `duration_seconds_count{result="lost"}`) {
		t.Error("a lost job has no duration")
	}
}

func TestIncidentUIMetricsByStatus(t *testing.T) {
	r := NewUIRecorder()
	for _, status := range []int{202, 403, 409, 501, 502} {
		r.ObserveIncidentUIRequest("start", status)
	}
	wantLines(t, scrape(t, r),
		`kairon_ui_incident_bundle_requests_total{operation="start",result="ok"} 1`,
		`kairon_ui_incident_bundle_requests_total{operation="start",result="denied"} 1`,
		`kairon_ui_incident_bundle_requests_total{operation="start",result="refused"} 2`,
		`kairon_ui_incident_bundle_requests_total{operation="start",result="error"} 1`,
		`kairon_ui_incident_bundle_requests_total{operation="memory_dump",result="error"} 0`)
}

func TestIncidentMetricsNoOpElsewhere(t *testing.T) {
	for _, r := range []*Recorder{nil, NewRecorder()} {
		r.ObserveIncidentStart("started")
		r.ObserveIncidentJob("done", time.Second, 1, 1)
		r.ObserveIncidentSectionError("qmp")
		r.ObserveIncidentUIRequest("start", 200)
	}
}
