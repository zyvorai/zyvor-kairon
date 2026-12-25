// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"google.golang.org/grpc"

	"github.com/zyvorai/kairon/internal/controller"
	"github.com/zyvorai/kairon/internal/diskexport"
	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/hotplugpersist"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/metrics"
	"github.com/zyvorai/kairon/internal/migration"
	"github.com/zyvorai/kairon/internal/migration/adaptive"
	"github.com/zyvorai/kairon/internal/model"
	"github.com/zyvorai/kairon/internal/nodeliveness"
	"github.com/zyvorai/kairon/internal/oteltrace"
	"github.com/zyvorai/kairon/internal/rehearsal"
)

var pciBDFPattern = regexp.MustCompile(`(?i)^(?:[0-9a-f]{4}:)?[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]$`)

type Agent struct {
	forwardsUnsupportedLogged sync.Map
	// freezeWarned throttles the FreezeFailed event: key namespace/name, value freezeWarning.
	freezeWarned sync.Map
	NodeName     string
	Kube         *kube.Client
	Flux         *fluxvm.Client
	// GuestAgentClient overrides the guest-agent calls spec.healthCheck
	// probes make; nil uses Flux. Tests set a fake.
	GuestAgentClient GuestAgentClient
	DefaultBackend   string
	ImageRoot        string
	VFIOAllowlist    map[string]struct{}
	// ContainerMounts is the host paths each namespace may bind into a
	// native container; empty refuses every bind mount.
	ContainerMounts ContainerMountAllowlist
	// MdevParents limits which mediated device parents NodeTopology marks
	// allocatable; nil allows all.
	MdevParents   map[string]struct{}
	MigrationPeer *migration.Client
	// RequireEncryptedDataPlane blocks a live migration whose prepared
	// destination reports an unencrypted data plane, instead of only logging.
	RequireEncryptedDataPlane bool
	// Restores is shared with the destination migration server. Nil skips
	// conntrack result projection.
	Restores       *migration.RestoreStore
	SourceMigrator migration.SourceDriver
	// PrecopyTimeout bounds a live migration without the adaptive strategy.
	// Zero is 2 minutes per GiB of guest RAM, at least 10 minutes; negative
	// removes the bound.
	PrecopyTimeout   time.Duration
	MigrationPort    int
	MigrationPeerURL func(context.Context, string) (string, error)
	Log              *slog.Logger
	// Metrics, when set, observes reconcile loop iteration duration/errors
	// (see Run) and, if Kube.Observe is wired to the same Recorder,
	// apiserver call health too. Optional, nil-checked, same convention as
	// MigrationPeer.
	Metrics *metrics.Recorder
	// edge caches the last policy list and drop counts for the VM edge.
	edge edgeCache
	// written remembers the network documents last written to FluxVM (see
	// recentWrite); reconcile goroutine only. failures holds the last error
	// of image imports and runtime restarts, to space their retries.
	written  map[string]writeRecord
	failures sync.Map
	// tenantDenies is namespace + NUL + tenant to the fence group's
	// deny CIDRs, refreshed at the start of reconcileNetworkResources.
	// Nil means no fence was listed; policy apply then posts spec as-is.
	tenantDenies map[string][]string
	// edgeEvents suppresses repeated edge Warning Events per Machine.
	edgeEvents edgeEventDedup
	// edgeBaseline scores each Machine's traffic against its own history.
	edgeBaseline edgeBaselineState
	// EdgeBaselinePath persists edgeBaseline across restarts; empty keeps
	// it in memory only.
	EdgeBaselinePath string
	// attest rate-limits capability labeling and guest report fetches.
	attest attestState
	// SysRoot is where confidential capability is read; empty is /sys.
	SysRoot string
	// CPUManagerState is kubelet's cpu_manager_state; empty uses the default path.
	CPUManagerState string
	// ReservedCPUs is the cpuset kept off the discovered pinnable set.
	// Empty refuses discovery, so no label is published.
	ReservedCPUs string
	pin          pinState
	// AttestCommand is the in-guest command that prints a base64 report
	// for {kind} and hex {data}; empty uses the go-sev-guest/go-tdx-guest
	// attest tool.
	AttestCommand string
	// Tracer, when Endpoint is set, emits opt-in OTLP/HTTP reconcile spans.
	Tracer *oteltrace.Tracer
	// CSISocketPath/CSIStagingDir/CSIPublishDir configure network-block
	// (CSI-backed) PersistentVolume support -- see internal/agent/csi.go
	// and internal/csinode. CSISocketPath empty (the default) means a
	// CSI-backed spec.volumes[0] is refused with a clear error rather
	// than silently failing; hostPath/local-backed volumes and plain
	// spec.image.path are entirely unaffected either way.
	CSISocketPath string
	CSIStagingDir string
	CSIPublishDir string
	// CSIChapSecretNamespace, when set, allows resolveCSIVolume to read a
	// PV's nodeStageSecretRef for CHAP -- but only Secrets in this exact
	// namespace. Empty (the default) refuses any secret ref, matching the
	// deliberate "no cluster-wide Secret get" posture documented in
	// SECURITY.md. Helm's node.csi.chap.enabled turns this on together
	// with a namespaced Role granting secrets get in the release namespace.
	CSIChapSecretNamespace string
	// ImageCacheDir configures spec.image.source support -- see
	// internal/agent/imageimport.go. Empty (the default) means a Machine
	// setting spec.image.source is refused with a clear error rather than
	// silently failing; spec.image.path and spec.volumes are entirely
	// unaffected either way. Same fail-closed convention as
	// CSISocketPath above.
	ImageCacheDir string
	// MaxImageDownloadBytes caps one spec.image.source.httpURL download; 0
	// means DefaultMaxImageDownloadBytes.
	MaxImageDownloadBytes int64
	// Exports is shared with the node relay, which serves only its entries.
	Exports *diskexport.Registry
	// ExportDir holds MachineExport copies converted to another format.
	ExportDir  string
	exportJobs sync.Map
	cloneJobs  sync.Map
	// activity holds the last activity sample per runtime ID.
	activity      sync.Map
	activityPrune atomic.Int64
	// UsageRefreshInterval is how often status.resourceUsage is written
	// when nothing else changes; 0 never does. See usage.go.
	UsageRefreshInterval time.Duration
	usage                usageRounds
	// healthProbed holds when each runtime's probes last ran.
	healthProbed healthLast
	// RegistryHTTP is the client spec.image.source.oci pulls use; nil
	// means http.DefaultClient.
	RegistryHTTP *http.Client
	// ThirdPartyCSIDrivers maps a CSI driver name (e.g.
	// "rbd.csi.ceph.com") to the Unix socket path kairon-node should dial
	// as its own generic CSI client for a spec.volumes[0] PV naming that
	// driver -- an explicit, operator-configured allowlist, never
	// automatic /var/lib/kubelet/plugins_registry/ discovery. See
	// docs/guides/machine-storage-thirdparty-csi.md for the scope this
	// covers. Empty/nil (the default) means a PV naming any driver other
	// than Kairon's own is still refused outright, exactly as before this
	// existed.
	ThirdPartyCSIDrivers map[string]string
	// ThirdPartyCSISecretNamespace is the only namespace a third-party PV's
	// nodeStageSecretRef / nodePublishSecretRef may point into. Empty
	// refuses any secret ref.
	ThirdPartyCSISecretNamespace string
	// LivenessLeaseNamespace, when set, makes Run renew this node's own
	// coordination.k8s.io/v1 Lease (internal/nodeliveness) once per
	// reconcile tick -- a real "I'm alive and reconciling" signal
	// kaironctl fence cross-checks against Node Ready before proceeding.
	// Empty (the default) disables this entirely: no Lease writes, no new
	// RBAC required, exactly kairon-node's behavior before this existed.
	// Same opt-in-via-namespace convention kairon-controller's own
	// leader election already established (KAIRON_CONTROLLER_NAMESPACE).
	LivenessLeaseNamespace string
	// LivenessLeaseDuration overrides nodeliveness.DefaultLeaseDuration
	// when non-zero.
	LivenessLeaseDuration time.Duration
	// NetworkDefaultDeny, when true, makes reconcileNetworkResources
	// (network.go) push DefaultAllow: false onto every Machine on this
	// node that isn't currently matched by any MachineNetworkPolicy/
	// NetworkSecurityGroup-derived policy -- closing the gap where such a
	// Machine is never touched at all and silently keeps FluxVM's native
	// defaultAllow: true. False (the default) is today's unchanged
	// behavior: an unmatched Machine is left alone. This is a coarse,
	// global toggle, not namespace-aware isolation -- turning it on with
	// no policies written yet cuts all VM-to-VM connectivity outright, the
	// same disruptive-if-flipped-blind posture webhook.enabled already
	// has, hence off by default. See docs/guides/network-policy.md.
	NetworkDefaultDeny bool
	// GuestDenyCIDRs are destinations denied to every guest on this node,
	// merged into each VM network policy kairon-node posts (see guestguard.go).
	// The chart sets the cloud metadata addresses by default
	// (node.guestMetadataGuard); empty (the binary default) adds nothing.
	GuestDenyCIDRs []string
	// guardIPv4Only is set once FluxVM refused the IPv6 entries of GuestDenyCIDRs.
	guardIPv4Only bool
	// AtlasRBDPools lists the Ceph pools this node may boot Atlas rbd-mode
	// volumes from. Empty refuses atlas.mode=rbd.
	AtlasRBDPools []string
	// csiConn caches the dialed connection to kairon-csi-node's local
	// Unix socket -- see csiNodeClient in csi.go. Safe unguarded for the
	// same reason guestIPCheckedAt below is: Reconcile only ever runs
	// single-goroutine, sequential.
	csiConn *grpc.ClientConn
	// thirdPartyCSIConns caches dialed connections to third-party CSI
	// driver sockets, keyed by driver name -- the same caching reasoning
	// csiConn has, just one connection per configured driver instead of a
	// single fixed one.
	thirdPartyCSIConns map[string]*grpc.ClientConn
	// guestIPCheckedAt tracks, per "namespace/name", the last time
	// projectNetworkStatus actually queried the guest agent for a Machine
	// that already has a resolved guestIP -- see guestAgentRecheckInterval
	// in network.go. Safe unguarded: Reconcile (and therefore every call
	// into projectNetworkStatus) runs machine-by-machine inside a single
	// goroutine, never concurrently (see Run's ticker loop below).
	guestIPCheckedAt map[string]time.Time
	// backups tracks MachineBackup/MachineBackupRestore disk copies
	// running in their own goroutines (see backup.go).
	backups backupJobs
	// Zero means the defaults in backup.go; tests shorten them.
	backupProgressEvery time.Duration
	backupStallTimeout  time.Duration
	cbt                 cbtState
	topology            topologyState
	// MemoryReclaim tunes the elastic-memory reclaim loop (memory.go).
	MemoryReclaim MemoryReclaimConfig
	memory        memoryState
	// PressureReport tunes the Node PSI publisher (pressure.go).
	PressureReport PressureReportConfig
	pressure       pressureState
	// VirtualNetwork configures VirtualNetwork sync and BGP (virtualnetwork.go).
	VirtualNetwork VirtualNetworkConfig
	vnet           vnetState
	// hibernationSweptAt throttles sweepMovedHibernations.
	rootDiskSweptAt    time.Time
	hibernationSweptAt time.Time
	sessions           agentSessionState
	// guests tracks guest-agent calls running off the loop (guestcalls.go).
	guests guestState
	// kick wakes Run's loop; nil outside Run.
	kick func()
}

// Reconcile runs one pass over this node's objects.
func (a *Agent) Reconcile(ctx context.Context) error {
	t := newPassTimer()
	err := a.reconcile(ctx, t)
	t.mark("rest")
	a.reportPass(t)
	return err
}

// backendOutageGrace is how long a machine keeps its phase while the FluxVM
// daemon refuses connections, so a service restart or upgrade does not flip
// healthy machines to Error. Past it the machine is reported as failed.
const backendOutageGrace = 2 * time.Minute

// ReasonFluxVMAuthRequired is the Ready condition reason while FluxVM answers
// 401/403: the token is missing, wrong or lacks the admin role. The message
// names --fluxvm-token-file and never contains the token.
const ReasonFluxVMAuthRequired = "FluxVMAuthRequired"

// keepPhaseDuringBackendOutage reports whether a reconcile error should leave
// the machine's phase alone: the FluxVM daemon refused the connection, the
// machine has an established phase, and the outage is still inside the grace
// period (measured from when Ready first went False for that reason).
func keepPhaseDuringBackendOutage(st model.MachineStatus, err error, now time.Time) bool {
	if fluxvm.IsAuthError(err) {
		// FluxVM is up and the guest is very likely fine; kairon just cannot
		// authenticate. Never turn that into a failed machine: the fix is a
		// token, and the Ready condition says so.
		return st.Phase != "" && st.Phase != "Error"
	}
	if st.Phase == "" || st.Phase == "Error" || !errors.Is(err, syscall.ECONNREFUSED) {
		return false
	}
	if c, ok := model.FindCondition(st.Conditions, "Ready"); ok && c.Status == "False" && c.Reason == "BackendUnavailable" {
		return now.Sub(c.LastTransitionTime) < backendOutageGrace
	}
	return true
}

func (a *Agent) reconcile(ctx context.Context, t *passTimer) error {
	selector := model.AssignedNodeLabelSelector(a.NodeName)
	machines, err := a.Kube.ListMachinesWithSelector(ctx, selector)
	if err != nil {
		return err
	}
	t.mark("list")
	a.memory.setMachines(machines)
	a.pruneGuestQueries(machines)
	activeEdgePrefixes := make(map[string]bool, len(machines))
	for _, m := range machines {
		if m.Spec.NodeName == a.NodeName {
			activeEdgePrefixes[m.Namespace()+"/"+m.Metadata.Name+"/"] = true
		}
	}
	a.edge.drops.Prune(activeEdgePrefixes)
	for _, m := range machines {
		// Defense in depth: never act on a Machine whose spec disagrees
		// with the assignment label (stale label / partial patch).
		if m.Spec.NodeName != a.NodeName {
			continue
		}
		span := a.Tracer.Start(ctx, "reconcile.machine", map[string]string{
			"kind": "machine", "namespace": m.Namespace(), "name": m.Metadata.Name,
		})
		started := time.Now()
		err := a.reconcileMachine(ctx, m)
		span.End(err)
		t.sawMachine(m.Namespace()+"/"+m.Metadata.Name, time.Since(started))
		if err != nil {
			a.Log.Error("machine reconcile failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
			if a.Metrics != nil {
				a.Metrics.ObserveReconcileItemError("machine")
			}
			status := m.Status
			status.NodeName = a.NodeName
			status.Message = err.Error()
			if keepPhaseDuringBackendOutage(m.Status, err, time.Now()) {
				// FluxVM is restarting or briefly down: the guest is very
				// likely fine, so say the node cannot see it instead of
				// reporting the machine as failed.
				reason := "BackendUnavailable"
				if fluxvm.IsAuthError(err) {
					reason = ReasonFluxVMAuthRequired
				}
				status.Conditions = model.SetCondition(status.Conditions, model.Condition{
					Type: "Ready", Status: "False", Reason: reason, Message: err.Error(),
				})
			} else {
				status.Phase = "Error"
				status.Conditions = model.SetCondition(status.Conditions, model.Condition{
					Type: "Ready", Status: "False", Reason: "ReconcileFailed", Message: err.Error(),
				})
			}
			if statusErr := a.patchMachineStatusIfChanged(ctx, m, status); statusErr != nil {
				a.Log.Error("machine status patch failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", statusErr)
			}
		}
	}
	t.mark("machines")
	if err := a.reconcileNetworkResources(ctx); err != nil {
		return err
	}
	t.mark("network")
	a.sweepMovedHibernations(ctx)
	a.sweepRootDisks(ctx)
	a.publishConfidentialCapability(ctx)
	a.publishPinnableCPUs(ctx)
	local := make(map[string]model.Machine, len(machines))
	for _, m := range machines {
		if m.Spec.NodeName == a.NodeName {
			local[m.Namespace()+"/"+m.Metadata.Name] = m
			a.offLoop("attest/"+m.Status.RuntimeID, func() { a.serveAttestation(ctx, m) })
		}
	}
	t.mark("node")
	if err := a.reconcileBackups(ctx, local); err != nil {
		a.Log.Error("machine backup reconcile failed", "error", err)
	}
	if err := a.reconcileExports(ctx, local); err != nil {
		a.Log.Error("machine export reconcile failed", "error", err)
	}
	a.sweepClones(local)
	t.mark("backups")
	a.reconcileAgentSessions(ctx)
	t.mark("sessions")
	migSelector := model.MigrationSourceNodeLabelSelector(a.NodeName)
	migrations, err := a.Kube.ListMachineMigrationsWithSelector(ctx, migSelector)
	if err != nil {
		// This lets a v0.2 node binary coexist during a rolling CRD upgrade.
		if kube.IsNotFound(err) {
			return nil
		}
		return err
	}
	defer t.mark("migrations")
	for _, migration := range migrations {
		if migration.Status.SourceNode != a.NodeName {
			continue
		}
		span := a.Tracer.Start(ctx, "reconcile.migration", map[string]string{
			"kind": "migration", "namespace": migration.Namespace(), "name": migration.Metadata.Name,
		})
		err := a.reconcileMigration(ctx, migration)
		span.End(err)
		if err != nil && kube.IsTransient(err) {
			// Failing here would orphan a transfer QEMU is still running.
			a.Log.Warn("migration reconcile hit a transient error; retrying next tick", "namespace", migration.Namespace(), "migration", migration.Metadata.Name, "error", err)
			if a.Metrics != nil {
				a.Metrics.ObserveReconcileItemError("migration")
			}
			continue
		}
		if err != nil {
			status := migration.Status
			status.Phase = "Failed"
			status.Message = err.Error()
			a.Log.Error("migration reconcile failed", "namespace", migration.Namespace(), "migration", migration.Metadata.Name, "error", err)
			if a.Metrics != nil {
				a.Metrics.ObserveReconcileItemError("migration")
			}
			if statusErr := a.Kube.PatchMachineMigrationStatus(ctx, migration.Namespace(), migration.Metadata.Name, status); statusErr != nil {
				a.Log.Error("migration status patch failed", "namespace", migration.Namespace(), "migration", migration.Metadata.Name, "error", statusErr)
			}
		}
	}
	return nil
}

// reconcileMachine converges one Machine, staying out of the way of an
// operation that is stopping and starting its runtime on purpose.
func (a *Agent) reconcileMachine(ctx context.Context, m model.Machine) error {
	if id := m.Status.RuntimeID; id != "" {
		release, ok := a.Flux.TryLockRuntime(id, "reconcile")
		if !ok {
			return a.reportHeld(ctx, m, heldRestoring, "a checkpoint restore is in progress")
		}
		defer release()
	}
	if m.Metadata.DeletionTimestamp == nil {
		if hold, ok := model.ActiveRuntimeHold(m.Metadata, time.Now()); ok {
			return a.reportRuntimeHold(ctx, m, hold)
		}
	}
	return a.convergeMachine(ctx, m)
}

func (a *Agent) convergeMachine(ctx context.Context, m model.Machine) error {
	if m.Metadata.DeletionTimestamp != nil {
		inFlight, err := a.migrationInFlightFor(ctx, m)
		if err != nil {
			return fmt.Errorf("check in-flight migrations before cleanup: %w", err)
		}
		if inFlight {
			return fmt.Errorf("refusing to delete the FluxVM runtime for %s/%s while a MachineMigration targeting it is still in flight; will retry once it reaches a terminal phase", m.Namespace(), m.Metadata.Name)
		}
		return a.cleanup(ctx, m)
	}
	if !model.HasFinalizer(m, model.Finalizer) {
		meta := model.AddFinalizerMeta(m.Metadata.Finalizers, model.Finalizer, m.Metadata.ResourceVersion)
		if err := a.Kube.PatchMachine(ctx, m.Namespace(), m.Metadata.Name, map[string]any{"metadata": meta}); err != nil {
			return err
		}
	}
	// Taken before the disk resolution below rewrites spec.image.
	imageKey := model.RootImageKey(m.Spec.Image)
	if m.DesiredPowerState() == "Stopped" {
		return a.ensureStopped(ctx, m)
	}
	if m.DesiredPowerState() == "Paused" {
		return a.ensurePaused(ctx, m)
	}
	if m.DesiredPowerState() == "Halted" {
		return a.ensureHalted(ctx, m)
	}
	// Covers every way back to running: a start, a resume from hibernation
	// and a runtime created again after Stopped deleted it.
	if m.DesiredPowerState() == "Running" {
		blocker, err := controller.RestartBlocker(ctx, a.Kube, m)
		if err != nil {
			return fmt.Errorf("check MachineQuota before starting: %w", err)
		}
		if blocker != "" {
			return a.reportHeld(ctx, m, heldQuota, "not starting: "+blocker)
		}
	}
	if m.AwaitingRestart() && !m.RestartAdmitted() {
		message := "waiting for kairon-controller to admit the start"
		if r := m.Status.Restart; r != nil && r.Message != "" {
			message = "not starting: " + r.Message
		}
		return a.reportHeld(ctx, m, heldCapacity, message)
	}
	if m.DesiredPowerState() == model.PowerStateHibernated {
		observe, err := a.ensureHibernated(ctx, m)
		if !observe || err != nil {
			return err
		}
		// The hibernate failed and the VM still runs: observe it below.
	}
	// Rehearsal copies may run only with the node-side isolation guard.
	// Stop an existing copy if the bridge/guard changes between ticks.
	if m.Metadata.Labels[rehearsal.RunLabel] != "" {
		guardErr := rehearsal.CheckBridge(ctx, m.Spec.Network.Bridge)
		node, nodeErr := a.Kube.GetNode(ctx, a.NodeName)
		if nodeErr != nil || node.Metadata.Annotations[rehearsal.ReservationAnnotation] != m.Metadata.Labels[rehearsal.RunLabel] {
			guardErr = errors.Join(nodeErr, fmt.Errorf("rehearsal node reservation is missing or owned by another run"))
		}
		if m.Metadata.Annotations[rehearsal.GuardAnnotation] != "v1" || m.Spec.Network.Mode != "tap" || m.Spec.Network.NetNS || m.Spec.Network.VirtualNetwork != nil || len(m.Spec.Network.ExtraInterfaces) != 0 || len(m.Spec.Network.Forwards) != 0 {
			guardErr = fmt.Errorf("invalid rehearsal network or missing v1 guard annotation")
		}
		if guardErr != nil {
			rec, stopErr := a.current(ctx, m)
			if stopErr == nil && rec != nil {
				_, stopErr = a.Flux.Stop(ctx, rec.ID())
			}
			return errors.Join(guardErr, stopErr)
		}
	}
	// A template-based sandbox boots from FluxVM's own pre-baked template
	// spec, not spec.image/spec.volumes at all -- skip resolving a boot
	// disk entirely rather than demanding one that would just be ignored.
	// A plain (non-template) sandbox still needs one, same as any other
	// Machine. Likewise, spec.image.catalogName is a FluxVM catalog alias,
	// never a filesystem path kairon-node itself needs to resolve or fence
	// against --image-root.
	// A container sandbox (spec.sandbox.oci) has no boot disk either: its
	// root is the OCI image, mounted by FluxVM's own init.
	usingSandboxTemplate := m.Spec.Sandbox != nil && (m.Spec.Sandbox.TemplateName != "" || m.Spec.Sandbox.OCI != nil)
	usingCatalogImage := m.Spec.Image.CatalogName != ""
	cloned := false
	if m.Metadata.Annotations[model.AnnotationCloneFrom] != "" && !usingSandboxTemplate {
		path, ready, err := a.cloneBootDisk(ctx, m)
		if err != nil {
			return err
		}
		if !ready {
			status := m.Status
			status.Phase = "Pending"
			status.NodeName = a.NodeName
			status.Message = "copying the disk of machine/" + m.Metadata.Annotations[model.AnnotationCloneFrom]
			status.Conditions = model.SetCondition(status.Conditions, model.Condition{
				Type: "Ready", Status: "False", Reason: "CloningDisk", Message: status.Message,
			})
			return a.patchMachineStatusIfChanged(ctx, m, status)
		}
		m.Spec.Image = model.ImageSpec{Path: path, DiskSize: m.Spec.Image.DiskSize}
		usingCatalogImage, cloned = false, true
	}
	var volStatus csiVolumeStatus
	var dataDisks []fluxvm.DataDisk
	if !usingSandboxTemplate && !usingCatalogImage {
		if err := model.ValidateRootImage(m.Spec.Image); err != nil {
			return err
		}
		if m.Spec.Image.ImageRef != "" && m.Spec.Image.Source == nil {
			return fmt.Errorf("spec.image.imageRef %q is not resolved yet (kairon-controller pins it from the MachineImage)", m.Spec.Image.ImageRef)
		}
		// seedPath is what an empty spec.volumes[0] boot disk is seeded from.
		var seedPath string
		if m.Spec.Image.Source != nil {
			cachedPath, err := a.resolveImageSource(ctx, m)
			if err != nil {
				return err
			}
			if m.Spec.Image.Source.NeedsImport() {
				var imported importedImage
				if imported, err = a.resolveImportedImage(ctx, m, cachedPath); err != nil {
					return err
				}
				cachedPath, dataDisks = imported.Image, imported.dataDisks()
			}
			m.Spec.Image.Path, seedPath = cachedPath, cachedPath
		} else if m.Spec.Image.Blank && len(m.Spec.Volumes) == 0 {
			base, err := a.blankBase()
			if err != nil {
				return err
			}
			m.Spec.Image.Path = base
		}
		bootDisk, rbdBoot, err := a.resolveAtlasRBDBoot(m)
		if err != nil {
			return err
		}
		var vs csiVolumeStatus
		if rbdBoot {
			m.Spec.Image.Storage = fluxvm.StorageCephRBDInPlace
		} else if bootDisk, vs, err = a.resolveBootDiskPath(ctx, m); err != nil {
			return err
		}
		if !rbdBoot && len(m.Spec.Volumes) > 0 && (!m.Spec.Volumes[0].ReadOnly || vs.sharedByNodes()) {
			// The volume is the disk. A qcow2 overlay would keep the guest's
			// writes beside the runtime, and Stop deletes them with it.
			// readOnly asks for exactly that throwaway copy.
			m.Spec.Image.Storage = fluxvm.StorageShared
		}
		if bootDisk == "" {
			return fmt.Errorf("spec.image.path or spec.volumes[0] is required")
		}
		if !rbdBoot && len(m.Spec.Volumes) > 0 && (m.Spec.Image.Source != nil || m.Spec.Image.Blank) {
			var sizeGiB uint64
			if m.Spec.Image.DiskSize != "" {
				sizeGiB, _ = model.ParseDiskSizeGiB(m.Spec.Image.DiskSize)
			}
			if err := populateBootVolume(bootDisk, seedPath, sizeGiB, m.Spec.Image.Storage == fluxvm.StorageShared); err != nil {
				return err
			}
		}
		if len(m.Spec.Volumes) == 0 && m.Spec.Image.Source == nil && !m.Spec.Image.Blank && !cloned {
			// Only fence plain spec.image.path against ImageRoot -- a
			// PVC-resolved path already went through a stronger gate (the PVC
			// had to exist and be Bound, not just be a string any Machine
			// author could type in), and a Source-resolved path is
			// kairon-node's own cache directory, not something a Machine
			// author supplied, so the same node-local directory allowlist
			// doesn't apply to either.
			if err := a.validateImagePath(m); err != nil {
				return err
			}
		}
		m.Spec.Image.Path = bootDisk
		volStatus = vs
	}

	if !usingSandboxTemplate {
		m.Spec.Cdroms = append([]model.MachineCdrom(nil), m.Spec.Cdroms...)
		if err := a.resolveCdroms(ctx, &m); err != nil {
			return err
		}
	}

	var sharedFolders []fluxvm.SharedFolder
	if !usingSandboxTemplate {
		var err error
		sharedFolders, err = a.resolveDataVolumes(ctx, m)
		if err != nil {
			return err
		}
	}

	rec, err := a.current(ctx, m)
	if err != nil {
		return err
	}
	rec, handled, err := a.resumeGate(ctx, m, rec)
	if handled || err != nil {
		return err
	}
	if blocked, err := a.rootDiskGate(ctx, m, rec, imageKey); blocked || err != nil {
		return err
	}
	if rec == nil && model.AnnotationTrue(m.Metadata, model.AnnotationAdoptOnly) {
		status := m.Status
		status.Phase = "Blocked"
		status.NodeName = a.NodeName
		status.Message = "adopt-only cutover guard: incoming FluxVM runtime was not found; refusing to create a duplicate VM"
		status.Conditions = model.SetCondition(status.Conditions, model.Condition{
			Type: "Ready", Status: "False", Reason: "IncomingRuntimeMissing", Message: status.Message,
		})
		return a.patchMachineStatusIfChanged(ctx, m, status)
	}
	pendingRestart := restartRequest(m)
	if pendingRestart != "" && rec != nil && normalizePhase(rec.Status) == "Running" {
		inFlight, err := a.migrationInFlightFor(ctx, m)
		if err != nil {
			return fmt.Errorf("check in-flight migrations before restart: %w", err)
		}
		if !inFlight {
			a.Log.Info("restart requested; stopping runtime", "namespace", m.Namespace(), "machine", m.Metadata.Name, "runtimeID", rec.ID(), "request", pendingRestart)
			if rec, err = a.Flux.Stop(ctx, rec.ID()); err != nil {
				return fmt.Errorf("restart: stop runtime: %w", err)
			}
		}
	}
	freshlyCreated := rec == nil
	// Before every path that creates or starts the runtime.
	if freshlyCreated || normalizePhase(rec.Status) != "Running" {
		if err := a.checkContainerMounts(m); err != nil {
			return err
		}
	}
	restarted := false
	switch {
	case freshlyCreated && m.Metadata.Annotations[model.AnnotationForkFrom] != "":
		rec, err = a.forkRuntime(ctx, m)
		if err != nil {
			return err
		}
		a.Log.Info("forked runtime", "machine", m.Metadata.Name, "parent", m.Metadata.Annotations[model.AnnotationForkFrom], "runtimeID", rec.ID())
	case freshlyCreated && m.Spec.Sandbox != nil:
		var boot model.Machine
		boot, err = a.withSecretCloudInit(ctx, withBootResources(m))
		if errors.Is(err, errCloudInitSecret) {
			return a.reportWaitingForCloudInit(ctx, m, err)
		}
		if m.Spec.Network.StaticIP != nil {
			return fmt.Errorf("spec.network.staticIP does not apply to a sandbox")
		}
		if usingSandboxTemplate && m.Spec.CloudInit.SecretRef != nil {
			return fmt.Errorf("spec.cloudInit does not apply to a sandbox template or OCI image")
		}
		rec, err = a.Flux.CreateSandboxForMachine(ctx, boot)
		err = hideCloudInit(m, err)
		if fluxvm.IsCreatePending(err) {
			return a.reportCreating(ctx, m, nil, volStatus, err)
		}
		if err != nil {
			return err
		}
		a.Log.Info("created sandbox runtime", "machine", m.Metadata.Name, "runtimeID", rec.ID())
	case freshlyCreated:
		// Before anything is allocated or attached for a VM that cannot boot yet.
		secretBoot, err := a.withSecretCloudInit(ctx, m)
		if errors.Is(err, errCloudInitSecret) {
			return a.reportWaitingForCloudInit(ctx, m, err)
		}
		if why, err := a.staticIPHeldBy(ctx, m); err != nil {
			return err
		} else if why != "" {
			return a.reportStaticIPConflict(ctx, m, why)
		}
		if err := model.ValidateCiliumAttach(m.Spec.Network); err != nil {
			return err
		}
		if m.Spec.Network.CiliumAttach {
			podUID := m.Spec.Network.PodUID
			if podUID == "" && m.Status.Network != nil && m.Status.Network.Cilium != nil {
				podUID = m.Status.Network.Cilium.ExternalWorkloadUID
			}
			if podUID == "" {
				return fmt.Errorf("ciliumAttach: awaiting CiliumExternalWorkload UID (controller has not projected podUID yet)")
			}
			m.Spec.Network.PodUID = podUID
		}
		vfioDevices, err := a.resolveVFIODevices(ctx, m)
		if err != nil {
			return err
		}
		topologyDevices, err := a.topologyVFIODevices(ctx, m)
		if err != nil {
			return err
		}
		vfioDevices = mergeBDFs(vfioDevices, topologyDevices)
		if err := model.ValidateMachineVirtualNetwork(m.Spec.Network); err != nil {
			return err
		}
		if err := a.attachVirtualNetwork(ctx, &m); err != nil {
			return err
		}
		boot := m
		if m.Spec.TopologyAllocation == nil || len(m.Spec.TopologyAllocation.NUMANodes) == 0 {
			// Hotplugged vCPUs and DIMMs are not NUMA-bound, so a bound
			// Machine always boots at its allocated size.
			boot = withBootResources(m)
		}
		boot.Spec.CloudInit = secretBoot.Spec.CloudInit
		rec, err = a.Flux.CreateWithVFIO(ctx, boot, a.DefaultBackend, vfioDevices, sharedFolders, dataDisks)
		err = hideCloudInit(m, err)
		if fluxvm.IsCreatePending(err) {
			return a.reportCreating(ctx, m, nil, volStatus, err)
		}
		if err != nil {
			return err
		}
		a.Log.Info("created runtime", "machine", m.Metadata.Name, "runtimeID", rec.ID(), "vfioDevices", vfioDevices)
	case strings.EqualFold(rec.Status, "Paused") && m.DesiredPowerState() == "Running":
		// The only path back from Paused: ensurePaused above only ever
		// pauses, it's this branch (reached once spec.powerState is
		// edited back to Running) that resumes.
		rec, err = a.Flux.Resume(ctx, rec.ID())
		if err != nil {
			return err
		}
	case normalizePhase(rec.Status) == "Stopped" && m.DesiredPowerState() != "Stopped":
		// Reached only with DesiredPowerState() == "Running" -- Stopped,
		// Paused, and Halted all early-return above, before this chain.
		// Two distinct real callers land here:
		//  1. The normal Halted -> Running resume path: ensureHalted left
		//     the runtime FluxVM-stopped with its record kept, and the
		//     Machine spec was edited back to powerState: Running.
		//  2. A self-healing safety net: fluxvm.Client.RestoreSnapshot's
		//     own internal stop-then-start-from-snapshot orchestration
		//     also leaves a runtime FluxVM-stopped-with-record-kept if it
		//     dies between the two steps -- recovering here restarts
		//     from the VM's last-known-good disk state, not the snapshot
		//     itself (RestoreSnapshot isn't retried automatically). A
		//     real external VMM crash, if FluxVM ever reports that the
		//     same way, would end up here too.
		// Both cases call the exact same FluxVM route (plain Start,
		// reusing FluxVM's own kept config) -- there is no way, or need,
		// to distinguish which of the three actually happened. A restore
		// still in progress is not one of them: see mayStart.
		if ok, err := a.mayStart(ctx, m, rec); !ok || err != nil {
			return err
		}
		rec, err = a.Flux.Start(ctx, rec.ID())
		if err != nil {
			return err
		}
		restarted = true
	case strings.EqualFold(rec.Status, "failed") && m.DesiredPowerState() != "Stopped":
		// FluxVM keeps the record of a create or start that failed (a
		// host-side error, or a VMM that died), so without this the
		// Machine would sit in Unknown after the cause is fixed.
		ok, err := a.mayRestartFailedRuntime(ctx, m)
		if err != nil {
			return err
		}
		if !ok {
			break
		}
		failedID, reason := rec.ID(), rec.Error
		// Report the last failure until a retry is due instead of starting
		// the runtime again on every resync.
		if err := a.recentFailure("start/"+failedID, startRetryDelay); err != nil {
			return err
		}
		if ok, err := a.mayStart(ctx, m, rec); !ok || err != nil {
			return err
		}
		a.Log.Warn("restarting failed runtime", "machine", m.Metadata.Name, "runtimeID", failedID, "error", rec.Error)
		rec, err = a.Flux.Start(ctx, failedID)
		if fluxvm.IsDiskGone(err) {
			// Nothing on the record to keep; FluxVM never deletes a
			// shared or in-place disk. The next tick creates afresh.
			if derr := a.Flux.Delete(ctx, failedID); derr != nil {
				return derr
			}
			a.Log.Warn("deleted failed runtime with no disk; recreating", "machine", m.Metadata.Name, "runtimeID", failedID)
			if reason != "" {
				// Why the create failed says what to fix; the missing disk
				// is only its consequence.
				return fmt.Errorf("%s (creating the runtime again)", reason)
			}
			return err
		}
		if err != nil {
			a.rememberFailure("start/"+failedID, err)
			return err
		}
		restarted = true
	}
	if isCreating(rec) {
		// Nothing can be hot-added to, probed or measured on it yet.
		return a.reportCreating(ctx, m, rec, volStatus, nil)
	}
	if !freshlyCreated && !usingSandboxTemplate {
		if rec, err = a.ejectRemovedCdroms(ctx, m, rec); err != nil {
			return err
		}
	}
	// Prune whatever CSI volume this Machine had staged/published *before*
	// this tick -- using m.Status, not the not-yet-committed status below
	// -- before it's overwritten by volStatus and lost. Fails closed: an
	// error here returns before status.Volume* is ever set to volStatus,
	// so the previous (still-accurate, still-mounted) volume keeps being
	// reported and this is retried next tick rather than silently
	// orphaning a live CSI attachment. See pruneStaleCSIVolume's own doc
	// comment.
	if err := a.pruneStaleCSIVolume(ctx, m, volStatus); err != nil {
		return err
	}
	status := m.Status
	status.Phase = normalizePhase(rec.Status)
	// Kept until a runtime exists: a slow first create still needs it.
	if status.Phase != "Stopped" && status.Phase != "Halted" && rec.ID() != "" {
		status.Restart = nil
	}
	status.NodeName = a.NodeName
	status.RuntimeID = rec.ID()
	if freshlyCreated {
		// A new disk, if any was recorded for an earlier one.
		status.RootDisk = nil
	}
	a.recordRootDisk(m, &status, rec, imageKey)
	if rec.Backend != "" {
		status.Backend = rec.Backend
	}
	status.GuestIP = rec.GuestIP
	status.Message = ""
	status.ShutdownDeadline = ""
	status.Container = a.containerStatus(ctx, m, rec)
	if c := status.Container; c != nil && c.InitError != "" {
		status.Message = "container init failed: " + c.InitError
	}
	if pendingRestart != "" && (freshlyCreated || restarted) {
		status.LastRestartRequest = pendingRestart
	}
	if rec.Hibernation == nil && status.Hibernation != nil {
		status.Hibernation = nil
		status.Conditions = model.SetCondition(status.Conditions, model.Condition{
			Type: "Hibernated", Status: "False", Reason: "Resumed",
		})
	}
	status.Conditions = bootVolumeCondition(status.Conditions, m, rec)
	status.VolumeStagingPath = volStatus.StagingPath
	status.VolumePublishPath = volStatus.PublishPath
	status.VolumeHandle = volStatus.VolumeID
	status.VolumeDriver = volStatus.Driver
	var (
		appliedVCPUs     uint32
		appliedMemoryMiB uint64
		hotplugErr       error
	)
	if restarted {
		appliedVCPUs, appliedMemoryMiB, hotplugErr = a.reconcileHotplugAfterRestart(ctx, m, rec)
	} else {
		appliedVCPUs, appliedMemoryMiB, hotplugErr = a.reconcileHotplug(ctx, m, rec, freshlyCreated)
	}
	status.AppliedVCPUs = appliedVCPUs
	status.AppliedMemoryMiB = appliedMemoryMiB
	if freshlyCreated {
		// The create call just carried spec.network.forwards.
		status.AppliedForwards = append([]model.PortForward(nil), m.Spec.Network.Forwards...)
		status.AppliedForwardsRecorded = true
	} else if rec != nil {
		var fwErr error
		status.AppliedForwards, status.AppliedForwardsRecorded, fwErr = a.reconcileForwards(ctx, m, rec)
		if fwErr != nil && !errors.Is(fwErr, fluxvm.ErrForwardsUnsupported) {
			a.Log.Error("port forward reconcile failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", fwErr)
		}
	}
	if hotplugErr != nil {
		a.Log.Error("hotplug reconcile failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", hotplugErr)
		status.Message = hotplugErr.Error()
	}
	attachedDisks, diskVolumes, attachedIfaces, devErr := a.reconcileDevices(ctx, m, rec)
	if egressErr := a.reconcileEgress(ctx, m, rec); egressErr != nil {
		devErr = errors.Join(devErr, egressErr)
	}
	status.AttachedDisks = attachedDisks
	status.DiskVolumes = diskVolumes
	if cond, ok := a.storagePathsCondition(status); ok {
		status.Conditions = model.SetCondition(status.Conditions, cond)
	}
	status.AttachedInterfaces = attachedIfaces
	if err := a.reconcileRootDiskGrowth(ctx, m, rec, &status, freshlyCreated); err != nil {
		devErr = errors.Join(devErr, err)
	}
	if devErr != nil {
		a.Log.Error("device hotplug reconcile failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", devErr)
		status.Message = devErr.Error()
	}
	if freshlyCreated || restarted || m.Status.AppliedTopology == nil || m.Status.NodeName != a.NodeName {
		status.AppliedTopology = a.appliedTopology(ctx, m, rec, mergeBDFs(rec.Request.VFIODevices, nil))
	}
	forceThrottles := freshlyCreated || restarted || m.Status.NodeName != a.NodeName
	appliedThrottles, throttleErr := a.reconcileDiskThrottles(ctx, m, rec, status.AttachedDisks, forceThrottles)
	status.AppliedDiskThrottles = appliedThrottles
	if throttleErr != nil {
		a.Log.Error("disk throttle reconcile failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", throttleErr)
		status.Message = throttleErr.Error()
	}
	appliedLimits, limitsErr := a.reconcileResourceLimits(ctx, m, rec)
	status.AppliedResourceLimits = appliedLimits
	if limitsErr != nil {
		a.Log.Error("resource limits reconcile failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", limitsErr)
		status.Message = limitsErr.Error()
	}
	a.recordRuntimeConfigCondition(ctx, m, &status, errors.Join(hotplugErr, devErr, throttleErr, limitsErr))
	a.recordRuntimeControlCondition(ctx, m, &status, rec)
	recordHibernationSupport(m, &status, rec)
	carryHibernateFailure(m, &status)
	// ResourceUsage is volatile: it does not make the status differ, and is
	// written on its own only every UsageRefreshInterval (see usage.go).
	usage := a.sampleUsage(ctx, rec.ID(), &status)
	if usage != nil && a.Metrics != nil {
		a.Metrics.ObserveMachineUsageFreshness(m.Namespace(), m.Metadata.Name)
	}
	a.holdBootUsage(m, freshlyCreated || restarted, &status, time.Now())
	a.observeActivity(m, rec, usage, &status, time.Now())
	if err := a.projectNetworkStatus(ctx, m, rec, &status); err != nil {
		return err
	}
	if m.Spec.GuestAgent.Enabled {
		// One key: a thaw never overtakes the freeze before it.
		a.offLoop("freeze/"+rec.ID(), func() {
			a.reconcileGuestQuiesce(ctx, m, rec)
			a.reconcileGuestFreeze(ctx, m, rec, time.Now())
		})
	}
	appliedServiceFabric, err := a.reconcileServiceFabric(ctx, m, status.GuestIP)
	if err != nil {
		return err
	}
	status.AppliedServiceFabricMemberships = appliedServiceFabric
	ready, readyReason, readyMsg := a.observeHealth(ctx, m, rec, &status, time.Now())
	readyVal := readyStatus(status.Phase)
	if status.Phase == "Running" && !ready {
		readyVal = "False"
	}
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: "Ready", Status: readyVal, Reason: readyReason, Message: readyMsg,
	})
	return a.patchMachineStatusIfChanged(ctx, m, status)
}

func (a *Agent) validateImagePath(m model.Machine) error {
	if a.ImageRoot == "" {
		return nil
	}
	root, err := filepath.Abs(a.ImageRoot)
	if err != nil {
		return fmt.Errorf("resolve image root: %w", err)
	}
	img, err := filepath.Abs(m.Spec.Image.Path)
	if err != nil {
		return fmt.Errorf("resolve image path: %w", err)
	}
	// Follow symlinks so a link inside the root that points elsewhere cannot
	// escape it. A path that does not exist yet is resolved through its
	// deepest existing ancestor, so it is compared in the same form as the
	// root even when the root itself sits behind a symlink.
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	img = evalExistingPrefix(img)
	rel, err := filepath.Rel(root, img)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("image path %q is outside allowed root %q", m.Spec.Image.Path, a.ImageRoot)
	}
	return nil
}

// evalExistingPrefix resolves symlinks in the longest existing prefix of p
// and appends the not-yet-existing remainder unchanged.
func evalExistingPrefix(p string) string {
	rest := ""
	for cur := p; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

func (a *Agent) current(ctx context.Context, m model.Machine) (*fluxvm.Record, error) {
	if m.Status.RuntimeID != "" {
		if rec, err := a.Flux.Get(ctx, m.Status.RuntimeID); err == nil {
			return rec, nil
		}
	}
	return a.Flux.LookupByName(ctx, m.RuntimeName())
}

func (a *Agent) ensureStopped(ctx context.Context, m model.Machine) error {
	rec, err := a.current(ctx, m)
	if err != nil {
		return err
	}
	if wait, err := a.awaitGuestShutdown(ctx, m, rec, time.Now()); wait || err != nil {
		return err
	}
	keep := keepsRuntime(m, rec)
	if keep {
		// Power off only: the record and its disk stay, as with Halted.
		if normalizePhase(rec.Status) != "Stopped" {
			if rec, err = a.Flux.Stop(ctx, rec.ID()); err != nil {
				return err
			}
		}
		if rec.Hibernation != nil {
			if rec, err = a.Flux.DiscardHibernation(ctx, rec.ID()); err != nil {
				return fmt.Errorf("discard hibernation: %w", err)
			}
		}
	} else if rec != nil && rec.ID() != "" {
		if err := a.Flux.Delete(ctx, rec.ID()); err != nil {
			return err
		}
	}
	if !keep && m.Status.Phase != "Stopped" {
		if err := a.releaseMediatedDevices(ctx, m); err != nil {
			return err
		}
	}
	// Deregister before status.guestIP is cleared below -- once it's gone
	// from status there's nothing left to tell FluxVM's Service Fabric to
	// remove. Fails closed: a real error here returns before the status
	// patch below runs, so this Machine keeps reporting its old Running
	// status (not falsely Stopped) and gets retried next tick rather than
	// silently leaving a now-dead backend registered. See
	// deregisterServiceFabric's own doc comment.
	if err := a.deregisterServiceFabric(ctx, m); err != nil {
		return fmt.Errorf("deregister service fabric membership: %w", err)
	}
	status := m.Status
	status.Phase = "Stopped"
	status.NodeName = a.NodeName
	status.RuntimeID = ""
	if keep {
		status.RuntimeID = rec.ID()
		a.recordRootDisk(m, &status, rec, model.RootImageKey(m.Spec.Image))
	} else if d := status.RootDisk; d != nil && d.NodeName == a.NodeName && !m.KeepsRootDisk() {
		// Discarded. Another node's disk is left for that node to remove,
		// and a disk that is merely missing stays recorded.
		status.RootDisk = nil
	}
	status.ShutdownDeadline = ""
	status.Restart = nil
	status.Hibernation = nil
	status.GuestIP = ""
	status.Network = nil
	status.Message = ""
	status.AppliedServiceFabricMemberships = nil
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: "Ready", Status: "False", Reason: "PoweredOff",
	})
	carryHibernateFailure(m, &status)
	return a.patchMachineStatusIfChanged(ctx, m, status)
}

// ensurePaused suspends an already-running Machine's guest CPUs via
// FluxVM's real QMP pause (or backend equivalent -- backend-agnostic,
// unlike hotplug) -- RAM and device state stay fully resident, unlike
// ensureStopped's full teardown. Deliberately does not create a runtime
// that doesn't exist yet: pausing is only meaningful for a Machine
// that's already been realized against FluxVM at least once (the same
// "pause an existing VMI" semantics KubeVirt's own virtctl pause has,
// not "create one paused from the start").
func (a *Agent) ensurePaused(ctx context.Context, m model.Machine) error {
	rec, err := a.current(ctx, m)
	if err != nil {
		return err
	}
	status := m.Status
	if isCreating(rec) {
		return nil // pause it once it runs
	}
	if rec == nil || normalizePhase(rec.Status) == "Stopped" {
		// Start paused (kaironctl start --paused): boot the runtime through
		// the normal Running path, then pause it in this same pass.
		boot := m
		boot.Spec.PowerState = "Running"
		if err := a.convergeMachine(ctx, boot); err != nil {
			return err
		}
		if rec, err = a.current(ctx, m); err != nil {
			return err
		}
		if rec == nil || isCreating(rec) || normalizePhase(rec.Status) == "Stopped" {
			// The pass above reported why: still being created, or waiting.
			return nil
		}
	}
	if !strings.EqualFold(rec.Status, "Paused") {
		rec, err = a.Flux.Pause(ctx, rec.ID())
		if err != nil {
			return err
		}
	}
	status.Phase = normalizePhase(rec.Status)
	status.Restart = nil
	status.NodeName = a.NodeName
	status.RuntimeID = rec.ID()
	a.recordRootDisk(m, &status, rec, model.RootImageKey(m.Spec.Image))
	status.GuestIP = rec.GuestIP
	status.Message = ""
	a.recordRuntimeControlCondition(ctx, m, &status, rec)
	carryHibernateFailure(m, &status)
	// A paused VM still holds its memory: keep sampling it, and never carry
	// a figure from before the pause into it.
	if a.sampleUsage(ctx, rec.ID(), &status) == nil && m.Status.Phase != status.Phase {
		status.ResourceUsage = nil
	}
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: "Ready", Status: "False", Reason: "Paused",
	})
	return a.patchMachineStatusIfChanged(ctx, m, status)
}

// ensureHalted powers a Machine off via FluxVM's real Stop (the VMM
// process terminates, guest RAM is lost) while FluxVM keeps its own VM
// record and disk intact -- a genuinely different operation from
// ensureStopped's full teardown (FluxVM DELETE, status.runtimeID
// cleared, the runtime rebuilt from spec on the next Running). Frees the
// node's resident RAM/CPU the same way Stopped does (unlike Paused,
// which keeps the VMM process alive and still counts against scheduler
// capacity -- see countAssigned in internal/controller/controller.go),
// but keeps FluxVM's own last-applied VM config so the reconcile
// self-healing branch above (rec.Status normalizes to Stopped, desired
// is Running) can bring it back via a plain Start rather than a full
// Kairon-side recreate. Only a single-hop resume back to Running is
// handled directly -- the same convention ensurePaused's own doc comment
// establishes for Paused; Halted -> Paused isn't special-cased here, go
// through Running first.
func (a *Agent) ensureHalted(ctx context.Context, m model.Machine) error {
	rec, err := a.current(ctx, m)
	if err != nil {
		return err
	}
	status := m.Status
	if rec == nil {
		status.Phase = "Pending"
		status.NodeName = a.NodeName
		status.Message = "cannot halt: no existing runtime -- set powerState to Running first, then Halted"
		status.Conditions = model.SetCondition(status.Conditions, model.Condition{
			Type: "Ready", Status: "False", Reason: "NoRuntime", Message: status.Message,
		})
		return a.patchMachineStatusIfChanged(ctx, m, status)
	}
	if wait, err := a.awaitGuestShutdown(ctx, m, rec, time.Now()); wait || err != nil {
		return err
	}
	if normalizePhase(rec.Status) != "Stopped" {
		rec, err = a.Flux.Stop(ctx, rec.ID())
		if err != nil {
			return err
		}
	}
	// Halted boots from disk on the next Running, so a saved state from
	// Hibernated must not be resumed later.
	if rec.Hibernation != nil {
		if rec, err = a.Flux.DiscardHibernation(ctx, rec.ID()); err != nil {
			return fmt.Errorf("discard hibernation: %w", err)
		}
	}
	// Same reasoning and fail-closed posture as ensureStopped's own call:
	// Halted's guest is powered off just the same (only the runtime
	// record is kept, for a plain Start back to Running), so it's just as
	// stale a Service Fabric backend once status.guestIP below is
	// cleared. See deregisterServiceFabric's own doc comment.
	if err := a.deregisterServiceFabric(ctx, m); err != nil {
		return fmt.Errorf("deregister service fabric membership: %w", err)
	}
	// Deliberately not normalizePhase(rec.Status) -- FluxVM's own Stop
	// reports the same raw status ("stopped"/"exited") ensureStopped's
	// full-teardown path does, but Halted keeps the runtime record (and
	// is resumable via a plain Start, not a full recreate), so it needs
	// its own distinct Machine-level phase rather than reading as
	// "Stopped" to callers/the dashboard/scheduler capacity accounting.
	status.Phase = "Halted"
	status.NodeName = a.NodeName
	status.RuntimeID = rec.ID()
	a.recordRootDisk(m, &status, rec, model.RootImageKey(m.Spec.Image))
	status.ShutdownDeadline = ""
	status.Restart = nil
	status.Hibernation = nil
	status.GuestIP = ""
	status.Network = nil
	status.Message = ""
	status.AppliedServiceFabricMemberships = nil
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: "Ready", Status: "False", Reason: "Halted",
	})
	// A powered-off VM has nothing left to control: clear an error reported while it ran.
	a.recordRuntimeControlCondition(ctx, m, &status, rec)
	carryHibernateFailure(m, &status)
	return a.patchMachineStatusIfChanged(ctx, m, status)
}

// isNonTerminalMigrationPhase deliberately duplicates (rather than
// imports) internal/controller's own isTerminalMigrationPhase and
// internal/uiapi's isNonTerminalMigrationPhase -- matching this
// codebase's own established precedent (see disruption.go's own comment)
// that each consumer keeps its narrower definition of "terminal" rather
// than share one across packages for a single boolean.
func isNonTerminalMigrationPhase(phase string) bool {
	switch phase {
	case "Succeeded", "Failed", "Blocked", "Cancelled", "":
		return false
	}
	return true
}

// migrationInFlightFor reports whether a live QEMU-level migration
// transfer may currently be streaming this Machine's runtime state --
// i.e. whether some MachineMigration in m's namespace names m as its
// Spec.MachineName and hasn't yet reached a terminal phase. A QMP
// "migrate" command is asynchronous on the hypervisor side: once
// reconcileMigration starts one, it keeps running whether or not this
// reconcile loop is watching it, so cleanup deleting the source runtime
// out from under an in-flight transfer would race a live migration --
// exactly the kind of ambiguous outcome NeedsRecovery exists to name
// explicitly, not something to risk by proceeding regardless.
func (a *Agent) migrationInFlightFor(ctx context.Context, m model.Machine) (bool, error) {
	migrations, err := a.Kube.ListMachineMigrationsNamespace(ctx, m.Namespace())
	if err != nil {
		return false, err
	}
	for _, mig := range migrations {
		if mig.Spec.MachineName == m.Metadata.Name && isNonTerminalMigrationPhase(mig.Status.Phase) {
			return true, nil
		}
	}
	return false, nil
}

// startRetryDelay spaces the restarts of a runtime that keeps failing to start.
var startRetryDelay = time.Minute

// mayRestartFailedRuntime reports whether a failed FluxVM runtime for m may
// be started again from its kept config. Not while a migration is moving m:
// after a live or post-copy transfer the newest guest state can be on the
// other host. The exception is a cold migration restarting m on this node,
// which boots from the disk exactly as a fresh create would.
func (a *Agent) mayRestartFailedRuntime(ctx context.Context, m model.Machine) (bool, error) {
	migrations, err := a.Kube.ListMachineMigrationsNamespace(ctx, m.Namespace())
	if err != nil {
		if kube.IsNotFound(err) {
			return true, nil
		}
		return false, err
	}
	for _, mig := range migrations {
		if mig.Spec.MachineName != m.Metadata.Name || !isNonTerminalMigrationPhase(mig.Status.Phase) {
			continue
		}
		if mig.Status.EffectiveStrategy == "cold" && mig.Status.Phase == "Restarting" && mig.Status.TargetNode == a.NodeName {
			continue
		}
		return false, nil
	}
	return true, nil
}

func (a *Agent) cleanup(ctx context.Context, m model.Machine) error {
	if err := a.deleteRuntimes(ctx, m); err != nil {
		return err
	}
	if err := a.awaitForeignDisk(ctx, m); err != nil {
		return err
	}
	if err := a.releaseMediatedDevices(ctx, m); err != nil {
		return err
	}
	// Same "don't finish deleting until this succeeds" posture as the
	// FluxVM runtime delete above -- a failed unpublish/unstage leaves
	// the finalizer in place (this Machine stays around, reconciled
	// again next tick) rather than silently leaking a mounted iSCSI
	// session. A no-op for the overwhelmingly common case: plain
	// spec.image.path, or a hostPath/local-backed volume.
	if err := a.teardownCSIVolume(ctx, m); err != nil {
		return fmt.Errorf("tear down CSI volume: %w", err)
	}
	if err := a.teardownDiskVolumes(ctx, m); err != nil {
		return fmt.Errorf("tear down CSI disk volumes: %w", err)
	}
	// Same fail-closed posture as the FluxVM runtime delete and CSI
	// teardown above: a real deregistration error leaves the finalizer in
	// place rather than letting this Machine vanish from Kubernetes while
	// its guest IP stays a live backend behind a Service Fabric VIP. See
	// deregisterServiceFabric's own doc comment.
	if err := a.deregisterServiceFabric(ctx, m); err != nil {
		return fmt.Errorf("deregister service fabric membership: %w", err)
	}
	return a.removeMachineFinalizer(ctx, m)
}

// deleteRuntimes deletes m's FluxVM VM. A create or fork that failed leaves a
// record behind before status.runtimeID is ever set, so a Machine without one
// is looked up by the names it would have been given.
func (a *Agent) deleteRuntimes(ctx context.Context, m model.Machine) error {
	if m.Status.RuntimeID != "" {
		return a.Flux.Delete(ctx, m.Status.RuntimeID)
	}
	name := m.RuntimeName()
	if m.Metadata.Annotations[model.AnnotationForkFrom] != "" {
		name += "-1" // see forkRuntime
	}
	rec, err := a.Flux.LookupByName(ctx, name)
	if err != nil {
		return fmt.Errorf("look up FluxVM runtime %s: %w", name, err)
	}
	if rec == nil || rec.ID() == "" || rec.Name != name {
		return nil
	}
	// A fork child's runtime name (name+"-1") is also that of a Machine called
	// name-1, so a record another Machine owns, or could own, is left alone.
	machines, err := a.Kube.ListMachines(ctx)
	if err != nil {
		return fmt.Errorf("check who owns FluxVM runtime %s: %w", name, err)
	}
	for _, other := range machines {
		if other.Namespace() == m.Namespace() && other.Metadata.Name == m.Metadata.Name {
			continue
		}
		if other.Status.RuntimeID == rec.ID() || other.RuntimeName() == name {
			a.log().Warn("kept FluxVM runtime another Machine may own", "runtime", name, "runtimeID", rec.ID(),
				"machine", m.Namespace()+"/"+m.Metadata.Name, "other", other.Namespace()+"/"+other.Metadata.Name)
			return nil
		}
	}
	return a.Flux.Delete(ctx, rec.ID())
}

// removeMachineFinalizer drops Kairon's finalizer. The list read at the start
// of the tick can be stale -- the garbage collector edits it
// (foregroundDeletion) during a teardown, and writing back a removed entry is
// refused on a deleting object -- so the patch is guarded by resourceVersion
// and retried against the current object.
func (a *Agent) removeMachineFinalizer(ctx context.Context, m model.Machine) error {
	for attempt := 1; ; attempt++ {
		meta := map[string]any{"finalizers": model.RemoveFinalizer(m.Metadata.Finalizers, model.Finalizer)}
		if m.Metadata.ResourceVersion != "" {
			meta["resourceVersion"] = m.Metadata.ResourceVersion
		}
		err := a.Kube.PatchMachine(ctx, m.Namespace(), m.Metadata.Name, map[string]any{"metadata": meta})
		if err == nil || kube.IsNotFound(err) {
			return nil
		}
		if attempt >= 5 || (!kube.IsConflict(err) && !kube.IsInvalid(err)) {
			return err
		}
		if m, err = a.Kube.GetMachine(ctx, m.Namespace(), m.Metadata.Name); kube.IsNotFound(err) {
			return nil
		} else if err != nil {
			return err
		}
		if !model.HasFinalizer(m, model.Finalizer) {
			return nil
		}
	}
}

func (a *Agent) resolveVFIODevices(ctx context.Context, m model.Machine) ([]string, error) {
	if len(m.Spec.DeviceClaims) == 0 {
		return nil, nil
	}
	if len(a.VFIOAllowlist) == 0 {
		return nil, fmt.Errorf("machine requests DRA devices but KAIRON_VFIO_ALLOWLIST is empty; refusing unapproved VFIO passthrough")
	}
	seen := map[string]struct{}{}
	for _, ref := range m.Spec.DeviceClaims {
		if strings.TrimSpace(ref.Name) == "" {
			return nil, fmt.Errorf("deviceClaims contains an empty ResourceClaim name")
		}
		claim, err := a.Kube.GetResourceClaim(ctx, m.Namespace(), ref.Name)
		if err != nil {
			return nil, fmt.Errorf("get ResourceClaim %s: %w", ref.Name, err)
		}
		if claim.Status.Allocation == nil {
			return nil, fmt.Errorf("ResourceClaim %s has no DRA allocation yet", ref.Name)
		}
		var candidates []string
		if claim.Metadata.Annotations != nil {
			for _, raw := range strings.Split(claim.Metadata.Annotations[model.AnnotationVFIOBDF], ",") {
				if v := strings.TrimSpace(raw); v != "" {
					candidates = append(candidates, v)
				}
			}
		}
		if claim.Status.Allocation != nil {
			for _, r := range claim.Status.Allocation.Devices.Results {
				if pciBDFPattern.MatchString(strings.TrimSpace(r.Device)) {
					candidates = append(candidates, r.Device)
				}
			}
		}
		if len(candidates) == 0 {
			return nil, fmt.Errorf("ResourceClaim %s is allocated but exposes no PCI BDF; set %s or use a DRA driver whose device result is a BDF", ref.Name, model.AnnotationVFIOBDF)
		}
		for _, raw := range candidates {
			bdf, err := NormalizeBDF(raw)
			if err != nil {
				return nil, fmt.Errorf("ResourceClaim %s: %w", ref.Name, err)
			}
			if _, ok := a.VFIOAllowlist[bdf]; !ok {
				return nil, fmt.Errorf("VFIO device %s from ResourceClaim %s is not in this node's allowlist", bdf, ref.Name)
			}
			seen[bdf] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for bdf := range seen {
		out = append(out, bdf)
	}
	sort.Strings(out)
	return out, nil
}

func ParseVFIOAllowlist(raw string) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		bdf, err := NormalizeBDF(item)
		if err != nil {
			return nil, err
		}
		out[bdf] = struct{}{}
	}
	return out, nil
}

// ParseThirdPartyCSIDrivers parses "-third-party-csi-drivers"/
// $KAIRON_THIRD_PARTY_CSI_DRIVERS -- a comma-separated
// "driverName=/socket/path" list, mirroring ParseVFIOAllowlist's own
// simple format. See Agent.ThirdPartyCSIDrivers's own doc comment for
// what this actually authorizes.
func ParseThirdPartyCSIDrivers(raw string) (map[string]string, error) {
	out := map[string]string{}
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		driver, socket, ok := strings.Cut(item, "=")
		driver, socket = strings.TrimSpace(driver), strings.TrimSpace(socket)
		if !ok || driver == "" || socket == "" {
			return nil, fmt.Errorf("invalid third-party CSI driver entry %q -- expected driverName=/socket/path", item)
		}
		out[driver] = socket
	}
	return out, nil
}

func NormalizeBDF(raw string) (string, error) {
	bdf := strings.ToLower(strings.TrimSpace(raw))
	if !pciBDFPattern.MatchString(bdf) {
		return "", fmt.Errorf("invalid PCI BDF %q", raw)
	}
	if strings.Count(bdf, ":") == 1 {
		bdf = "0000:" + bdf
	}
	return bdf, nil
}

func (a *Agent) reconcileMigration(ctx context.Context, item model.MachineMigration) error {
	phase := item.Status.Phase
	if phase == "NeedsRecovery" {
		return a.reconcileNeedsRecovery(ctx, item)
	}
	if phase != "Starting" && phase != "Running" {
		return nil
	}
	if item.Status.EffectiveStrategy != "live" {
		return nil
	}
	if item.Spec.Cancel {
		return a.cancelLiveMigration(ctx, item)
	}
	machine, err := a.Kube.GetMachine(ctx, item.Namespace(), item.Spec.MachineName)
	if err != nil {
		return err
	}
	if machine.Spec.NodeName != a.NodeName {
		return fmt.Errorf("source Machine is assigned to %s, not %s", machine.Spec.NodeName, a.NodeName)
	}
	backend := machine.Spec.Runtime.Backend
	if backend != "" && backend != "auto" && backend != "qemu" {
		return fmt.Errorf("live migration currently requires qemu backend, Machine requests %s", backend)
	}
	if a.MigrationPeer == nil || a.SourceMigrator == nil {
		return a.blockLiveMigration(ctx, item, "secure migration control plane or source adapter is not configured; source runtime was left untouched")
	}

	if phase == "Starting" {
		// FluxVM opens a boot volume in place whether or not another node
		// can see it, so only Kairon can refuse to migrate a node-local one.
		local, err := a.bootVolumeNodeLocal(ctx, machine)
		if err != nil {
			return err
		}
		if local {
			return a.blockLiveMigration(ctx, item, "live migration needs the disk on shared storage: spec.volumes[0] is local to this node; source runtime was left untouched")
		}
	}

	rec, err := a.current(ctx, machine)
	if err != nil {
		return err
	}
	if rec == nil || rec.ID() == "" {
		return fmt.Errorf("source FluxVM runtime not found")
	}
	session := migration.Session{
		ID:         migrationSessionID(item),
		Namespace:  item.Namespace(),
		Machine:    item.Spec.MachineName,
		SourceNode: item.Status.SourceNode,
		TargetNode: item.Status.TargetNode,
		RuntimeID:  rec.ID(),
		DiskPath:   rec.Disk,
		MAC:        rec.Request.Network.MAC,
		VCPUs:      rec.Request.VCPUs,
		MemoryMiB:  rec.Request.MemoryMiB,

		MigrationNetwork: item.Spec.MigrationNetwork,
	}
	var targetURL string
	if a.MigrationPeerURL != nil {
		targetURL, err = a.MigrationPeerURL(ctx, item.Status.TargetNode)
	} else {
		targetURL, err = a.targetControlURL(ctx, item.Status.TargetNode)
	}
	if err != nil {
		return err
	}

	status := item.Status
	if phase == "Starting" {
		if err := a.Flux.NetworkMigrationQuiesce(ctx, rec.ID()); err != nil {
			a.Log.Warn("network migration quiesce failed; continuing", "runtimeID", rec.ID(), "error", err)
		} else if snap, err := a.Flux.NetworkMigrationExport(ctx, rec.ID()); err != nil {
			a.Log.Warn("network migration export failed; continuing without snapshot", "runtimeID", rec.ID(), "error", err)
		} else {
			session.NetworkSnapshot = snap
		}
		mode := item.Spec.Mode
		if mode == "" {
			mode = "pre-copy"
		}
		if mode != "pre-copy" && mode != "post-copy" {
			a.resumeSourceNetworkQuiesce(ctx, rec.ID())
			return fmt.Errorf("unsupported migration mode %q", mode)
		}
		caps, tuner := a.sourceCapabilities(ctx)
		plan, err := planLiveStream(item, machine, rec, caps, mode)
		if err != nil {
			a.resumeSourceNetworkQuiesce(ctx, rec.ID())
			return a.blockLiveMigration(ctx, item, err.Error()+"; source runtime was left untouched")
		}
		session.Stream = &plan.stream
		session.ConntrackSnapshot = a.exportConntrackSnapshot(ctx, machine, rec.ID())
		if raw, err := a.Flux.GetRaw(ctx, rec.ID()); err != nil {
			a.Log.Warn("reading source FluxVM record for the receiver failed; continuing without it", "runtimeID", rec.ID(), "error", err)
		} else if raw, err = retargetRecordNUMA(raw, item.Status.TargetTopologyAllocation); err != nil {
			a.resumeSourceNetworkQuiesce(ctx, rec.ID())
			return a.blockLiveMigration(ctx, item, err.Error()+"; source runtime was left untouched")
		} else {
			session.SourceRecord = raw
		}
		prepared, err := a.MigrationPeer.Prepare(ctx, targetURL, session)
		if err != nil {
			return fmt.Errorf("prepare target %s: %w", item.Status.TargetNode, err)
		}
		status.SessionID = prepared.SessionID
		status.RuntimeID = rec.ID()
		status.Backend = prepared.Backend
		status.TransferPhase = prepared.Phase
		status.DataPlaneEncrypted = prepared.DataPlaneEncrypted
		if !prepared.DataPlaneEncrypted {
			if a.RequireEncryptedDataPlane {
				_ = a.MigrationPeer.Abort(ctx, targetURL, session.ID)
				a.resumeSourceNetworkQuiesce(ctx, rec.ID())
				return a.blockLiveMigrationWithStatus(ctx, item, status, "destination data plane is not encrypted and --migration-require-encrypted is set; prepared target was aborted and source runtime was left untouched")
			}
			a.Log.Warn("live migration data-plane is not encrypted", "migration", item.Metadata.Name, "namespace", item.Namespace())
		}
		if !prepared.TransferSupported {
			message := prepared.Reason
			if message == "" {
				message = "target node has no live migration backend"
			}
			a.resumeSourceNetworkQuiesce(ctx, rec.ID())
			return a.blockOrFallbackCold(ctx, item, status, message+"; source runtime was left untouched")
		}
		opts, notes, err := sourceStartOptions(item, mode, plan, prepared.Stream, caps)
		if err != nil {
			_ = a.MigrationPeer.Abort(ctx, targetURL, session.ID)
			a.resumeSourceNetworkQuiesce(ctx, rec.ID())
			return a.blockOrFallbackCold(ctx, item, status, err.Error()+"; prepared target was aborted and source runtime was left untouched")
		}
		transfer, err := a.SourceMigrator.Start(ctx, migration.SourceRequest{
			Session:   session,
			RuntimeID: rec.ID(),
			Endpoint:  prepared.Endpoint,
			Options:   opts,
		})
		if err != nil {
			if errors.Is(err, migration.ErrUnsupported) {
				_ = a.MigrationPeer.Abort(ctx, targetURL, session.ID)
				a.resumeSourceNetworkQuiesce(ctx, rec.ID())
				return a.blockOrFallbackCold(ctx, item, status, err.Error()+"; prepared target was aborted and source runtime was left untouched")
			}
			// A start whose answer was lost may still be running, or may
			// already have paused the source. Staying in Starting retries:
			// the adapter then reports the transfer it has.
			if stopErr := a.stopTransfer(ctx, targetURL, session, session.ID); stopErr != nil {
				return fmt.Errorf("start source transfer: %v; %w", err, stopErr)
			}
			status.Phase = "Failed"
			status.TransferPhase = "start-failed"
			status.Message = "start source transfer failed; prepared target was aborted: " + err.Error()
			return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
		}
		status.TransferID = transfer.TransferID
		status.Adaptive = adaptiveStart(item, opts, caps, tuner, notes, time.Now())
		return a.projectTransfer(ctx, item, status, session, targetURL, transfer)
	}

	if status.SessionID == "" || status.TransferID == "" {
		return fmt.Errorf("running migration is missing sessionID or transferID")
	}
	transfer, err := a.SourceMigrator.Status(ctx, session, status.TransferID)
	if err != nil {
		if postCopySourceLost(status, err, time.Now()) {
			status.Phase = "NeedsRecovery"
			status.Message = "source transfer lost after post-copy started; the source was not resumed and the destination was not aborted -- inspect both nodes before choosing a recovery action: " + err.Error()
			return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
		}
		return fmt.Errorf("poll source transfer: %w", err)
	}
	// Best-effort: renews the destination's Prepared-session lease once per
	// reconcile tick so its own Server.ReapStaleSessions (opt-in via a
	// non-zero HeartbeatTTL) doesn't mistake an actively-transferring
	// migration for an abandoned one. Never fails the reconcile over a
	// missed heartbeat -- the same posture as resumeSourceNetworkQuiesce.
	if err := a.MigrationPeer.Heartbeat(ctx, targetURL, session.ID); err != nil {
		a.Log.Warn("migration heartbeat to target failed; continuing", "migration", item.Metadata.Name, "namespace", item.Namespace(), "target", item.Status.TargetNode, "error", err)
	}
	return a.projectTransfer(ctx, item, status, session, targetURL, transfer)
}

func (a *Agent) projectTransfer(ctx context.Context, item model.MachineMigration, status model.MachineMigrationStatus, session migration.Session, targetURL string, transfer migration.TransferStatus) error {
	phase := strings.ToLower(strings.TrimSpace(transfer.Phase))
	status.TransferPhase = phase
	status.RAMTransferred = transfer.RAMTransferred
	status.RAMRemaining = transfer.RAMRemaining
	status.RAMTotal = transfer.RAMTotal
	status.TotalTimeMs = transfer.TotalTimeMs
	status.DowntimeMs = transfer.DowntimeMs
	if transfer.TransferID != "" {
		status.TransferID = transfer.TransferID
	}
	if p := transferProgress(transfer, item.Spec.Adaptive != nil && item.Spec.Adaptive.Compression != nil && item.Spec.Adaptive.Compression.Algorithm != model.MigrationCompressionNone, time.Now()); p != nil {
		status.Progress = p
	}
	if transfer.PostCopyActive {
		status.Adaptive = postCopyLatched(status.Adaptive, time.Now())
	}
	switch phase {
	case "completed", "transferred":
		if err := a.commitTarget(ctx, item, targetURL, session.ID); err != nil {
			if a.recoverFailedDestination(ctx, item, targetURL, session, &status, err) {
				return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
			}
			status.Phase = "NeedsRecovery"
			status.Message = "source transfer completed but target commit failed; automatic cutover is stopped to avoid split brain: " + err.Error()
			return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
		}
		a.finishSourceRuntime(ctx, session, status.TransferID)
		status.Phase = "Cutover"
		status.Message = "source transfer completed and target committed; waiting for guarded target adoption"
	case "failed", "cancelled", "canceled", "aborted":
		if postCopyStarted(status) {
			// After the switch the guest's newest memory lives on the
			// destination and the rest on the source. Resuming the source
			// would run a stale guest; aborting the destination would lose
			// the live one.
			status.Phase = "NeedsRecovery"
			status.Message = "source transfer " + phase + " after post-copy started; the source was not resumed and the destination was not aborted -- inspect both nodes before choosing a recovery action"
			if transfer.Message != "" {
				status.Message += ": " + transfer.Message
			}
			break
		}
		_ = a.MigrationPeer.Abort(ctx, targetURL, session.ID)
		a.resumeSourceNetworkQuiesce(ctx, session.RuntimeID)
		status.Phase = "Failed"
		status.Message = transfer.Message
		if status.Message == "" {
			status.Message = "source transfer " + phase + "; prepared target aborted"
		}
	default:
		status.Phase = "Running"
		status.Message = "live migration transfer in progress"
		abort, reason := a.applyAdaptive(ctx, item, &status, session, transfer)
		if abort {
			reason = "adaptive engine aborted the transfer: " + reason
		} else if item.Spec.Adaptive == nil && !postCopyStarted(status) {
			abort, reason = a.precopyDeadlineExceeded(transfer)
		}
		if abort {
			if err := a.stopTransfer(ctx, targetURL, session, status.TransferID); err != nil {
				a.Log.Warn("abort of a live migration is not confirmed; retrying", "migration", item.Metadata.Name, "namespace", item.Namespace(), "error", err)
				status.Message = reason + "; abort pending, will retry: " + err.Error()
			} else {
				status.Phase = "Failed"
				status.TransferPhase = "aborted"
				status.Message = reason + "; prepared target aborted and source runtime left running"
			}
		} else if status.Adaptive != nil && status.Adaptive.Stage != "" {
			status.Message = "live migration transfer in progress (" + status.Adaptive.Stage + ")"
		}
	}
	return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
}

// destinationRuntimeUnusable reports whether a recovery diagnosis found the
// destination runtime but in a state that can no longer run the guest. The
// source runtime may then be the only copy of the guest that can still run, so
// no operator-attested recovery action may delete it. A missing runtime or an
// unreachable peer is not "unusable" here: those leave the existing
// retried-commit failure handling in charge.
func destinationRuntimeUnusable(r *model.MachineMigrationRecoveryStatus) bool {
	if r == nil || !r.DestinationRuntimeFound {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(r.DestinationRuntimeStatus)) {
	case "failed", "stopped", "error", "exited":
		return true
	}
	return false
}

// reconcileNeedsRecovery never auto-resolves a NeedsRecovery migration --
// every tick it only refreshes a live diagnosis of what's actually known
// (status.Recovery's diagnosis fields), and acts *only* when the operator
// has set spec.recovery with an AcknowledgedDiagnosis that matches the
// requested Action and a non-empty Reason. See docs/architecture.md and
// SECURITY.md: an ambiguous commit must never auto-resolve.
func (a *Agent) reconcileNeedsRecovery(ctx context.Context, item model.MachineMigration) error {
	status := item.Status
	if a.MigrationPeer == nil {
		return fmt.Errorf("secure migration control plane is not configured; cannot diagnose NeedsRecovery")
	}
	var targetURL string
	var err error
	if a.MigrationPeerURL != nil {
		targetURL, err = a.MigrationPeerURL(ctx, item.Status.TargetNode)
	} else {
		targetURL, err = a.targetControlURL(ctx, item.Status.TargetNode)
	}
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	recovery := status.Recovery
	if recovery == nil {
		recovery = &model.MachineMigrationRecoveryStatus{}
	}
	recovery.DiagnosedAt = &now
	if status.RuntimeID != "" {
		if rec, err := a.Flux.Get(ctx, status.RuntimeID); err != nil {
			a.Log.Warn("NeedsRecovery: source runtime lookup failed", "runtimeID", status.RuntimeID, "error", err)
			recovery.SourceRuntimeStatus = ""
		} else {
			recovery.SourceRuntimeStatus = rec.Status
		}
	}
	if status.SessionID != "" {
		diag, err := a.MigrationPeer.Diagnose(ctx, targetURL, status.SessionID)
		if err != nil {
			a.Log.Warn("NeedsRecovery: destination diagnosis failed", "sessionID", status.SessionID, "error", err)
		} else {
			recovery.DestinationSessionPhase = diag.SessionPhase
			recovery.DestinationRuntimeFound = diag.DestinationRuntimeFound
			recovery.DestinationRuntimeStatus = diag.DestinationRuntimeStatus
		}
	}
	status.Recovery = recovery

	action := item.Spec.Recovery
	if action == nil {
		// Parked, but the operator can now see live diagnosis via `kubectl
		// get machinemigration -o yaml` without triggering anything.
		return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
	}
	if strings.TrimSpace(action.Reason) == "" {
		status.Message = "spec.recovery.reason is required -- refusing to act without the operator's attested evidence"
		return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
	}
	diagnosisMatches := map[string]string{
		model.RecoveryActionConfirmDestinationCommitted:    model.RecoveryDiagnosisDestinationCommitted,
		model.RecoveryActionConfirmDestinationNotCommitted: model.RecoveryDiagnosisDestinationNotCommitted,
	}
	if want, ok := diagnosisMatches[action.Action]; ok && action.AcknowledgedDiagnosis != want {
		status.Message = fmt.Sprintf(
			"spec.recovery.acknowledgedDiagnosis (%s) does not match spec.recovery.action (%s); refusing to act -- update spec.recovery to match what you actually observed",
			action.AcknowledgedDiagnosis, action.Action,
		)
		return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
	} else if !ok && action.Action != model.RecoveryActionForceAbort {
		status.Message = fmt.Sprintf("unknown spec.recovery.action %q", action.Action)
		return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
	}

	// Never delete the source runtime while the destination runtime has
	// failed: ConfirmDestinationCommitted and ConfirmDestinationNotCommitted
	// both do, and the source may be the only copy that can still run.
	if action.Action != model.RecoveryActionForceAbort && destinationRuntimeUnusable(recovery) {
		status.Message = fmt.Sprintf(
			"recovery refused: the destination runtime is %q, so the source runtime may be the only copy that can still run the guest and is left untouched; inspect the destination host, then use ForceAbort or fix the destination and retry",
			recovery.DestinationRuntimeStatus,
		)
		return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
	}

	appliedAt := time.Now().UTC()
	recovery.AppliedAction = action.Action
	recovery.AppliedReason = action.Reason
	recovery.AppliedAcknowledgedDiagnosis = action.AcknowledgedDiagnosis
	recovery.AppliedAt = &appliedAt

	switch action.Action {
	case model.RecoveryActionConfirmDestinationCommitted:
		// Idempotent: heals the case where the destination actually
		// committed but a prior network-resume step failed before the
		// session store could be updated to "Committed" (see
		// NetworkAwareDestination.Commit's own doc comment).
		if err := a.MigrationPeer.Commit(ctx, targetURL, status.SessionID); err != nil {
			a.Log.Warn("NeedsRecovery: ConfirmDestinationCommitted re-commit failed; proceeding anyway on operator's attestation", "sessionID", status.SessionID, "error", err)
		}
		if status.RuntimeID != "" {
			if err := a.Flux.Delete(ctx, status.RuntimeID); err != nil {
				a.Log.Warn("NeedsRecovery: best-effort source runtime delete failed", "runtimeID", status.RuntimeID, "error", err)
			}
		}
		status.Phase = "Cutover"
		status.Message = "recovery: operator confirmed destination committed; source runtime removed, handing off to normal cutover"
	case model.RecoveryActionConfirmDestinationNotCommitted:
		if err := a.MigrationPeer.Commit(ctx, targetURL, status.SessionID); err != nil {
			status.Phase = "Failed"
			status.Message = "recovery: retried commit failed, confirming destination never committed: " + err.Error() + "; host-level inspection is required before reusing this Machine"
			if abortErr := a.MigrationPeer.Abort(ctx, targetURL, status.SessionID); abortErr == nil {
				// The destination is gone, so the source is the only copy; see ForceAbort.
				if a.resumeSourceRuntime(ctx, status.RuntimeID) {
					status.Message += " (destination aborted, source runtime resumed)"
				}
			}
			break
		}
		// A successful commit RPC does not prove the adopted runtime is
		// alive: look again before the source, possibly the only live copy,
		// is removed.
		if status.SessionID != "" {
			if diag, err := a.MigrationPeer.Diagnose(ctx, targetURL, status.SessionID); err != nil {
				a.Log.Warn("NeedsRecovery: post-commit destination diagnosis failed", "sessionID", status.SessionID, "error", err)
			} else {
				recovery.DestinationSessionPhase = diag.SessionPhase
				recovery.DestinationRuntimeFound = diag.DestinationRuntimeFound
				recovery.DestinationRuntimeStatus = diag.DestinationRuntimeStatus
				if destinationRuntimeUnusable(recovery) {
					status.Message = fmt.Sprintf(
						"recovery paused: the retried commit succeeded but the destination runtime is %q; the source runtime was left untouched; inspect the destination host before removing it",
						diag.DestinationRuntimeStatus,
					)
					return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
				}
			}
		}
		if status.RuntimeID != "" {
			if err := a.Flux.Delete(ctx, status.RuntimeID); err != nil {
				a.Log.Warn("NeedsRecovery: best-effort source runtime delete failed", "runtimeID", status.RuntimeID, "error", err)
			}
		}
		status.Phase = "Cutover"
		status.Message = "recovery: retried commit succeeded; source runtime removed, handing off to normal cutover"
	case model.RecoveryActionForceAbort:
		// Never destroys the source runtime here: ground truth is unknown by
		// definition, so deleting the only possibly-live copy of the guest is
		// out of bounds. A 409 from Abort is expected and fine if the
		// destination secretly did commit. When the destination abort did
		// succeed the source is the only copy, and a source whose transfer
		// completed is left paused by QEMU (postmigrate) while FluxVM and the
		// Machine still report it running: resume it, or the guest stays
		// frozen until someone notices.
		status.Phase = "Failed"
		if err := a.MigrationPeer.Abort(ctx, targetURL, status.SessionID); err != nil {
			a.Log.Warn("NeedsRecovery: ForceAbort peer abort failed", "sessionID", status.SessionID, "error", err)
			status.Message = "recovery: operator forced abort, but the destination abort failed; source runtime was left untouched -- verify its state before reuse"
		} else if a.resumeSourceRuntime(ctx, status.RuntimeID) {
			status.Message = "recovery: operator forced abort; destination aborted and the source runtime was resumed"
		} else {
			status.Message = "recovery: operator forced abort; destination aborted but the source runtime could not be resumed -- verify its state before reuse"
		}
	}
	return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
}

// finishSourceRuntime releases the paused source runtime once the
// destination has committed, when the adapter supports it. Best effort:
// the guest already runs on the destination, so a failure only leaks the
// paused source process, which is logged for the operator.
func (a *Agent) finishSourceRuntime(ctx context.Context, session migration.Session, transferID string) {
	f, ok := a.SourceMigrator.(migration.Finisher)
	if !ok || transferID == "" {
		return
	}
	if err := f.Finish(ctx, session, transferID); err != nil {
		a.Log.Warn("releasing the paused source runtime failed; it keeps its memory until removed", "runtimeID", session.RuntimeID, "error", err)
	}
}

// resumeSourceNetworkQuiesce best-effort un-quiesces runtimeID's own network
// dataplane on the source node, undoing reconcileMigration's own
// NetworkMigrationQuiesce for every path where a live migration stops short
// of a destination commit -- blocked, an unsupported mode, a source
// transfer that never started, or a transfer that failed/was
// cancelled/aborted. Without this, the source Machine -- which stays the
// real, running VM on every one of these paths, unlike the destination --
// would have its network left quiesced indefinitely: nothing else in this
// codebase ever calls NetworkMigrationResume for the source runtime, only
// the destination side resumes its own (internal/migration/network.go's
// NetworkAwareDestination.Commit), which never runs when the migration
// doesn't reach that point. Best-effort and log-only on failure, matching
// NetworkMigrationQuiesce/Export's own established convention in
// reconcileMigration: failing to resume must never turn an already-bad
// migration outcome into a Go error that blocks this reconcile loop's other
// work. Deliberately not called from reconcileNeedsRecovery -- an ambiguous
// commit must never be touched further by anything but an operator's own
// attested decision, matching this project's own documented principle.
func (a *Agent) resumeSourceNetworkQuiesce(ctx context.Context, runtimeID string) {
	if runtimeID == "" {
		return
	}
	if err := a.Flux.NetworkMigrationResume(ctx, runtimeID); err != nil {
		a.Log.Warn("resuming source network migration quiesce failed", "runtimeID", runtimeID, "error", err)
	}
}

// cancelLiveMigration honors an operator's spec.cancel request against a
// live migration still in Starting or Running -- the one window where
// aborting is safe, since the destination has not yet committed. It reuses
// exactly the same source/destination Abort primitives an unrequested
// transfer failure already calls in projectTransfer, best-effort (a failed
// abort call is logged, never turned into a reconcile error that would
// leave spec.cancel stuck retrying forever): the source runtime is the
// only guaranteed-live copy of the guest regardless of whether the abort
// calls themselves succeed, so this always lands Cancelled and always
// leaves the source untouched. Never called once phase has reached
// Cutover or later -- reconcileMigration only routes here from the
// Starting/Running branch, and the top-level terminal-phase check in
// internal/controller/controller.go's reconcileMigration stops even this
// function from ever being reached for a migration that already moved on.
func (a *Agent) cancelLiveMigration(ctx context.Context, item model.MachineMigration) error {
	status := item.Status
	if postCopyStarted(status) {
		if strings.HasPrefix(status.Message, "cancel ignored") {
			return nil
		}
		status.Message = "cancel ignored: post-copy has started, so the source can no longer take the guest back; the migration continues"
		return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
	}
	sessionID := status.SessionID
	if sessionID == "" {
		sessionID = migrationSessionID(item)
	}
	session := migration.Session{ID: sessionID, RuntimeID: status.RuntimeID}

	var targetURL string
	if a.MigrationPeer != nil && status.SessionID != "" {
		var err error
		if a.MigrationPeerURL != nil {
			targetURL, err = a.MigrationPeerURL(ctx, item.Status.TargetNode)
		} else {
			targetURL, err = a.targetControlURL(ctx, item.Status.TargetNode)
		}
		if err != nil {
			return fmt.Errorf("cancel: resolve target control URL: %w", err)
		}
	}

	if a.SourceMigrator != nil && status.TransferID != "" {
		transfer, err := a.SourceMigrator.Status(ctx, session, status.TransferID)
		if err == nil {
			switch strings.ToLower(transfer.Phase) {
			case "completed", "transferred":
				// The destination holds the guest and may already be
				// running it: finishing is the only way to keep one copy.
				return a.projectTransfer(ctx, item, status, session, targetURL, transfer)
			}
			if transfer.PostCopyActive {
				return a.projectTransfer(ctx, item, status, session, targetURL, transfer)
			}
		}
	}
	if status.TransferID != "" || targetURL != "" {
		if err := a.stopTransfer(ctx, targetURL, session, status.TransferID); err != nil {
			a.Log.Warn("cancel is not confirmed; retrying", "migration", item.Metadata.Name, "namespace", item.Namespace(), "error", err)
			status.Message = "cancel pending, will retry: " + err.Error()
			return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
		}
	} else {
		a.resumeSourceNetworkQuiesce(ctx, status.RuntimeID)
	}

	status.Phase = "Cancelled"
	status.Message = "operator requested cancel (spec.cancel); in-flight live migration aborted before target commit, source runtime was left untouched"
	return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
}

// stopTransfer ends a live transfer that has not switched to post-copy and
// leaves the guest running on the source. The order is what keeps one copy of
// the guest running: the destination is destroyed, and confirmed destroyed,
// before anything lets the source execute again. A destination runs the guest
// as soon as the stream completes, so cancelling the source first (which
// resumes a completed, paused source) would run it twice on a shared disk. On
// error nothing on the source has been resumed and the caller retries.
func (a *Agent) stopTransfer(ctx context.Context, targetURL string, session migration.Session, transferID string) error {
	if a.MigrationPeer != nil && targetURL != "" {
		if err := a.MigrationPeer.Abort(ctx, targetURL, session.ID); err != nil && !migration.IsNotFound(err) {
			return fmt.Errorf("destination abort not confirmed, source not touched: %w", err)
		}
	}
	if a.SourceMigrator != nil && transferID != "" {
		if err := a.SourceMigrator.Abort(ctx, session, transferID); err != nil {
			return fmt.Errorf("destination aborted but source transfer not cancelled: %w", err)
		}
	}
	// A source whose transfer completed is paused; cancelling does not resume
	// it when post-copy was armed. Resuming a running guest does nothing.
	a.resumeSourceRuntime(ctx, session.RuntimeID)
	a.resumeSourceNetworkQuiesce(ctx, session.RuntimeID)
	return nil
}

// precopyDeadlineExceeded bounds a plain pre-copy migration, which has no
// adaptive engine to give up for it: a guest that dirties memory as fast as
// the link carries it never converges. elapsed is the hypervisor's own
// transfer time, so the deadline survives an agent restart.
func (a *Agent) precopyDeadlineExceeded(transfer migration.TransferStatus) (bool, string) {
	limit := a.PrecopyTimeout
	if limit == 0 {
		gib := (transfer.RAMTotal + 1<<30 - 1) >> 30
		limit = max(time.Duration(gib)*adaptive.DefaultCompletionTimeoutPerGiB, minPrecopyTimeout)
	}
	elapsed := time.Duration(transfer.TotalTimeMs) * time.Millisecond
	if limit < 0 || elapsed < limit {
		return false, ""
	}
	reason := fmt.Sprintf("pre-copy did not converge within %s", limit)
	if t := transfer.Telemetry; t != nil && t.Mbps > 0 {
		reason += fmt.Sprintf(" (guest dirtying %.0f Mbps, transfer %.0f Mbps)", t.DirtyRateMbps(), t.Mbps)
	}
	return true, reason + "; use an adaptive migration (auto-converge or post-copy) or a faster migration network"
}

// minPrecopyTimeout is the least time a plain pre-copy migration is given.
const minPrecopyTimeout = 10 * time.Minute

func (a *Agent) blockLiveMigration(ctx context.Context, item model.MachineMigration, message string) error {
	return a.blockLiveMigrationWithStatus(ctx, item, item.Status, message)
}

// blockOrFallbackCold parks a live migration in Blocked, or, when the
// operator opted in with spec.fallbackToCold, continues it as a cold
// migration. Callers invoke it only while the source runtime is untouched
// (target aborted, source network quiesce resumed), so stopping the Machine
// here is exactly what the controller's own cold path does.
func (a *Agent) blockOrFallbackCold(ctx context.Context, item model.MachineMigration, status model.MachineMigrationStatus, message string) error {
	if !item.Spec.FallbackToCold {
		return a.blockLiveMigrationWithStatus(ctx, item, status, message)
	}
	machine, err := a.Kube.GetMachine(ctx, item.Namespace(), item.Spec.MachineName)
	if err != nil {
		return fmt.Errorf("fall back to cold: get machine: %w", err)
	}
	if machine.HasKeptDisk() {
		return fmt.Errorf("live migration unavailable (%s); not falling back to cold: %s", message, model.KeptDiskBlocksMove)
	}
	if err := a.Kube.PatchMachine(ctx, item.Namespace(), item.Spec.MachineName, map[string]any{"spec": map[string]any{"powerState": "Stopped"}}); err != nil {
		return fmt.Errorf("fall back to cold: stop machine: %w", err)
	}
	status.Phase = "Stopping"
	status.EffectiveStrategy = "cold"
	status.SessionID, status.TransferID, status.TransferPhase = "", "", ""
	status.Message = "live migration unavailable (" + message + "); falling back to cold migration, stopping the source runtime"
	return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
}

func (a *Agent) blockLiveMigrationWithStatus(ctx context.Context, item model.MachineMigration, status model.MachineMigrationStatus, message string) error {
	status.Phase = "Blocked"
	status.Message = message
	return a.Kube.PatchMachineMigrationStatus(ctx, item.Namespace(), item.Metadata.Name, status)
}

func migrationSessionID(item model.MachineMigration) string {
	seed := item.Metadata.UID
	if seed == "" {
		seed = item.Namespace() + "/" + item.Metadata.Name
	}
	sum := sha256.Sum256([]byte(seed))
	return fmt.Sprintf("kmm-%x", sum[:16])
}

func (a *Agent) targetControlURL(ctx context.Context, targetNode string) (string, error) {
	if targetNode == "" {
		return "", fmt.Errorf("migration target node is empty")
	}
	nodes, err := a.Kube.ListNodes(ctx)
	if err != nil {
		return "", err
	}
	var address string
	for _, node := range nodes {
		if node.Metadata.Name != targetNode {
			continue
		}
		for _, candidate := range node.Status.Addresses {
			if candidate.Type == "InternalIP" && strings.TrimSpace(candidate.Address) != "" {
				address = strings.TrimSpace(candidate.Address)
				break
			}
		}
		break
	}
	if address == "" {
		return "", fmt.Errorf("target node %q has no InternalIP for the mTLS migration control plane", targetNode)
	}
	port := a.MigrationPort
	if port == 0 {
		port = 9443
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid migration port %d", port)
	}
	return "https://" + net.JoinHostPort(address, fmt.Sprintf("%d", port)), nil
}

func normalizePhase(s string) string {
	s = strings.ToLower(s)
	switch s {
	case "running", "started", "ready":
		return "Running"
	case "paused":
		return "Paused"
	case "stopped", "exited":
		return "Stopped"
	case "creating", "starting", "pending":
		return "Starting"
	default:
		if s == "" {
			return "Running"
		}
		return "Unknown"
	}
}
func readyStatus(phase string) string {
	if phase == "Running" {
		return "True"
	}
	return "False"
}

// statusMergePatch is updated as a merge patch that also clears what
// updated dropped from old: omitempty leaves a cleared field out of the
// JSON, and a merge patch keeps omitted keys, so each one is sent as null.
func statusMergePatch(old, updated any) (map[string]any, error) {
	oldMap, err := toJSONMap(old)
	if err != nil {
		return nil, err
	}
	newMap, err := toJSONMap(updated)
	if err != nil {
		return nil, err
	}
	nullRemoved(oldMap, newMap)
	return newMap, nil
}

func toJSONMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	return out, json.Unmarshal(raw, &out)
}

func nullRemoved(old, updated map[string]any) {
	for k, ov := range old {
		nv, ok := updated[k]
		if !ok {
			updated[k] = nil
			continue
		}
		om, oIsMap := ov.(map[string]any)
		nm, nIsMap := nv.(map[string]any)
		if oIsMap && nIsMap {
			nullRemoved(om, nm)
		}
	}
}

// freshNodeUnreachable keeps this write from bringing back a stale NodeUnreachable condition. The patch below
// carries the whole conditions list, built from a Machine read earlier in this pass; kairon-controller owns
// NodeUnreachable and may have cleared it since (the node is Ready again). When the snapshot still says True,
// the current value is read and used, so a recovered node's Machine does not keep a "will NOT be automatically
// rescheduled" warning because of this write. A failed read leaves conditions as they are.
func (a *Agent) freshNodeUnreachable(ctx context.Context, m model.Machine, conds []model.Condition) []model.Condition {
	cur, ok := model.FindCondition(conds, model.ConditionNodeUnreachable)
	if !ok || cur.Status != "True" {
		return conds
	}
	fresh, err := a.Kube.GetMachine(ctx, m.Namespace(), m.Metadata.Name)
	if err != nil {
		return conds
	}
	now, found := model.FindCondition(fresh.Status.Conditions, model.ConditionNodeUnreachable)
	if found && now.Status == "True" {
		return conds
	}
	out := make([]model.Condition, 0, len(conds))
	for _, c := range conds {
		if c.Type != model.ConditionNodeUnreachable {
			out = append(out, c)
		}
	}
	if found {
		out = append(out, now)
	}
	return out
}

// patchMachineStatusIfChanged sets observedGeneration, publishes live
// ResourceUsage to Prometheus when present, and skips the Kubernetes
// status PATCH when the meaningful status is unchanged, apart from the
// bounded usage refresh in usage.go. A meaningful write carries the
// latest sample too.
func (a *Agent) patchMachineStatusIfChanged(ctx context.Context, m model.Machine, status model.MachineStatus) error {
	status.ObservedGeneration = m.Metadata.Generation
	if a.Metrics != nil {
		a.Metrics.ObserveMachineResourceUsage(m.Namespace(), m.Metadata.Name, status.ResourceUsage)
	}
	if model.MachineStatusEqualIgnoringVolatile(m.Status, status) {
		a.refreshUsage(ctx, m, status.ResourceUsage)
		return nil
	}
	status.Conditions = a.freshNodeUnreachable(ctx, m, status.Conditions)
	fields, err := statusMergePatch(m.Status, status)
	if err != nil {
		return err
	}
	if err := a.Kube.PatchMachineStatusFields(ctx, m.Namespace(), m.Metadata.Name, fields); err != nil {
		return err
	}
	a.noteUsageWritten(m, status.ResourceUsage)
	// Best-effort Event so `kaironctl events` / `kubectl get events` show
	// lifecycle transitions; a failure here must never fail reconcile.
	if status.Phase != "" && status.Phase != m.Status.Phase {
		typ := "Normal"
		if status.Phase == "Failed" {
			typ = "Warning"
		}
		if err := a.Kube.RecordEvent(ctx, m.Namespace(), "Machine", m.Metadata.Name, m.Metadata.UID, "Phase"+status.Phase, phaseEventMessage(m.Status.Phase, status.Phase), typ); err != nil {
			a.log().Debug("record phase event failed", "machine", m.Metadata.Name, "error", err)
		}
	}
	return nil
}

func (a *Agent) Run(ctx context.Context, interval time.Duration) error {
	// Watch wakes reconcile promptly; interval is the safety resync only.
	wake := make(chan struct{}, 1)
	kick := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	a.kick = kick
	kick() // initial sync

	go a.watchAssigned(ctx, kick)
	go a.runMemoryReclaim(ctx)
	go a.runPressureReport(ctx)
	go a.runVirtualNetworkSync(ctx)
	if a.VirtualNetwork.BGP != nil {
		go a.VirtualNetwork.BGP.Run(ctx)
	}

	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		start := time.Now()
		timer := newPassTimer()
		err := a.reconcile(ctx, timer)
		timer.mark("rest")
		if a.Metrics != nil {
			a.Metrics.ObserveReconcile(time.Since(start), err)
		}
		if err != nil {
			a.Log.Error("reconcile failed", "error", err)
		}
		a.publishCBTCapability(ctx)
		a.publishNodeTopology(ctx)
		timer.mark("publish")
		if a.LivenessLeaseNamespace != "" {
			if err := nodeliveness.Renew(ctx, a.Kube, a.LivenessLeaseNamespace, a.NodeName, a.LivenessLeaseDuration); err != nil {
				a.Log.Warn("liveness lease renewal failed", "error", err)
			}
			timer.mark("lease")
		}
		a.reportPass(timer)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-t.C:
		}
	}
}

// watchAssigned runs label-scoped watches for Machines and migrations
// assigned to this node. Failures are logged and retried; the resync
// ticker remains the safety net.
func (a *Agent) watchAssigned(ctx context.Context, kick func()) {
	for {
		if ctx.Err() != nil {
			return
		}
		watchCtx, cancel := context.WithCancel(ctx)
		events := make(chan kube.WatchEvent, 32)
		errCh := make(chan error, 2)
		go func() {
			errCh <- a.Kube.WatchMachines(watchCtx, model.AssignedNodeLabelSelector(a.NodeName), "", events)
		}()
		go func() {
			errCh <- a.Kube.WatchMachineMigrations(watchCtx, model.MigrationSourceNodeLabelSelector(a.NodeName), "", events)
		}()
		func() {
			defer cancel()
			for {
				select {
				case <-ctx.Done():
					return
				case <-errCh:
					return
				case <-events:
					kick()
				}
			}
		}()
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
			// brief backoff before re-opening watches
		}
	}
}

func withBootResources(m model.Machine) model.Machine {
	size, err := hotplugpersist.Boot(m.Spec.Resources, m.Status.AppliedVCPUs, m.Status.AppliedMemoryMiB)
	if err != nil {
		return m
	}
	m.Spec.Resources.CPU = size.CPU
	m.Spec.Resources.Memory = size.Memory
	return m
}

// containerStatus reads the container process state (exit code, restarts,
// health) for a spec.sandbox.oci Machine. Best effort: a failed read keeps
// the previous status rather than failing the reconcile.
func (a *Agent) containerStatus(ctx context.Context, m model.Machine, rec *fluxvm.Record) *model.ContainerStatus {
	if m.Spec.Sandbox == nil || m.Spec.Sandbox.OCI == nil || rec == nil {
		return nil
	}
	logs, err := a.Flux.SandboxLogs(ctx, rec.ID(), 1)
	if err != nil {
		a.Log.Warn("container status read failed", "namespace", m.Namespace(), "machine", m.Metadata.Name, "error", err)
		return m.Status.Container
	}
	return logs.ContainerStatus()
}

// commitAttempts and commitRetryDelay bound how often a commit that failed
// in transit is repeated before the migration is parked in NeedsRecovery.
var (
	commitAttempts   = 3
	commitRetryDelay = 3 * time.Second
)

// commitTarget asks the destination to commit. A failure in transit (a
// timeout, reset or TLS error: no HTTP response) leaves it unknown whether
// the destination saw the request, and parking a migration whose VM is
// already running on the source for an operator over a dropped connection is
// the expensive outcome. So it is repeated, on a fresh connection, a few
// times; before each repeat the destination's own record is read, and a
// session it already marks Committed ends the loop as success (the response
// was lost). Commit is idempotent on the destination: a repeat of a
// committed session answers OK, and the per-session lock serialises a repeat
// behind one still in progress. An HTTP error status from the destination is
// an answer, not a transport failure, and is not repeated.
func (a *Agent) commitTarget(ctx context.Context, item model.MachineMigration, targetURL, sessionID string) error {
	var err error
	for attempt := 1; attempt <= commitAttempts; attempt++ {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return err
			case <-time.After(commitRetryDelay):
			}
		}
		err = a.MigrationPeer.Commit(ctx, targetURL, sessionID)
		if err == nil || !migration.IsTransportError(err) || ctx.Err() != nil {
			return err
		}
		a.Log.Warn("migration commit failed in transit; checking the destination before repeating",
			"migration", item.Metadata.Name, "namespace", item.Namespace(), "attempt", attempt, "error", err)
		a.MigrationPeer.CloseIdleConnections()
		if d, derr := a.MigrationPeer.Diagnose(ctx, targetURL, sessionID); derr == nil && d.SessionPhase == "Committed" {
			return nil
		}
	}
	return err
}

// resumeSourceRuntime resumes the source runtime after the destination has
// been definitively aborted. QEMU leaves a source whose transfer completed in
// the postmigrate state, paused, and neither FluxVM nor the Machine status
// shows it; resuming a runtime that is already running is harmless.
func (a *Agent) resumeSourceRuntime(ctx context.Context, runtimeID string) bool {
	if runtimeID == "" {
		return false
	}
	if _, err := a.Flux.Resume(ctx, runtimeID); err != nil {
		a.Log.Warn("NeedsRecovery: resuming the source runtime after abort failed", "runtimeID", runtimeID, "error", err)
		return false
	}
	return true
}

// recoverFailedDestination settles the one commit failure whose outcome is not
// ambiguous: the destination's runtime has failed and its session is still
// Prepared. A runtime that failed cannot be running the guest, and a session
// that never committed never will with that runtime, so the source -- paused
// by QEMU after the completed transfer -- is the only copy. The destination is
// aborted and the source resumed, and the migration ends Failed with the
// Machine still running where it was, instead of parking in NeedsRecovery for
// an operator to run ForceAbort. Anything less certain (the session
// Committed, the runtime missing, still starting, or the abort refused) is
// left to NeedsRecovery as before.
func (a *Agent) recoverFailedDestination(ctx context.Context, item model.MachineMigration, targetURL string, session migration.Session, status *model.MachineMigrationStatus, commitErr error) bool {
	d, err := a.MigrationPeer.Diagnose(ctx, targetURL, session.ID)
	if err != nil || postCopyStarted(*status) {
		return false
	}
	failed := d.SessionPhase == "Prepared" && d.DestinationRuntimeFound && strings.EqualFold(d.DestinationRuntimeStatus, "failed")
	// An Aborted session's runtime was destroyed and it can never commit.
	aborted := d.SessionPhase == "Aborted" && !strings.EqualFold(d.DestinationRuntimeStatus, "running")
	if !failed && !aborted {
		return false
	}
	if err := a.MigrationPeer.Abort(ctx, targetURL, session.ID); err != nil {
		a.Log.Warn("destination runtime failed but its abort was refused; leaving the migration in NeedsRecovery",
			"migration", item.Metadata.Name, "namespace", item.Namespace(), "error", err)
		return false
	}
	resumed := a.resumeSourceRuntime(ctx, status.RuntimeID)
	a.resumeSourceNetworkQuiesce(ctx, status.RuntimeID)
	status.Phase = "Failed"
	status.Message = "destination runtime failed before commit (" + commitErr.Error() + "); the destination was aborted"
	if resumed {
		status.Message += " and the source runtime was resumed: the Machine is still running on the source node, retry the migration"
	} else {
		status.Message += ", but the source runtime could not be resumed: check it on the source node before reuse"
	}
	return true
}

// recordRuntimeConfigCondition surfaces hotplug, device, egress, throttle and
// resource-limit failures as a RuntimeConfigReady condition and, when the
// failure text changes, a Warning event, so they are visible with
// `kubectl describe machine` and not only in the kairon-node log.
func (a *Agent) recordRuntimeConfigCondition(ctx context.Context, m model.Machine, status *model.MachineStatus, err error) {
	cond := model.Condition{Type: model.ConditionRuntimeConfigReady, Status: "True", Reason: "Applied"}
	if err != nil {
		cond.Status, cond.Reason, cond.Message = "False", "ReconcileFailed", err.Error()
		if prev, ok := model.FindCondition(m.Status.Conditions, cond.Type); !ok || prev.Status != "False" || prev.Message != cond.Message {
			a.recordEvent(ctx, m, "RuntimeConfigFailed", cond.Message, "Warning")
		}
	}
	status.Conditions = model.SetCondition(status.Conditions, cond)
}

// recordRuntimeControlCondition passes on the error FluxVM keeps on a VM that
// is still running or paused, such as a deleted QEMU control socket. Without
// it such a Machine reads as plain Running. It also fills an otherwise empty
// status.message.
func (a *Agent) recordRuntimeControlCondition(ctx context.Context, m model.Machine, status *model.MachineStatus, rec *fluxvm.Record) {
	cond := model.Condition{Type: model.ConditionRuntimeControllable, Status: "True", Reason: model.ReasonRuntimeControllable}
	if rec.Error != "" && (status.Phase == "Running" || status.Phase == "Paused") {
		cond.Status, cond.Reason, cond.Message = "False", model.ReasonRuntimeError, rec.Error
		if strings.HasPrefix(rec.Error, model.ControlSocketMissingPrefix) {
			cond.Reason = model.ReasonControlSocketMissing
		}
		if status.Message == "" {
			status.Message = rec.Error
		}
		if prev, ok := model.FindCondition(m.Status.Conditions, cond.Type); !ok || prev.Status != "False" || prev.Message != cond.Message {
			a.recordEvent(ctx, m, cond.Reason, cond.Message, "Warning")
		}
	} else if _, ok := model.FindCondition(m.Status.Conditions, cond.Type); !ok {
		return
	}
	status.Conditions = model.SetCondition(status.Conditions, cond)
}

// phaseEventMessage is the text of the Phase event. A Machine's first report
// has no previous phase; "new" reads as a starting point, where the old
// "None" looked like a phase name.
func phaseEventMessage(from, to string) string {
	if from == "" {
		from = "new"
	}
	return "phase " + from + " -> " + to
}
