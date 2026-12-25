// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	atlas "github.com/zyvorai/atlas/clients/go"

	"github.com/zyvorai/kairon/internal/agentplane/cosign"
	"github.com/zyvorai/kairon/internal/attest"
	"github.com/zyvorai/kairon/internal/controller"
	"github.com/zyvorai/kairon/internal/fleet"
	"github.com/zyvorai/kairon/internal/health"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/leaderelection"
	"github.com/zyvorai/kairon/internal/loglevel"
	"github.com/zyvorai/kairon/internal/metrics"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/oteltrace"
	"github.com/zyvorai/kairon/internal/scheduler"
	"github.com/zyvorai/kairon/internal/tlsreload"
)

var version = "dev"

// tlsReloadInterval bounds how often the webhook's TLS certificate/key
// files are polled for a change -- see internal/tlsreload.
const tlsReloadInterval = 30 * time.Second

func main() {
	os.Exit(run())
}

// run returns the process exit code rather than calling os.Exit directly,
// so every deferred cleanup (e.g. cancel()) actually runs before exit.
func run() int {
	fleetEnabled := flag.Bool("fleet-enabled", envBool("KAIRON_FLEET_ENABLED", false), "enable declarative enterprise fleet automation")
	fleetNamespace := flag.String("fleet-control-namespace", envDefault("KAIRON_FLEET_CONTROL_NAMESPACE", "kairon-system"), "namespace for trusted HA profiles and BMC credentials")
	interval := flag.Duration("interval", 5*time.Second, "reconciliation interval")
	healthAddr := flag.String("health-addr", ":32301", "health server address")
	metricsAddr := flag.String("metrics-addr", envDefault("KAIRON_METRICS_ADDR", ""), "serve /metrics on this separate address instead of on -health-addr (empty = same port as /healthz and /readyz, the default); lets a NetworkPolicy allow only Prometheus to the metrics port while kubelet probes keep the health port")
	requireLabel := flag.Bool("require-capable-label", true, "only schedule onto nodes labeled kairon.zyvor.dev/capable=true")
	maxPerNode := flag.Int("migration-max-concurrent-per-node", 0, "max concurrent non-terminal migrations touching a single node (0 = unlimited)")
	maxCluster := flag.Int("migration-max-concurrent-cluster", 0, "max concurrent non-terminal migrations cluster-wide (0 = unlimited)")
	cordonEvacuate := flag.Bool("cordon-evacuate", false, "automatically create a MachineMigration for every Machine on a Node whose spec.unschedulable transitions to true (see internal/controller/cordon.go) -- off by default, since unlike -leader-elect this is never a no-op: enabling it means a cordoned node's Machines start migrating on their own")
	cordonEvacuateStrategy := flag.String("cordon-evacuate-strategy", "cold", "migration strategy used by -cordon-evacuate: cold|auto (never live -- see CordonEvacuation's own doc comment)")
	cordonEvacuateMinRetryInterval := flag.Duration("cordon-evacuate-min-retry-interval", controller.DefaultCordonEvacuateMinRetryInterval, "minimum time between -cordon-evacuate retry attempts for a Machine currently blocked by a MachineDisruptionBudget")
	memoryEvacuate := flag.Bool("memory-pressure-evacuate", envBool("KAIRON_MEMORY_PRESSURE_EVACUATE", false), "migrate Machines off a Node whose KaironMemoryPressure condition (set by kairon-node when ballooning cannot relieve host memory) stays True for -memory-pressure-evacuate-grace, one Machine per node at a time, respecting MachineDisruptionBudgets (see internal/controller/memoryevac.go); off by default")
	memoryEvacuateStrategy := flag.String("memory-pressure-evacuate-strategy", "live", "migration strategy used by -memory-pressure-evacuate: live|auto|cold; with live, Machines with passthrough devices are skipped")
	memoryEvacuateGrace := flag.Duration("memory-pressure-evacuate-grace", controller.DefaultMemoryEvacuateGrace, "how long KaironMemoryPressure must stay True before -memory-pressure-evacuate starts a migration")
	memoryEvacuateMinRetryInterval := flag.Duration("memory-pressure-evacuate-min-retry-interval", controller.DefaultMemoryEvacuateMinRetryInterval, "minimum time between -memory-pressure-evacuate attempts for the same Machine")
	retainVolumeSnapshots := flag.Bool("retain-volume-snapshots", envBool("KAIRON_RETAIN_VOLUME_SNAPSHOTS", false), "keep the CSI VolumeSnapshots of a deleted MachineSnapshot instead of releasing them (per object: the kairon.zyvor.dev/volume-snapshot-policy=Retain annotation)")
	nodeMaintenance := flag.Bool("node-maintenance", envBool("KAIRON_NODE_MAINTENANCE", true), "act on Nodes annotated kairon.zyvor.dev/maintenance=true: cordon, migrate their Machines away, park the ones with no target per kairon.zyvor.dev/maintenance-fallback, and undo it when the annotation is removed (see internal/controller/maintenance.go)")
	nodeMaintenanceMaxParallel := flag.Int("node-maintenance-max-parallel", controller.DefaultMaintenanceMaxParallel, "most in-flight maintenance migrations per node")
	nodeMaintenanceMinRetryInterval := flag.Duration("node-maintenance-min-retry-interval", controller.DefaultMaintenanceMinRetryInterval, "minimum time between maintenance migration attempts for the same Machine")
	drainProtection := flag.Bool("drain-protection", false, "make kubectl drain wait for Machines with an eviction strategy, through a guard Pod and PodDisruptionBudget per node (see internal/controller/drainprotection.go); off by default")
	drainDefaultStrategy := flag.String("drain-default-eviction-strategy", "none", "eviction strategy of a Machine that sets none: none|block|cold|live")
	drainNamespace := flag.String("drain-guard-namespace", os.Getenv("KAIRON_CONTROLLER_NAMESPACE"), "namespace for drain guard Pods; it must hold the kairon-drain-guard ConfigMap (defaults to KAIRON_CONTROLLER_NAMESPACE)")
	drainImage := flag.String("drain-guard-image", controller.DefaultDrainGuardImage, "image of the drain guard Pod; it only has to keep running")
	drainPriorityClass := flag.String("drain-guard-priority-class", "system-node-critical", "priorityClassName of the drain guard Pod (empty = none)")
	drainMaxParallel := flag.Int("drain-max-parallel", controller.DefaultMaintenanceMaxParallel, "most in-flight drain migrations per node")
	drainMinRetryInterval := flag.Duration("drain-min-retry-interval", controller.DefaultMaintenanceMinRetryInterval, "minimum time between drain migration attempts for the same Machine")
	capacityReservation := flag.Bool("capacity-reservation", false, "keep a placeholder Pod per Machine so kube-scheduler sees the CPU and memory VMs use; needs the kairon-reservations ConfigMap, PriorityClass and RBAC the chart ships (see docs/guides/node-capacity.md)")
	reservationImage := flag.String("capacity-reservation-image", controller.DefaultDrainGuardImage, "image of the placeholder Pods; it only has to keep running")
	reservationPriorityClass := flag.String("capacity-reservation-priority-class", controller.DefaultReservationPriorityClass, "priorityClassName of the placeholder Pods (empty = none; never a system-* class, which makes kubelet evict other Pods to admit them)")
	memoryOverhead := flag.String("machine-memory-overhead", envDefault("KAIRON_MACHINE_MEMORY_OVERHEAD", "256Mi"), "host memory counted per Machine on top of guest memory (0 = none)")
	drsMode := flag.String("drs-mode", envDefault("KAIRON_DRS_MODE", controller.DRSModeOff), "rebalance Machines across nodes by reserved CPU/memory: off|recommend|automatic (see internal/controller/drs.go); recommend only records Events and metrics")
	drsInterval := flag.Duration("drs-interval", controller.DefaultDRSInterval, "how often DRS plans a rebalancing round")
	drsThreshold := flag.Int("drs-threshold-percent", scheduler.DefaultRebalanceThresholdPercent, "imbalance, in percentage points between the most and least utilized node, at which DRS plans moves")
	drsMinImprovement := flag.Int("drs-min-improvement-percent", scheduler.DefaultRebalanceMinImprovementPercent, "how many points a single move must lower the imbalance by to be planned")
	drsMaxMoves := flag.Int("drs-max-moves", scheduler.DefaultRebalanceMaxMoves, "most moves DRS plans per round")
	drsStrategy := flag.String("drs-strategy", "live", "migration strategy for DRS moves: live|auto|cold; with live only Machines live migration can move are considered")
	drsCooldown := flag.Duration("drs-cooldown", controller.DefaultDRSCooldown, "how long DRS leaves a Machine it moved in place")
	drsSignal := flag.String("drs-signal", envDefault("KAIRON_DRS_SIGNAL", scheduler.RebalanceSignalReserved), "what DRS balances: reserved (reserved CPU/memory) or pressure (host PSI that kairon-node publishes on each Node's kairon.zyvor.dev/pressure annotation)")
	drsPressureThreshold := flag.Int("drs-pressure-threshold-percent", scheduler.DefaultPressureThresholdPercent, "with -drs-signal=pressure, host PSI some avg60 (worst of cpu, memory, io) at which a node is hot; nodes below half of it take Machines")
	drsPressureMaxAge := flag.Duration("drs-pressure-max-age", scheduler.DefaultPressureMaxAge, "with -drs-signal=pressure, nodes whose pressure sample is older than this are left out")
	staleEvacuation := flag.Bool("stale-evacuation", envBool("KAIRON_STALE_EVACUATION", false), "fence Machines annotated kairon.zyvor.dev/evacuate=true off NotReady nodes annotated kairon.zyvor.dev/node-fenced, so the scheduler places them again (see internal/controller/staleevac.go); off by default")
	staleEvacuationMaxPerTick := flag.Int("stale-evacuation-max-per-tick", controller.DefaultStaleEvacuationMaxPerTick, "most Machines -stale-evacuation fences per reconcile tick")
	ciliumAttach := flag.Bool("cilium-attach", envBool("KAIRON_CILIUM_ATTACH", false), "reconcile CiliumExternalWorkload for Machines with spec.network.ciliumAttach (requires Cilium CNI; off by default)")
	ciliumPolicySync := flag.Bool("cilium-policy-sync", envBool("KAIRON_CILIUM_POLICY_SYNC", false), "sync MachineNetworkPolicy with spec.cilium.sync onto CiliumNetworkPolicy CRs (off by default)")
	gwEnabled := flag.Bool("machine-gateway", envBool("KAIRON_MACHINE_GATEWAY", false), "publish spec.access.gateway (SSH/RDP) through Gateway API TCPRoute/TLSRoute routes backed by a selector-less Service and EndpointSlice on the node IP (off by default; see docs/guides/machine-gateway-access.md)")
	gwRouteKind := flag.String("machine-gateway-route-kind", envDefault("KAIRON_MACHINE_GATEWAY_ROUTE_KIND", "TCPRoute"), "route kind for machine gateway access: TCPRoute or TLSRoute")
	gwAPIVersion := flag.String("machine-gateway-api-version", envDefault("KAIRON_MACHINE_GATEWAY_API_VERSION", "v1alpha2"), "gateway.networking.k8s.io version of the route kind")
	gwParentName := flag.String("machine-gateway-parent-name", os.Getenv("KAIRON_MACHINE_GATEWAY_PARENT_NAME"), "parent Gateway name machine routes attach to")
	gwParentNamespace := flag.String("machine-gateway-parent-namespace", os.Getenv("KAIRON_MACHINE_GATEWAY_PARENT_NAMESPACE"), "parent Gateway namespace (empty: the route's own namespace)")
	gwSSHListener := flag.String("machine-gateway-ssh-listener", os.Getenv("KAIRON_MACHINE_GATEWAY_SSH_LISTENER"), "default parent listener (sectionName) for SSH routes")
	gwRDPListener := flag.String("machine-gateway-rdp-listener", os.Getenv("KAIRON_MACHINE_GATEWAY_RDP_LISTENER"), "default parent listener (sectionName) for RDP routes")
	gwPortRange := flag.String("machine-gateway-auto-forward-range", envDefault("KAIRON_MACHINE_GATEWAY_AUTO_FORWARD_RANGE", "20000-29999"), "host port range spec.access.gateway.autoForward picks from, per node")
	gwManage := flag.Bool("machine-gateway-manage-listeners", envBool("KAIRON_MACHINE_GATEWAY_MANAGE_LISTENERS", false), "let the controller add/remove kairon-* TCP listeners on the parent Gateway (which must be annotated kairon.zyvor.dev/manage-listeners=true); needs gateways patch RBAC")
	gwListenerRange := flag.String("machine-gateway-listener-port-range", envDefault("KAIRON_MACHINE_GATEWAY_LISTENER_PORT_RANGE", "30000-30999"), "port range managed Gateway listeners are allocated from")
	nodeLivenessLeaseNamespace := flag.String("node-liveness-lease-namespace", os.Getenv("KAIRON_NODE_LIVENESS_LEASE_NAMESPACE"), "when set, feed kairon-node liveness Leases in this namespace into NodeUnreachable detection (Ready + stale lease → unreachable); empty keeps Node-Ready-only detection. Pair with node.livenessLease.enabled on kairon-node")
	webhookAddr := flag.String("webhook-addr", ":8443", "validating admission webhook listen address (see -webhook-tls-cert/-key)")
	webhookTLSCert := flag.String("webhook-tls-cert", "", "TLS certificate PEM for the admission webhook; must be set together with -webhook-tls-key. Empty (the default) disables the webhook -- MachineQuota/MachineDisruptionBudget enforcement stays reconcile-loop/kaironctl-only, same as before this flag existed")
	webhookTLSKey := flag.String("webhook-tls-key", "", "TLS private key PEM for the admission webhook; must be set together with -webhook-tls-cert")
	leaderElect := flag.Bool("leader-elect", false, "coordinate multiple kairon-controller replicas via a coordination.k8s.io/v1 Lease (see internal/leaderelection) so only the elected leader reconciles -- the admission webhook and health/metrics server are unaffected and always serve from every replica. Off by default for backward compatibility: turning it on requires the ServiceAccount to be granted the small, namespaced leases RBAC this needs, and -leader-elect-namespace (or KAIRON_CONTROLLER_NAMESPACE) to be set -- the Helm chart's controller.leaderElection.enabled turns both on together. Safe to enable even with a single replica; required once controller.replicaCount > 1")
	leaderElectNamespace := flag.String("leader-elect-namespace", os.Getenv("KAIRON_CONTROLLER_NAMESPACE"), "namespace holding the leader-election Lease object; required when -leader-elect is set (defaults to KAIRON_CONTROLLER_NAMESPACE)")
	leaderElectLeaseName := flag.String("leader-elect-lease-name", "kairon-controller", "name of the leader-election Lease object")
	atlasURL := flag.String("atlas-url", os.Getenv("KAIRON_ATLAS_URL"), "Atlas storage gateway base URL (e.g. http://atlas.atlas-system:5110); enables spec.volumes[].atlas provisioning. Empty disables it")
	atlasTokenFile := flag.String("atlas-token-file", os.Getenv("KAIRON_ATLAS_TOKEN_FILE"), "file holding the Atlas bearer token (falls back to KAIRON_ATLAS_TOKEN)")
	atlasTenant := flag.String("atlas-tenant", envDefault("KAIRON_ATLAS_TENANT", "kairon"), "Atlas tenant_id for volumes Kairon creates")
	atlasPolicy := flag.String("atlas-default-policy", os.Getenv("KAIRON_ATLAS_DEFAULT_POLICY"), "Atlas policy intent used when spec.volumes[].atlas.policy is empty")
	atlasBackupBucket := flag.String("atlas-backup-bucket", os.Getenv("KAIRON_ATLAS_BACKUP_BUCKET"), "Atlas S3 bucket id a MachineBackup uses when spec.atlas.bucketID is empty")
	cosignKeyFile := flag.String("cosign-public-key", os.Getenv("KAIRON_COSIGN_PUBLIC_KEY_FILE"), "PEM public key (cosign.pub); when set, the webhook verifies the cosign signature of every kairon.zyvor.dev/agent-pool Machine's OCI image against it (falls back to the PEM in KAIRON_COSIGN_PUBLIC_KEY)")
	attestVerify := flag.Bool("attestation-verify", envDefault("KAIRON_ATTESTATION_VERIFY", "true") == "true", "verify SEV-SNP reports (AMD KDS chain) and TDX quotes for Machines requesting confidential compute; false leaves them unsealed")
	attestAllowDebug := flag.Bool("attestation-allow-debug", false, "accept debug-enabled confidential guests (lab only: the host can read their memory)")
	attestWriters := flag.String("attestation-writers", os.Getenv("KAIRON_ATTESTATION_WRITERS"), "comma-separated usernames the webhook lets set attestation-verified/attestation-nonce; empty allows any kairon-controller service account")
	drSecretNamespace := flag.String("dr-secret-namespace", os.Getenv("KAIRON_DR_SECRET_NAMESPACE"), "namespace holding MachineProtectionPlan peer credential Secrets (labelled kairon.zyvor.dev/dr-peer-credentials=true); empty leaves plans unable to reach their peer")
	drPlans := flag.Bool("dr-plans", true, "reconcile MachineProtectionPlans; false skips the loop entirely (the Helm chart sets it when controller.dr.enabled=false, where the controller has no RBAC on machineprotectionplans)")
	drTestBridges := flag.String("dr-test-bridges", os.Getenv("KAIRON_DR_TEST_BRIDGES"), "comma-separated isolated host bridges a MachineProtectionPlan DR test may attach its copies to; empty refuses DR tests")
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return 0
	}
	logLevel := new(slog.LevelVar)
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	lMin, lMax, lRangeErr := parsePortRange(*gwListenerRange)
	if lRangeErr != nil {
		log.Error("invalid -machine-gateway-listener-port-range", "error", lRangeErr)
		os.Exit(2)
	}
	gwMin, gwMax, gwRangeErr := parsePortRange(*gwPortRange)
	if gwRangeErr != nil {
		log.Error("invalid -machine-gateway-auto-forward-range", "error", gwRangeErr)
		os.Exit(2)
	}
	if (*webhookTLSCert == "") != (*webhookTLSKey == "") {
		log.Error("secure startup refused", "reason", "-webhook-tls-cert and -webhook-tls-key must be set together")
		return 1
	}
	if err := controller.ValidateDRSMode(*drsMode); err != nil {
		log.Error("secure startup refused", "reason", err.Error())
		return 1
	}
	if err := controller.ValidateDRSSignal(*drsSignal); err != nil {
		log.Error("secure startup refused", "reason", err.Error())
		return 1
	}
	switch *drsStrategy {
	case "live", "auto", "cold":
	default:
		log.Error("secure startup refused", "reason", fmt.Sprintf("-drs-strategy %q: want live|auto|cold", *drsStrategy))
		return 1
	}
	if *leaderElect && *leaderElectNamespace == "" {
		log.Error("secure startup refused", "reason", "-leader-elect requires -leader-elect-namespace (or KAIRON_CONTROLLER_NAMESPACE) to be set")
		return 1
	}
	var webhookTLSConfig *tls.Config
	var webhookCertWatcher *tlsreload.Watcher
	if *webhookTLSCert != "" {
		var err error
		webhookTLSConfig, webhookCertWatcher, err = controller.WebhookTLSConfig(log, *webhookTLSCert, *webhookTLSKey)
		if err != nil {
			log.Error("webhook TLS", "error", err)
			return 1
		}
	}
	if *fleetEnabled && webhookTLSConfig == nil {
		log.Error("fleet automation requires admission webhook TLS configuration")
		return 1
	}
	if *drainProtection && (*drainNamespace == "" || !model.ValidEvictionStrategy(*drainDefaultStrategy)) {
		log.Error("startup refused", "reason", "-drain-protection needs -drain-guard-namespace and a -drain-default-eviction-strategy of none|block|cold|live")
		return 1
	}
	if err := scheduler.SetMachineMemoryOverhead(*memoryOverhead); err != nil {
		log.Error("startup refused", "reason", err.Error())
		return 1
	}
	reservationNamespace := envDefault("KAIRON_CONTROLLER_NAMESPACE", "kairon-system")
	atlasCfg, err := atlasConfig(*atlasURL, *atlasTokenFile, *atlasTenant, *atlasPolicy)
	if err != nil {
		log.Error("atlas client", "error", err)
		return 1
	}
	atlasCfg.BackupBucketID = *atlasBackupBucket
	cosignVerifier, err := cosignConfig(*cosignKeyFile)
	if err != nil {
		log.Error("cosign public key", "error", err)
		return 1
	}
	kc, err := kube.FromEnvironment()
	if err != nil {
		log.Error("kubernetes client", "error", err)
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	go loglevel.Watch(ctx, kc, loglevel.Namespace(), "controller", "", logLevel, log)
	rec := metrics.NewRecorder()
	kc.Observe = rec.ObserveAPIRequest
	hs := &health.Server{Metrics: rec.Handler()}
	if *metricsAddr != "" && *metricsAddr != *healthAddr {
		hs.Metrics = nil
		go func() {
			if err := health.Serve(ctx, health.NewHTTPServer(*metricsAddr, health.MetricsOnly(rec.Handler()))); err != nil {
				log.Error("metrics server", "error", err)
			}
		}()
	}
	go func() {
		if err := hs.Run(ctx, *healthAddr); err != nil && err != http.ErrServerClosed {
			log.Error("health server", "error", err)
		}
	}()
	ctl := &controller.Controller{
		RetainVolumeSnapshots: *retainVolumeSnapshots,
		Kube:                  kc,
		Scheduler:             scheduler.Scheduler{RequireCapableLabel: *requireLabel},
		Log:                   log,
		Metrics:               rec,
		MaxConcurrentPerNode:  *maxPerNode,
		MaxConcurrentCluster:  *maxCluster,
		CordonEvacuation: controller.CordonEvacuation{
			Enabled:          *cordonEvacuate,
			Strategy:         *cordonEvacuateStrategy,
			MinRetryInterval: *cordonEvacuateMinRetryInterval,
		},
		Reservation: controller.CapacityReservation{
			Enabled:           *capacityReservation,
			Namespace:         reservationNamespace,
			Image:             *reservationImage,
			PriorityClassName: *reservationPriorityClass,
		},
		DrainProtection: controller.DrainProtection{
			Enabled:           *drainProtection,
			Namespace:         *drainNamespace,
			DefaultStrategy:   *drainDefaultStrategy,
			Image:             *drainImage,
			PriorityClassName: *drainPriorityClass,
			MaxParallel:       *drainMaxParallel,
			MinRetryInterval:  *drainMinRetryInterval,
		},
		MemoryEvacuation: controller.MemoryPressureEvacuation{
			Enabled:          *memoryEvacuate,
			Strategy:         *memoryEvacuateStrategy,
			Grace:            *memoryEvacuateGrace,
			MinRetryInterval: *memoryEvacuateMinRetryInterval,
		},
		StaleEvacuation: controller.StaleEvacuation{
			Enabled:    *staleEvacuation,
			MaxPerTick: *staleEvacuationMaxPerTick,
		},
		Maintenance: controller.NodeMaintenance{
			Enabled:          *nodeMaintenance,
			MaxParallel:      *nodeMaintenanceMaxParallel,
			MinRetryInterval: *nodeMaintenanceMinRetryInterval,
		},
		DRS: controller.DRS{
			Mode:                     *drsMode,
			Interval:                 *drsInterval,
			ThresholdPercent:         *drsThreshold,
			MinImprovementPercent:    *drsMinImprovement,
			MaxMoves:                 *drsMaxMoves,
			Strategy:                 *drsStrategy,
			Cooldown:                 *drsCooldown,
			Signal:                   *drsSignal,
			PressureThresholdPercent: *drsPressureThreshold,
			PressureMaxAge:           *drsPressureMaxAge,
		},
		DR: controller.DisasterRecovery{
			Skip:            !*drPlans,
			SecretNamespace: *drSecretNamespace,
			TestBridges:     splitList(*drTestBridges),
		},
		MachineGateway: controller.MachineGateway{
			Enabled: *gwEnabled, RouteKind: *gwRouteKind, APIVersion: *gwAPIVersion,
			ParentName: *gwParentName, ParentNamespace: *gwParentNamespace,
			SSHListener: *gwSSHListener, RDPListener: *gwRDPListener,
			AutoForwardMin: gwMin, AutoForwardMax: gwMax,
			ManageListeners: *gwManage, ListenerPortMin: lMin, ListenerPortMax: lMax,
		},
		CiliumAttach:               *ciliumAttach,
		CiliumPolicySync:           *ciliumPolicySync,
		NodeLivenessLeaseNamespace: *nodeLivenessLeaseNamespace,
		Tracer:                     oteltrace.FromEnv(),
		Atlas:                      atlasCfg,
	}
	if *fleetEnabled {
		ctl.Fleet = &fleet.Engine{Kube: kc, Scheduler: ctl.Scheduler, Log: log, ControlNamespace: *fleetNamespace, RedfishOrigins: fleet.RedfishOrigins(os.Getenv("KAIRON_FLEET_REDFISH_ORIGINS")), IsolatedBridges: fleet.RedfishOrigins(os.Getenv("KAIRON_FLEET_TEST_BRIDGES")), Metrics: &fleet.Prometheus{URL: os.Getenv("KAIRON_FLEET_PROMETHEUS_URL"), Token: os.Getenv("KAIRON_FLEET_PROMETHEUS_TOKEN")}}
	}
	if cosignVerifier != nil {
		ctl.Cosign = cosignVerifier
	} else {
		log.Warn("no cosign public key; agent-pool image signatures are shape-checked only")
	}
	if *attestVerify {
		ctl.Attest = &attest.Verifier{AllowDebug: *attestAllowDebug}
	}
	for _, w := range strings.Split(*attestWriters, ",") {
		if w = strings.TrimSpace(w); w != "" {
			ctl.AttestationWriters = append(ctl.AttestationWriters, w)
		}
	}
	if webhookTLSConfig != nil {
		go func() {
			if err := ctl.RunWebhook(ctx, *webhookAddr, webhookTLSConfig, webhookCertWatcher, tlsReloadInterval); err != nil && ctx.Err() == nil {
				log.Error("webhook server", "error", err)
			}
		}()
		log.Info("admission webhook listening", "address", *webhookAddr)
	}
	hs.SetReady(true)
	runReconcile := func(runCtx context.Context) {
		if err := ctl.Run(runCtx, *interval); err != nil && runCtx.Err() == nil {
			log.Error("controller stopped", "error", err)
		}
	}
	if !*leaderElect {
		runReconcile(ctx)
		return 0
	}
	identity, err := os.Hostname()
	if err != nil || identity == "" {
		identity = "unknown"
	}
	elector := &leaderelection.Elector{
		Kube:      kc,
		Namespace: *leaderElectNamespace,
		Name:      *leaderElectLeaseName,
		Identity:  fmt.Sprintf("%s_%d", identity, os.Getpid()),
		Log:       log,
	}
	elector.Run(ctx, runReconcile)
	return 0
}

// cosignConfig returns nil when no key is configured, which keeps the
// webhook's annotation shape check as the only image rule.
func cosignConfig(keyFile string) (*cosign.Verifier, error) {
	var pemData []byte
	switch {
	case keyFile != "":
		b, err := os.ReadFile(keyFile)
		if err != nil {
			return nil, err
		}
		pemData = b
	case strings.TrimSpace(os.Getenv("KAIRON_COSIGN_PUBLIC_KEY")) != "":
		pemData = []byte(os.Getenv("KAIRON_COSIGN_PUBLIC_KEY"))
	default:
		return nil, nil
	}
	key, err := cosign.LoadPublicKey(pemData)
	if err != nil {
		return nil, err
	}
	return &cosign.Verifier{Key: key}, nil
}

func atlasConfig(baseURL, tokenFile, tenant, policy string) (controller.AtlasConfig, error) {
	cfg := controller.AtlasConfig{TenantID: tenant, DefaultPolicy: policy}
	if strings.TrimSpace(baseURL) == "" {
		return cfg, nil
	}
	token := os.Getenv("KAIRON_ATLAS_TOKEN")
	if tokenFile != "" {
		b, err := os.ReadFile(tokenFile)
		if err != nil {
			return cfg, fmt.Errorf("read -atlas-token-file: %w", err)
		}
		token = strings.TrimSpace(string(b))
	}
	opts := []atlas.Option{atlas.WithUserAgent("kairon-controller/" + version)}
	if token != "" {
		opts = append(opts, atlas.WithToken(token))
	}
	client, err := atlas.New(baseURL, opts...)
	if err != nil {
		return cfg, err
	}
	cfg.Client = client
	return cfg, nil
}

func envDefault(k, d string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return d
}

func envBool(k string, d bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(k)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	case "":
		return d
	default:
		return d
	}
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// parsePortRange parses "lo-hi" (1-65535).
func parsePortRange(v string) (uint16, uint16, error) {
	lo, hi, ok := strings.Cut(strings.TrimSpace(v), "-")
	if !ok {
		return 0, 0, fmt.Errorf("%q: want lo-hi", v)
	}
	a, err1 := strconv.ParseUint(strings.TrimSpace(lo), 10, 16)
	b, err2 := strconv.ParseUint(strings.TrimSpace(hi), 10, 16)
	if err1 != nil || err2 != nil || a < 1 || b < a {
		return 0, 0, fmt.Errorf("%q: want lo-hi within 1-65535", v)
	}
	return uint16(a), uint16(b), nil
}
