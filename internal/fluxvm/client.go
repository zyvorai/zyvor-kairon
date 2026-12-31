// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/zyvorai/kairon/internal/fluxtoken"
	"github.com/zyvorai/kairon/internal/model"
)

type Client struct {
	BaseURL string
	Token   string
	// TokenSource, when set, supplies the bearer token instead of Token and
	// follows a rotated token file. See package fluxtoken.
	TokenSource *fluxtoken.Source
	// UEFIFirmware is the node's OVMF code image for spec.firmware: uefi.
	UEFIFirmware string
	HTTP         *http.Client
	// Observe, when set before first use, is told how long each request took.
	Observe func(method, path string, d time.Duration, err error)
	locks   runtimeLocks
	auth    authGate
}

type Record struct {
	IDValue string `json:"id,omitempty"`
	UUID    string `json:"uuid,omitempty"`
	Name    string `json:"name,omitempty"`
	Status  string `json:"status,omitempty"`
	// PID is the VMM process on the VM host, 0 when not running.
	PID int `json:"pid,omitempty"`
	// Error is why a "failed" VM failed (FluxVM's VmRecord.error).
	Error string `json:"error,omitempty"`
	// Labels are FluxVM's own VM labels (see LabelHotplugged).
	Labels  map[string]string `json:"labels,omitempty"`
	Backend string            `json:"backend,omitempty"`
	GuestIP string            `json:"guest_ip,omitempty"`
	TapName string            `json:"tap_name,omitempty"`
	// Disk is the real qcow2/raw path FluxVM currently has open for this
	// VM -- distinct from the Machine's original spec.image.path, which
	// only names the base image a create() request provisioned from. A
	// real migration adapter needs this exact, live path (storage
	// contract v1: shared storage, no disk copy) to build a
	// MigrationReceiverRequest on the target FluxVM.
	Disk string `json:"disk,omitempty"`
	// Workspace is the per-VM directory FluxVM allocates on the VM host --
	// e.g. its VNC socket lives at Workspace+"/vnc.sock" (see
	// internal/consoleproxy). Already present on FluxVM's own VmRecord and
	// returned by GET /v1/vms/{id}; Kairon just wasn't capturing it before.
	Workspace string `json:"workspace,omitempty"`
	// Request mirrors just the fields of FluxVM's own CreateVmRequest a
	// real migration adapter needs to reconstruct a topology-matching
	// receiver spec -- not the full request shape, which Kairon has no
	// other use for.
	Request struct {
		VCPUs     uint32 `json:"vcpus,omitempty"`
		MemoryMiB uint64 `json:"memory_mib,omitempty"`
		// Storage is FluxVM's backend for the boot disk: "default" is a
		// per-VM copy, "shared" the disk itself.
		Storage string `json:"storage,omitempty"`
		Network struct {
			// Mode is user, tap, macvtap, ... (FluxVM's tagged enum).
			Mode string `json:"mode,omitempty"`
			// Forwards are user-mode host-to-guest port forwards.
			Forwards []RecordForward `json:"forwards,omitempty"`
			NetNS    bool            `json:"netns,omitempty"`
			MAC      string          `json:"mac,omitempty"`
			// Extra are the VM's extra NICs; an entry with no TapName
			// is a slot freed by an unplug.
			Extra []struct {
				Bridge  string `json:"bridge,omitempty"`
				MAC     string `json:"mac,omitempty"`
				TapName string `json:"tap_name,omitempty"`
			} `json:"extra,omitempty"`
		} `json:"network,omitempty"`
		// Cdroms are the VM's CD-ROM drives; an empty Path is an ejected
		// drive (the device stays so the guest's layout doesn't change).
		Cdroms []Cdrom `json:"cdroms,omitempty"`
		// VFIODevices are host PCI devices passed through to the guest.
		VFIODevices []string `json:"vfio_devices,omitempty"`
	} `json:"request,omitempty"`
	// Hibernation is set while FluxVM holds the VM's saved state; the next
	// Start resumes it.
	Hibernation *Hibernation `json:"hibernation,omitempty"`
}

// LabelHotplugged is set by FluxVM on a VM that had CPUs, memory or NICs
// hot-added since it started. FluxVM refuses to hibernate such a VM.
const LabelHotplugged = "fluxvm.dev/hotplugged"

// RecordForward is one user-mode forward in a VM's create request.
type RecordForward struct {
	HostPort  uint16 `json:"host_port"`
	GuestPort uint16 `json:"guest_port"`
	Protocol  string `json:"protocol,omitempty"`
	// HostAddr is the address the forward listens on (unset: all
	// interfaces). Kept so a forward list read back from FluxVM and sent to
	// SetForwards does not widen a loopback-only forward.
	HostAddr string `json:"host_addr,omitempty"`
}

func (r Record) ID() string {
	if r.IDValue != "" {
		return r.IDValue
	}
	return r.UUID
}

// CloudInitSpec mirrors FluxVM's own cloud-init NoCloud datasource fields
// (fluxvm-core/src/model.rs CloudInitSpec) that Kairon exposes.
type CloudInitSpec struct {
	Hostname          string          `json:"hostname,omitempty"`
	User              string          `json:"user,omitempty"`
	SSHAuthorizedKeys []string        `json:"ssh_authorized_keys,omitempty"`
	Packages          []string        `json:"packages,omitempty"`
	RunCmd            []string        `json:"runcmd,omitempty"`
	StaticNetwork     bool            `json:"static_network,omitempty"`
	WriteFiles        []CloudInitFile `json:"write_files,omitempty"`
	// PrimaryNIC puts a static address in the seed's network-config, so the
	// guest never runs DHCP on that card. FluxVM versions without it ignore it.
	PrimaryNIC *CloudInitPrimaryNIC `json:"primary_nic,omitempty"`
}

// CloudInitPrimaryNIC mirrors FluxVM's CloudInitPrimaryNic.
type CloudInitPrimaryNIC struct {
	MAC     string   `json:"mac"`
	Address string   `json:"address"`
	Gateway string   `json:"gateway,omitempty"`
	DNS     []string `json:"dns,omitempty"`
}

// CloudInitFile mirrors FluxVM's own CloudInitFile exactly (fluxvm-core's
// cloud-init write_files module) -- drops a file into the guest before
// first boot, e.g. a systemd unit or an app config, with no custom image
// build needed.
type CloudInitFile struct {
	Path        string `json:"path"`
	Content     string `json:"content"`
	Permissions string `json:"permissions,omitempty"`
}

// StorageCephRBDInPlace makes FluxVM open an existing RBD image as the boot
// disk (no clone, never deleted by FluxVM).
const StorageCephRBDInPlace = "ceph-rbd-in-place"

// StorageShared boots a raw file or block device in place: no overlay, no
// copy, writes go straight to it. FluxVM's name notwithstanding, the disk
// may be local to one node.
const StorageShared = "shared"

type CreateRequest struct {
	Name    string `json:"name"`
	Tenant  string `json:"tenant,omitempty"`
	Backend string `json:"backend"`
	Image   string `json:"image"`
	Storage string `json:"storage,omitempty"`
	// RootDiskIO is FluxVM's root_disk_io (QEMU).
	RootDiskIO *DiskIO `json:"root_disk_io,omitempty"`
	// SharedMemory boots with shareable guest memory, which hot-adding a
	// vhost-user-blk disk needs.
	SharedMemory bool   `json:"shared_memory,omitempty"`
	Kernel       string `json:"kernel,omitempty"`
	VCPUs        uint32 `json:"vcpus"`
	MemoryMiB    uint64 `json:"memory_mib"`
	// MaxVCPUs/MaxMemoryMiB request more CPU/DIMM hotplug headroom than
	// FluxVM's own default -- see model.ResourceSpec.MaxCPU/.MaxMemory's
	// own doc comment. nil lets FluxVM pick its default, exactly as
	// before this field existed.
	MaxVCPUs     *uint32        `json:"max_vcpus,omitempty"`
	MaxMemoryMiB *uint64        `json:"max_memory_mib,omitempty"`
	Network      map[string]any `json:"network,omitempty"`
	CloudInit    *CloudInitSpec `json:"cloud_init,omitempty"`
	PodUID       string         `json:"pod_uid,omitempty"`
	TTLSeconds   int64          `json:"ttl_seconds,omitempty"`
	VFIODevices  []string       `json:"vfio_devices,omitempty"`
	Qga          *QgaSpec       `json:"qga,omitempty"`
	Agent        *AgentSpec     `json:"agent,omitempty"`
	// NUMANode/CPUSet/Hugepages mirror FluxVM's own CreateVmRequest
	// fields of the same name (fluxvm-core/src/model.rs) exactly --
	// QEMU-backend-only there (silently ignored for Cloud Hypervisor/
	// Firecracker), enforced instead at CreateWithVFIO so an operator
	// gets a clear error rather than a silent no-op.
	NUMANode  *int   `json:"numa_node,omitempty"`
	CPUSet    string `json:"cpuset,omitempty"`
	Hugepages bool   `json:"hugepages,omitempty"`
	// NUMA binds guest NUMA nodes to host nodes, from
	// spec.topologyAllocation (QEMU only).
	NUMA []NUMANode `json:"numa,omitempty"`
	// SecureBoot/TPM mirror FluxVM's own CreateVmRequest fields of the same
	// name (fluxvm-core/src/model.rs) exactly -- enforced at
	// buildCreateRequest against the same backend restrictions FluxVM's own
	// scheduler enforces server-side (secure_boot: qemu only; tpm: qemu or
	// cloud-hypervisor), so an operator gets a clear error at the same
	// place NUMA/CPUSet/Hugepages already do rather than a 400 relayed from
	// FluxVM with no Kairon-side context. The vars template is FluxVM node
	// config (Config.qemu_ovmf_vars_template).
	SecureBoot bool `json:"secure_boot,omitempty"`
	// Firmware is the UEFI code image on the node (FluxVM's per-VM override
	// of qemu_ovmf_code).
	Firmware string `json:"firmware,omitempty"`
	TPM      bool   `json:"tpm,omitempty"`
	// SharedFolders maps Machine spec.volumes[1+] (PVC host dirs) into
	// FluxVM virtiofs shares — QEMU-only. See docs/guides/machine-storage.md.
	SharedFolders []SharedFolder `json:"shared_folders,omitempty"`
	// DataDisks are per-VM qcow2 overlays on shared images, present from
	// the first boot (QEMU only): an imported OVA's extra disks.
	DataDisks []DataDisk `json:"data_disks,omitempty"`
	// DiskSizeGiB grows the root disk at creation (spec.image.diskSize).
	DiskSizeGiB *uint64 `json:"disk_size_gib,omitempty"`
	// Cdroms are read-only install media (spec.cdroms), QEMU only. Needs a
	// FluxVM that knows the field; an older one ignores it.
	Cdroms []Cdrom `json:"cdroms,omitempty"`
	// Balloon adds a virtio-balloon (spec.resources.elasticMemory), QEMU
	// only.
	Balloon *BalloonSpec `json:"balloon,omitempty"`
	// Apple carries spec.apple (vz only).
	Apple *AppleRequest `json:"apple,omitempty"`
	// Egress is spec.network.egress: the outbound policy of the QEMU process. Needs a FluxVM that
	// knows the field; an older one rejects the create (deny_unknown_fields is not set on the
	// request, so it ignores it, and the guest keeps the loopback-only default).
	Egress *EgressPolicy `json:"egress,omitempty"`
}

// Cdrom is one FluxVM CreateVmRequest.cdroms entry.
type Cdrom struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// DataDisk is one FluxVM CreateVmRequest.data_disks entry.
type DataDisk struct {
	Name    string `json:"name"`
	Backing string `json:"backing"`
}

// SharedFolder mirrors FluxVM's CreateVmRequest.shared_folders entry.
type SharedFolder struct {
	HostPath  string `json:"host_path"`
	GuestPath string `json:"guest_path"`
	ReadOnly  bool   `json:"read_only,omitempty"`
}

// QgaSpec mirrors FluxVM's own qemu-guest-agent (virtio-serial) opt-in --
// adds the channel to the VM's QEMU command line so kairon-node can later
// call FluxVM's /qga/* endpoints against it.
type QgaSpec struct {
	Enabled bool `json:"enabled"`
}

// AgentSpec mirrors FluxVM's own bespoke vsock guest agent opt-in
// (fluxvm-core's AgentSpec) -- a completely different channel from
// QgaSpec above: it requires FluxVM's own proprietary fluxvm-guest-agent
// binary installed and running inside the guest image (not the standard,
// widely-available qemu-guest-agent package QgaSpec/spec.guestAgent.enabled
// needs), and is what actually backs the interactive text console
// (internal/consoleproxy's text-console relay). Port/Token are
// deliberately left unset here: FluxVM defaults the vsock port itself and,
// when Token is empty on an enabled request, generates a random one and
// burns it into the guest's own disk before boot -- Kairon never has to
// generate, store, or rotate this secret itself.
type AgentSpec struct {
	Enabled bool `json:"enabled"`
}

func New(baseURL, token string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), Token: token, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

// StatusError is a FluxVM answer outside 2xx.
type StatusError struct {
	Method, Path string
	StatusCode   int
	Body         string
}

func (e *StatusError) Error() string {
	if e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden {
		return authStatusError(e)
	}
	if strings.TrimSpace(e.Body) == "" {
		return fmt.Sprintf("fluxvm %s %s: HTTP %d", e.Method, e.Path, e.StatusCode)
	}
	return fmt.Sprintf("fluxvm %s %s: HTTP %d: %s", e.Method, e.Path, e.StatusCode, bodyReason(e.Body))
}

// bodyReason is the "error" of a FluxVM JSON body, else the body itself. Errors end up in Machine status
// messages and kaironctl output, where `{"error":"backend firecracker needs a guest kernel...","code":"BAD_REQUEST"}`
// was shown to people verbatim.
func bodyReason(body string) string {
	body = strings.TrimSpace(body)
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(body), &parsed) == nil && parsed.Error != "" {
		return parsed.Error
	}
	return body
}

// Reason is what FluxVM said: the "error" of its JSON body, else the body.
func (e *StatusError) Reason() string {
	if e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden {
		return authMessage(e.StatusCode)
	}
	if r := bodyReason(e.Body); r != "" {
		return r
	}
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

func (c *Client) do(ctx context.Context, method, path string, body any) ([]byte, error) {
	return c.doWith(ctx, c.HTTP, method, path, body)
}

func (c *Client) doWith(ctx context.Context, hc *http.Client, method, path string, body any, opts ...func(*http.Request)) ([]byte, error) {
	start := time.Now()
	data, err := c.roundTrip(ctx, hc, method, path, body, opts...)
	if c.Observe != nil {
		c.Observe(method, path, time.Since(start), err)
	}
	return data, err
}

func (c *Client) roundTrip(ctx context.Context, hc *http.Client, method, path string, body any, opts ...func(*http.Request)) ([]byte, error) {
	if err := c.AuthBlocked(method, path); err != nil {
		return nil, err
	}
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.Authorize(req)
	for _, opt := range opts {
		opt(req)
	}
	resp, err := c.send(hc, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &StatusError{Method: method, Path: path, StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(data))}
	}
	return data, nil
}

// importTimeout bounds POST /v1/images/import: a multi-disk OVA conversion
// plus an initramfs rebuild takes minutes, not the default 20s.
const importTimeout = 30 * time.Minute

// ImportResult is the part of FluxVM's import response kairon-node uses.
type ImportResult struct {
	Image      string   `json:"image"`
	ExtraDisks []string `json:"extra_disks"`
	Repair     *struct {
		OSType   string   `json:"os_type"`
		Distro   string   `json:"distro"`
		Actions  []string `json:"actions"`
		Warnings []string `json:"warnings"`
	} `json:"repair"`
}

// ImportImage converts source (a host path FluxVM can read: OVA, OVF,
// VMDK, VHD(X), qcow2) into raw disks named name, optionally repairing the
// boot disk for virtio.
func (c *Client) ImportImage(ctx context.Context, source, name string, repair bool) (*ImportResult, error) {
	hc := *c.HTTP
	hc.Timeout = importTimeout
	data, err := c.doWith(ctx, &hc, http.MethodPost, "/v1/images/import", map[string]any{"source": source, "name": name, "repair": repair})
	if err != nil {
		return nil, err
	}
	var out ImportResult
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode fluxvm import response: %w", err)
	}
	if out.Image == "" {
		return nil, fmt.Errorf("fluxvm import returned no image path")
	}
	return &out, nil
}

// backupTimeout bounds a full-disk backup or restore copy.
const backupTimeout = 2 * time.Hour

// Backup is one entry of FluxVM's backup list or a backup response.
type Backup struct {
	Name      string `json:"name"`
	VMName    string `json:"vm_name"`
	CreatedAt string `json:"created_at"`
	SizeBytes int64  `json:"size_bytes"`
	Quiesced  bool   `json:"quiesced"`
	Disks     []struct {
		Name string `json:"name"`
	} `json:"disks"`
}

// BackupVM writes the VM's root and FluxVM-owned data disks to FluxVM's
// backups directory under name. quiesce is auto, required or never.
func (c *Client) BackupVM(ctx context.Context, id, name, quiesce string) (Backup, error) {
	hc := *c.HTTP
	hc.Timeout = backupTimeout
	data, err := c.doWith(ctx, &hc, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/backup", map[string]any{"name": name, "all_disks": true, "quiesce": quiesce})
	if err != nil {
		return Backup{}, err
	}
	var out Backup
	if err := json.Unmarshal(data, &out); err != nil {
		return Backup{}, fmt.Errorf("decode fluxvm backup response: %w", err)
	}
	return out, nil
}

func (c *Client) ListBackups(ctx context.Context) ([]Backup, error) {
	data, err := c.do(ctx, http.MethodGet, "/v1/backups", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []Backup `json:"items"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode fluxvm backup list: %w", err)
	}
	return out.Items, nil
}

// DeleteBackup deletes a backup; a backup that is already gone is not an
// error.
func (c *Client) DeleteBackup(ctx context.Context, name string) error {
	_, err := c.do(ctx, http.MethodDelete, "/v1/backups/"+url.PathEscape(name), nil)
	if err != nil && strings.Contains(err.Error(), "HTTP 404") {
		return nil
	}
	return err
}

// RestoreBackup copies backup name's disks into the stopped VM id and
// returns the disks it restored.
func (c *Client) RestoreBackup(ctx context.Context, id, name string) ([]string, error) {
	hc := *c.HTTP
	hc.Timeout = backupTimeout
	data, err := c.doWith(ctx, &hc, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/restore-backup", map[string]any{"name": name})
	if err != nil {
		return nil, err
	}
	var out struct {
		Restored []string `json:"restored"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode fluxvm restore response: %w", err)
	}
	return out.Restored, nil
}

// IsDiskGone reports whether err is FluxVM refusing to start a VM because
// the disk on its record does not exist (for example a create that failed
// before the disk was provisioned).
func IsDiskGone(err error) bool {
	return err != nil && strings.Contains(err.Error(), "disk no longer exists")
}

func (c *Client) Ready(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodGet, "/readyz", nil)
	if err == nil {
		return nil
	}
	// FluxVM 0.2.x exposed /healthz only; /readyz arrived later. Treat a
	// 404 on /readyz as "use the older probe" so kairon-node stays ready
	// against both generations without requiring a FluxVM upgrade first.
	if strings.Contains(err.Error(), "HTTP 404") {
		_, err = c.do(ctx, http.MethodGet, "/healthz", nil)
	}
	return err
}

// preferredRecord picks the record a name should resolve to. A host can hold
// several records with one name: leftovers of earlier runs (failed, stopped)
// next to the live VM, and a migration adopts the incoming VM under the same
// name as a record that may still be there. Taking the first would let the
// agent reconcile a dead leftover while the live VM goes unseen, so the
// Machine never reports Running and a migration waiting for that never
// completes. A running record wins, then one in transition, then stopped, and
// failed comes last; among equals the first listed is kept.
func preferredRecord(records []Record) *Record {
	if len(records) == 0 {
		return nil
	}
	rank := func(r Record) int {
		switch strings.ToLower(r.Status) {
		case "running":
			return 0
		case "paused", "creating", "starting", "migrating", "pausing", "resuming":
			return 1
		case "failed", "error":
			return 3
		default:
			if r.PID > 0 {
				return 1
			}
			return 2
		}
	}
	best := 0
	for i := 1; i < len(records); i++ {
		if rank(records[i]) < rank(records[best]) {
			best = i
		}
	}
	return &records[best]
}

func (c *Client) LookupByName(ctx context.Context, name string) (*Record, error) {
	data, err := c.do(ctx, http.MethodGet, "/v1/vms?name="+url.QueryEscape(name), nil)
	if err != nil {
		return nil, err
	}
	var arr []Record
	if json.Unmarshal(data, &arr) == nil {
		return preferredRecord(arr), nil
	}
	var wrapper struct {
		Items []Record `json:"items"`
		VMs   []Record `json:"vms"`
	}
	if err := json.Unmarshal(data, &wrapper); err == nil {
		if len(wrapper.Items) > 0 {
			return preferredRecord(wrapper.Items), nil
		}
		if len(wrapper.VMs) > 0 {
			return preferredRecord(wrapper.VMs), nil
		}
		return nil, nil
	}
	var one Record
	if err := json.Unmarshal(data, &one); err != nil {
		return nil, fmt.Errorf("decode FluxVM lookup: %w", err)
	}
	if one.ID() == "" && one.Name == "" {
		return nil, nil
	}
	return &one, nil
}

// VNCTicket asks FluxVM for a single-use, 30 s ticket for a VM's screen, redeemed at GET /console/ws/{ticket}. An
// empty ticket with no error means this FluxVM did not issue one.
func (c *Client) VNCTicket(ctx context.Context, id string) (string, error) {
	data, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/ws-ticket", map[string]string{"kind": "vnc"})
	if err != nil {
		return "", err
	}
	var out struct {
		Ticket string `json:"ticket"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("decode ws-ticket: %w", err)
	}
	return out.Ticket, nil
}

func (c *Client) Get(ctx context.Context, id string) (*Record, error) {
	data, err := c.do(ctx, http.MethodGet, "/v1/vms/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// GetRaw returns FluxVM's VM record exactly as served, for handing to
// another FluxVM (a migration receiver launched from it) without dropping
// fields Record doesn't model. It asks for the guest agent token, which
// FluxVM leaves out of records otherwise: without it the adopted VM's agent
// rejects the destination.
func (c *Client) GetRaw(ctx context.Context, id string) (json.RawMessage, error) {
	data, err := c.doWith(ctx, c.HTTP, http.MethodGet, "/v1/vms/"+url.PathEscape(id), nil, func(r *http.Request) {
		r.Header.Set("X-Fluxvm-Include", "agent-token")
	})
	if err != nil {
		return nil, err
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("fluxvm returned an invalid VM record for %s", id)
	}
	return json.RawMessage(data), nil
}

// applyFirmware sends this node's UEFI image for spec.firmware: uefi, after
// buildCreateRequest has checked the value and backend. Secure Boot needs the
// signed build that pairs with FluxVM's enrolled vars template, so FluxVM's
// own default stays there.
func (c *Client) applyFirmware(m model.Machine, req *CreateRequest) error {
	if m.Spec.Firmware != model.FirmwareUEFI || m.Spec.Security.SecureBoot {
		return nil
	}
	if c.UEFIFirmware == "" {
		return fmt.Errorf("spec.firmware is uefi but this node has no UEFI firmware configured (kairon-node --uefi-firmware / $KAIRON_UEFI_FIRMWARE)")
	}
	req.Firmware = c.UEFIFirmware
	return nil
}

// buildCreateRequest maps a Machine spec onto FluxVM's own CreateVmRequest
// wire shape -- the one place this translation happens, shared by
// CreateWithVFIO (POST /v1/vms) and CreateSandboxForMachine
// (POST /v1/sandboxes' embedded spec field), so the two creation paths
// can never drift apart on what a given Machine field maps to.
func buildCreateRequest(m model.Machine, defaultBackend string, vfioDevices []string, sharedFolders []SharedFolder) (CreateRequest, error) {
	cpu, err := model.ParseVCPUs(m.Spec.Resources.CPU)
	if err != nil {
		return CreateRequest{}, err
	}
	mem, err := model.ParseMemoryMiB(m.Spec.Resources.Memory)
	if err != nil {
		return CreateRequest{}, err
	}
	var maxVCPUs *uint32
	if m.Spec.Resources.MaxCPU != "" {
		v, err := model.ParseVCPUs(m.Spec.Resources.MaxCPU)
		if err != nil {
			return CreateRequest{}, fmt.Errorf("spec.resources.maxCpu: %w", err)
		}
		maxVCPUs = &v
	}
	var maxMemoryMiB *uint64
	if m.Spec.Resources.MaxMemory != "" {
		v, err := model.ParseMemoryMiB(m.Spec.Resources.MaxMemory)
		if err != nil {
			return CreateRequest{}, fmt.Errorf("spec.resources.maxMemory: %w", err)
		}
		// QEMU refuses maxmem equal to the boot size once DIMM slots are
		// configured. At or below Memory, let FluxVM pick its default.
		if v > mem {
			maxMemoryMiB = &v
		}
	}
	backend := m.Spec.Runtime.Backend
	if backend == "" || backend == "auto" {
		backend = defaultBackend
	}
	if backend == "" {
		backend = "qemu"
	}
	if backend == BackendApple {
		if err := checkAppleBackend(m, cpu, mem, maxVCPUs, maxMemoryMiB, vfioDevices); err != nil {
			return CreateRequest{}, err
		}
	} else if m.Spec.Apple != nil {
		return CreateRequest{}, fmt.Errorf("spec.apple needs the vz backend; Machine resolves to backend %q", backend)
	}
	if r := m.Spec.Resources; (r.NUMANode != nil || r.CPUSet != "" || r.Hugepages) && backend != "qemu" {
		return CreateRequest{}, fmt.Errorf("spec.resources.numaNode/cpuSet/hugepages require the qemu backend (FluxVM only supports them there); Machine resolves to backend %q", backend)
	}
	numa, err := numaFromAllocation(m.Spec.TopologyAllocation, cpu, mem)
	if err != nil {
		return CreateRequest{}, err
	}
	if (len(numa) > 0 || len(m.Spec.Devices) > 0) && backend != "qemu" {
		return CreateRequest{}, fmt.Errorf("spec.topology and spec.devices require the qemu backend; Machine resolves to backend %q", backend)
	}
	var balloon *BalloonSpec
	if e := m.Spec.Resources.ElasticMemory; e != nil {
		if backend != "qemu" {
			return CreateRequest{}, fmt.Errorf("spec.resources.elasticMemory requires the qemu backend; Machine resolves to backend %q", backend)
		}
		if len(vfioDevices) > 0 || m.Spec.Resources.Hugepages {
			return CreateRequest{}, fmt.Errorf("spec.resources.elasticMemory cannot be combined with VFIO devices or hugepages: their guest memory is pinned")
		}
		balloon = &BalloonSpec{FreePageReporting: e.FreePageReportingEnabled(), DeflateOnOOM: true}
	}
	if len(sharedFolders) > 0 && backend != "qemu" {
		return CreateRequest{}, fmt.Errorf("spec.volumes beyond [0] (virtiofs data volumes) require the qemu backend; Machine resolves to backend %q", backend)
	}
	// secureBoot/tpm backend restrictions mirror FluxVM's own scheduler-side
	// enforcement exactly (fluxvm-scheduler's secure_boot_or_tpm_backend_error,
	// confirmed against FluxVM's own source, not assumed): secureBoot is
	// QEMU-only, permanently -- Cloud Hypervisor's own --firmware is a
	// single opaque file with no documented separate vars store to enroll
	// Secure Boot keys into, so claiming support there would be dishonest,
	// not just unimplemented. tpm is qemu or cloud-hypervisor (both dial a
	// real swtpm-backed socket); firecracker/flux-vm have no vTPM device at
	// all. Enforced here too, not just relayed from FluxVM's own 400, so an
	// operator gets the same clear, Kairon-side error the NUMA/CPUSet check
	// above already gives instead of a bare HTTP failure.
	if m.Spec.Security.SecureBoot && backend != "qemu" {
		return CreateRequest{}, fmt.Errorf("spec.security.secureBoot requires the qemu backend (FluxVM only supports Secure Boot there); Machine resolves to backend %q", backend)
	}
	if fw := m.Spec.Firmware; fw != "" {
		if fw != model.FirmwareUEFI {
			return CreateRequest{}, fmt.Errorf("spec.firmware %q: only %q is supported", fw, model.FirmwareUEFI)
		}
		if backend != "qemu" {
			return CreateRequest{}, fmt.Errorf("spec.firmware requires the qemu backend; Machine resolves to backend %q", backend)
		}
	}
	if m.Spec.Security.TPM && backend != "qemu" && backend != "cloud-hypervisor" {
		return CreateRequest{}, fmt.Errorf("spec.security.tpm requires the qemu or cloud-hypervisor backend; Machine resolves to backend %q", backend)
	}
	tenant := m.Namespace()
	network := BuildNetworkMap(m.EffectiveNetwork())
	if m.Spec.Network.VirtualNetwork != nil {
		var vs *model.MachineVirtualNetworkStatus
		if m.Status.Network != nil {
			vs = m.Status.Network.VirtualNetwork
		}
		if vs == nil || vs.VNI == 0 || vs.IP == "" {
			return CreateRequest{}, fmt.Errorf("spec.network.virtualNetwork %q: no address allocated yet", m.Spec.Network.VirtualNetwork.Name)
		}
		network["vnet"] = VnetAttach{VNI: vs.VNI, IP: vs.IP, PrefixLen: vs.PrefixLength, Gateway: vs.Gateway}
	}
	image := m.Spec.Image.Path
	if m.Spec.Image.CatalogName != "" {
		// Checked here because every create passes through, including a
		// Machine that no admission webhook saw.
		if err := model.ValidateCatalogName(m.Spec.Image.CatalogName); err != nil {
			return CreateRequest{}, err
		}
		// FluxVM's own CreateVmRequest.image field already accepts a
		// catalog alias interchangeably with a raw path -- passed through
		// as-is and not fenced against --image-root, which is why it must
		// be a plain name.
		image = m.Spec.Image.CatalogName
	}
	payload := CreateRequest{
		Name:          m.RuntimeName(),
		Tenant:        tenant,
		Backend:       backend,
		Image:         image,
		Kernel:        m.Spec.Runtime.Kernel,
		VCPUs:         cpu,
		MemoryMiB:     mem,
		MaxVCPUs:      maxVCPUs,
		MaxMemoryMiB:  maxMemoryMiB,
		Network:       network,
		Egress:        WireEgress(m.Spec.Network.Egress),
		TTLSeconds:    m.Spec.TTLSeconds,
		VFIODevices:   vfioDevices,
		PodUID:        m.Spec.Network.PodUID,
		NUMANode:      m.Spec.Resources.NUMANode,
		CPUSet:        m.Spec.Resources.CPUSet,
		Hugepages:     m.Spec.Resources.Hugepages,
		NUMA:          numa,
		SecureBoot:    m.Spec.Security.SecureBoot,
		TPM:           m.Spec.Security.TPM,
		SharedFolders: sharedFolders,
		Balloon:       balloon,
		Apple:         appleRequest(m),
	}
	if m.Spec.Image.DiskSize != "" {
		gib, err := model.ParseDiskSizeGiB(m.Spec.Image.DiskSize)
		if err != nil {
			return CreateRequest{}, fmt.Errorf("spec.image.diskSize: %w", err)
		}
		payload.DiskSizeGiB = &gib
	}
	if len(m.Spec.Cdroms) > 0 {
		if backend != "qemu" {
			return CreateRequest{}, fmt.Errorf("spec.cdroms requires the qemu backend (FluxVM attaches install media only there); Machine resolves to backend %q", backend)
		}
		for _, cd := range m.Spec.Cdroms {
			if cd.Path == "" {
				return CreateRequest{}, fmt.Errorf("spec.cdroms %q has no resolved path", cd.Name)
			}
			payload.Cdroms = append(payload.Cdroms, Cdrom{Name: cd.Name, Path: cd.Path})
		}
	}
	if m.Spec.GuestAgent.Enabled {
		payload.Qga = &QgaSpec{Enabled: true}
	}
	if m.Spec.GuestAgent.Console {
		payload.Agent = &AgentSpec{Enabled: true}
	}
	if s := m.Spec.Image.Storage; s != "" {
		if backend != "qemu" {
			hint := ""
			if s == StorageShared && len(m.Spec.Volumes) > 0 {
				hint = " (spec.volumes[0] is written in place; set its readOnly for a throwaway copy)"
			}
			return CreateRequest{}, fmt.Errorf("storage %s requires the qemu backend; Machine resolves to backend %q%s", s, backend, hint)
		}
		// FluxVM writes the console agent's token into a shared disk, but
		// not into an RBD image it opens in place.
		if payload.Agent != nil && s != StorageShared {
			return CreateRequest{}, fmt.Errorf("spec.guestAgent.console needs FluxVM to inject an agent token into the disk, which storage %s does not support", s)
		}
		payload.Storage = s
	}
	if io := m.Spec.Image.IO; io != nil {
		if backend != "qemu" {
			return CreateRequest{}, fmt.Errorf("spec.image.io requires the qemu backend; Machine resolves to backend %q", backend)
		}
		payload.RootDiskIO = WireDiskIO(io)
	}
	for _, d := range m.Spec.Disks {
		if d.IO != nil && d.IO.Bus == "vhost-user-blk" {
			payload.SharedMemory = true
		}
	}
	ci := m.Spec.CloudInit
	if ci.SecretRef != nil {
		// kairon-node reads the Secret before it gets here; anything else
		// would boot the VM without its cloud-init.
		return CreateRequest{}, fmt.Errorf("spec.cloudInit.secretRef was not resolved")
	}
	if err := model.ValidateStaticIP(m.Spec.Network); err != nil {
		return CreateRequest{}, err
	}
	if s := m.Spec.Network.StaticIP; s != nil {
		// First in runcmd, so the user's own commands see the address.
		// try-restart leaves an image without systemd-networkd alone.
		ci.RunCmd = append([]string{"systemctl try-restart systemd-networkd"}, ci.RunCmd...)
		ci.WriteFiles = append(slices.Clip(ci.WriteFiles), model.CloudInitFile{Path: model.StaticIPGuestFile, Content: s.NetworkdConfig(m.EffectiveNetwork().MAC), Permissions: "0644"})
	}
	if m.Spec.Network.StaticNetwork || ci.Hostname != "" || ci.User != "" || len(ci.SSHAuthorizedKeys) > 0 || len(ci.Packages) > 0 || len(ci.RunCmd) > 0 || len(ci.WriteFiles) > 0 {
		var writeFiles []CloudInitFile
		for _, f := range ci.WriteFiles {
			writeFiles = append(writeFiles, CloudInitFile{Path: f.Path, Content: f.Content, Permissions: f.Permissions})
		}
		payload.CloudInit = &CloudInitSpec{
			Hostname:          ci.Hostname,
			User:              ci.User,
			SSHAuthorizedKeys: ci.SSHAuthorizedKeys,
			Packages:          ci.Packages,
			RunCmd:            ci.RunCmd,
			StaticNetwork:     m.Spec.Network.StaticNetwork,
			WriteFiles:        writeFiles,
		}
		if s := m.Spec.Network.StaticIP; s != nil {
			// The networkd file above stays: it is all an older FluxVM applies.
			payload.CloudInit.PrimaryNIC = &CloudInitPrimaryNIC{
				MAC: strings.ToLower(m.EffectiveNetwork().MAC), Address: s.Address, Gateway: s.Gateway, DNS: s.DNS,
			}
		}
	}
	return payload, nil
}

// uniqueName asks FluxVM to refuse (409) a second VM of the same name: a
// create goes on after we stop waiting, and a retry must not duplicate it. An
// older FluxVM ignores it.
const uniqueName = "?unique_name=true"

// IsCreatePending reports a failed create that says nothing about the VM:
// FluxVM did not answer in time (it goes on creating), or it refused a repeat
// of a create still in progress or already done. The next lookup by name tells
// how it ended.
func IsCreatePending(err error) bool {
	var status *StatusError
	if errors.As(err, &status) {
		reason := status.Reason()
		return status.StatusCode == http.StatusConflict &&
			(strings.Contains(reason, "is still in progress") || strings.Contains(reason, "already exists ("))
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return false // FluxVM never got the request.
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func (c *Client) Create(ctx context.Context, m model.Machine, defaultBackend string) (*Record, error) {
	return c.CreateWithVFIO(ctx, m, defaultBackend, nil, nil, nil)
}

func (c *Client) CreateWithVFIO(ctx context.Context, m model.Machine, defaultBackend string, vfioDevices []string, sharedFolders []SharedFolder, dataDisks []DataDisk) (*Record, error) {
	payload, err := buildCreateRequest(m, defaultBackend, vfioDevices, sharedFolders)
	if err == nil {
		err = c.applyFirmware(m, &payload)
	}
	if err != nil {
		return nil, err
	}
	payload.DataDisks = dataDisks
	data, err := c.do(ctx, http.MethodPost, "/v1/vms"+uniqueName, payload)
	if err != nil {
		return nil, err
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("decode FluxVM create: %w", err)
	}
	return &rec, nil
}

// HotplugCPU adds addVCPUs to a running VM's vCPU count without a reboot,
// returning the realized total. QEMU-only on FluxVM's side; fails clearly
// (not silently) once the VM's max_vcpus headroom is exhausted.
func (c *Client) HotplugCPU(ctx context.Context, id string, addVCPUs uint32) (uint32, error) {
	data, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/hotplug/cpu", map[string]any{"add_vcpus": addVCPUs})
	if err != nil {
		return 0, err
	}
	var out struct {
		VCPUs uint32 `json:"vcpus"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return 0, fmt.Errorf("decode hotplug cpu response: %w", err)
	}
	return out.VCPUs, nil
}

// HotplugMemory adds addMemoryMiB to a running VM's live memory without a
// reboot, returning the new total (boot-time memory plus every hot-added
// DIMM so far, not just what this call added).
func (c *Client) HotplugMemory(ctx context.Context, id string, addMemoryMiB uint64) (uint64, error) {
	data, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/hotplug/memory", map[string]any{"add_memory_mib": addMemoryMiB})
	if err != nil {
		return 0, err
	}
	var out struct {
		MemoryMiB uint64 `json:"memory_mib"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return 0, fmt.Errorf("decode hotplug memory response: %w", err)
	}
	return out.MemoryMiB, nil
}

// Disk is one entry of GET /v1/vms/{id}/disks.
type Disk struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Format string `json:"format"`
	// SizeBytes is the virtual size the guest sees.
	SizeBytes uint64        `json:"size_bytes"`
	Throttle  *DiskThrottle `json:"throttle,omitempty"`
}

// DiskIO is FluxVM's DiskIo: model.DiskIO with a snake_case throttle.
type DiskIO struct {
	Bus      string        `json:"bus,omitempty"`
	AIO      string        `json:"aio,omitempty"`
	Cache    string        `json:"cache,omitempty"`
	IOThread bool          `json:"iothread,omitempty"`
	Queues   int           `json:"queues,omitempty"`
	Throttle *DiskThrottle `json:"throttle,omitempty"`
}

// DiskThrottle is FluxVM's DiskThrottle.
type DiskThrottle struct {
	IOPSTotal    int64 `json:"iops_total,omitempty"`
	IOPSRead     int64 `json:"iops_read,omitempty"`
	IOPSWrite    int64 `json:"iops_write,omitempty"`
	BPSTotal     int64 `json:"bps_total,omitempty"`
	BPSRead      int64 `json:"bps_read,omitempty"`
	BPSWrite     int64 `json:"bps_write,omitempty"`
	IOPSTotalMax int64 `json:"iops_total_max,omitempty"`
	BPSTotalMax  int64 `json:"bps_total_max,omitempty"`
	BurstSeconds int64 `json:"burst_seconds,omitempty"`
}

// WireDiskIO converts a Machine's disk I/O settings to FluxVM's form.
func WireDiskIO(io *model.DiskIO) *DiskIO {
	if io == nil {
		return nil
	}
	return &DiskIO{Bus: io.Bus, AIO: io.AIO, Cache: io.Cache, IOThread: io.IOThread, Queues: io.Queues, Throttle: WireDiskThrottle(io.Throttle)}
}

// WireDiskThrottle converts a Machine disk limit; nil when it sets none.
func WireDiskThrottle(t *model.DiskThrottle) *DiskThrottle {
	if t.IsZero() {
		return nil
	}
	return &DiskThrottle{
		IOPSTotal: t.IOPSTotal, IOPSRead: t.IOPSRead, IOPSWrite: t.IOPSWrite,
		BPSTotal: t.BPSTotal, BPSRead: t.BPSRead, BPSWrite: t.BPSWrite,
		IOPSTotalMax: t.IOPSTotalMax, BPSTotalMax: t.BPSTotalMax, BurstSeconds: t.BurstSeconds,
	}
}

// ListDisks returns the VM's root and data disks.
func (c *Client) ListDisks(ctx context.Context, id string) ([]Disk, error) {
	data, err := c.do(ctx, http.MethodGet, "/v1/vms/"+url.PathEscape(id)+"/disks", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []Disk `json:"items"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode disk list: %w", err)
	}
	return out.Items, nil
}

// AttachDisk attaches the existing image file or block device at path as
// data disk name, hot-adding it when the VM is running.
func (c *Client) AttachDisk(ctx context.Context, id, name, path string, io *model.DiskIO) error {
	body := map[string]any{"name": name, "path": path}
	if io != nil {
		body["io"] = WireDiskIO(io)
	}
	_, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/disks", body)
	return err
}

// ResizeDisk grows disk name to sizeGiB; FluxVM refuses to shrink. It does
// so live for a qemu VM's own disks, and not for one attached from an
// existing image.
func (c *Client) ResizeDisk(ctx context.Context, id, name string, sizeGiB uint64) (Disk, error) {
	data, err := c.do(ctx, http.MethodPatch, "/v1/vms/"+url.PathEscape(id)+"/disks/"+url.PathEscape(name), map[string]any{"size_gib": sizeGiB})
	if err != nil {
		return Disk{}, err
	}
	var out Disk
	if err := json.Unmarshal(data, &out); err != nil {
		return Disk{}, fmt.Errorf("decode resized disk: %w", err)
	}
	return out, nil
}

// SetDiskThrottle sets disk name's (root or a data disk) IOPS/bandwidth
// limits, live when the VM runs; nil lifts them all.
func (c *Client) SetDiskThrottle(ctx context.Context, id, name string, t *model.DiskThrottle) error {
	_, err := c.do(ctx, http.MethodPut, "/v1/vms/"+url.PathEscape(id)+"/disks/"+url.PathEscape(name)+"/throttle", map[string]any{"throttle": WireDiskThrottle(t)})
	return err
}

// DetachDisk unplugs data disk name. For a path-attached disk FluxVM only
// removes its link, never the source.
func (c *Client) DetachDisk(ctx context.Context, id, name string) error {
	_, err := c.do(ctx, http.MethodDelete, "/v1/vms/"+url.PathEscape(id)+"/disks/"+url.PathEscape(name), nil)
	return err
}

// HotplugNIC hot-adds a bridged virtio-net NIC with the given MAC.
func (c *Client) HotplugNIC(ctx context.Context, id, bridge, mac string) error {
	_, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/hotplug/nic", map[string]any{"bridge": bridge, "mac": mac})
	return err
}

// SetForwardsResult is FluxVM's answer to SetForwards.
type SetForwardsResult struct {
	Added       int  `json:"added"`
	Removed     int  `json:"removed"`
	AppliedLive bool `json:"applied_live"`
}

// SetForwards makes the VM's user-mode port forwards equal forwards
// (PUT /v1/vms/{id}/network/forwards): a running QEMU guest gets the
// difference hot-added/removed, and the list is recorded either way. An
// older FluxVM without the endpoint answers 404/405; see ErrForwardsUnsupported.
func (c *Client) SetForwards(ctx context.Context, id string, forwards []RecordForward) (SetForwardsResult, error) {
	if forwards == nil {
		forwards = []RecordForward{}
	}
	var out SetForwardsResult
	data, err := c.do(ctx, http.MethodPut, "/v1/vms/"+url.PathEscape(id)+"/network/forwards", map[string]any{"forwards": forwards})
	if err != nil {
		if strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "HTTP 405") {
			return out, fmt.Errorf("%w: %v", ErrForwardsUnsupported, err)
		}
		return out, err
	}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &out); err != nil {
			return out, fmt.Errorf("decode set forwards response: %w", err)
		}
	}
	return out, nil
}

// ErrForwardsUnsupported marks a FluxVM that has no port-forward update endpoint.
var ErrForwardsUnsupported = errors.New("this FluxVM cannot change port forwards on an existing VM")

// UnplugNIC hot-removes the extra NIC with this MAC and deletes its tap.
func (c *Client) UnplugNIC(ctx context.Context, id, mac string) error {
	_, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/hotplug/nic/unplug", map[string]any{"mac": mac})
	return err
}

// SetResourceLimits applies a partial cgroup v2 resource-control patch to a
// running VM's own VMM process cgroup -- FluxVM's POST /v1/vms/{id}/resources,
// backend-agnostic (it operates on the cgroup the VMM process runs in, not a
// backend-specific API, unlike HotplugCPU/HotplugMemory above). Only the
// fields set in limits are touched; a nil field leaves that cgroup control
// exactly as it already was. Returns FluxVM's own error unmodified when the
// VM isn't running (no cgroup exists yet) or the cgroup call itself fails.
func (c *Client) SetResourceLimits(ctx context.Context, id string, limits model.ResourceLimits) error {
	payload := map[string]any{}
	if limits.CPUQuotaPercent != nil {
		payload["cpu_quota_percent"] = *limits.CPUQuotaPercent
	}
	if limits.MemoryMaxBytes != nil {
		payload["memory_max_bytes"] = *limits.MemoryMaxBytes
	}
	if limits.IOWeight != nil {
		payload["io_weight"] = *limits.IOWeight
	}
	if limits.PIDsMax != nil {
		payload["pids_max"] = *limits.PIDsMax
	}
	if len(limits.CPUSetCPUs) > 0 {
		payload["cpuset_cpus"] = limits.CPUSetCPUs
	}
	_, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/resources", payload)
	return err
}

// Stats is a running VM's live cgroup-derived resource usage --
// FluxVM's GET /v1/vms/{id}/stats, backend-agnostic (cgroup-based, like
// SetResourceLimits above, not a backend-specific API).
type Stats struct {
	// CPUUsagePercent is a percentage of one core, averaged over the
	// VMM process's entire lifetime (not an instantaneous rate) -- can
	// exceed 100 for a multi-vCPU Machine using more than one core's
	// worth of time.
	CPUUsagePercent  float64 `json:"cpuUsagePercent"`
	MemoryUsageBytes uint64  `json:"memoryUsageBytes"`
	DiskReadBytes    uint64  `json:"diskReadBytes"`
	DiskWriteBytes   uint64  `json:"diskWriteBytes"`
}

// GetStats reads a running VM's current resource usage.
func (c *Client) GetStats(ctx context.Context, id string) (*Stats, error) {
	data, err := c.do(ctx, http.MethodGet, "/v1/vms/"+url.PathEscape(id)+"/stats", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		CPUUsagePercent  float64 `json:"cpu_usage_percent"`
		MemoryUsageBytes uint64  `json:"memory_usage_bytes"`
		DiskReadBytes    uint64  `json:"disk_read_bytes"`
		DiskWriteBytes   uint64  `json:"disk_write_bytes"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode vm stats: %w", err)
	}
	return &Stats{
		CPUUsagePercent:  out.CPUUsagePercent,
		MemoryUsageBytes: out.MemoryUsageBytes,
		DiskReadBytes:    out.DiskReadBytes,
		DiskWriteBytes:   out.DiskWriteBytes,
	}, nil
}

// Pause suspends a running VM's guest CPUs via FluxVM's real QMP
// stop/cont (or the equivalent on Cloud Hypervisor/Firecracker --
// backend-agnostic, unlike hotplug/NUMA/hugepages) -- RAM and device
// state stay fully resident, the guest simply stops executing, distinct
// from Delete/Stopped (which tears the runtime down entirely) or the
// cgroup-freezer-based fsfreeze QGA already wraps (which freezes the
// guest's own filesystem I/O, not its CPUs, and needs the guest to
// cooperate). Returns the updated Record (its Status now "Paused").
func (c *Client) Pause(ctx context.Context, id string) (*Record, error) {
	data, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/pause", nil)
	if err != nil {
		return nil, err
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("decode pause response: %w", err)
	}
	return &rec, nil
}

// Resume reverses Pause -- FluxVM's real QMP cont (or backend
// equivalent), resuming guest CPU execution exactly where it left off.
func (c *Client) Resume(ctx context.Context, id string) (*Record, error) {
	data, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/resume", nil)
	if err != nil {
		return nil, err
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("decode resume response: %w", err)
	}
	return &rec, nil
}

// EjectCdrom removes the medium from a CD-ROM drive (live when the VM is
// running) and records the drive as empty. Needs FluxVM with
// POST /v1/vms/{id}/cdroms/{name}/eject; ejecting an empty drive is a no-op.
func (c *Client) EjectCdrom(ctx context.Context, id, name string) (*Record, error) {
	data, err := c.do(ctx, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/cdroms/"+url.PathEscape(name)+"/eject", nil)
	if err != nil {
		return nil, err
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("decode cdrom eject response: %w", err)
	}
	return &rec, nil
}

// vmDeleteTimeout bounds DELETE /v1/vms/{id}. FluxVM stops the guest (and waits for the runtime to exit) before it
// answers, which on a busy host takes longer than the 20 s every other call gets. Cut off at 20 s, Kairon set the
// Machine to Error ("Client.Timeout exceeded") although the stop went through a moment later.
const vmDeleteTimeout = 2 * time.Minute

func (c *Client) Delete(ctx context.Context, id string) error {
	hc := *c.HTTP
	if hc.Timeout < vmDeleteTimeout {
		hc.Timeout = vmDeleteTimeout
	}
	return c.deleteIdempotent(ctx, &hc, "/v1/vms/"+url.PathEscape(id), "/v1/vms", id)
}

// deleteIdempotent implements the idempotent-404 raw DELETE shared by
// Client.Delete (Machine deletion) and DeleteNetworkGroup
// (internal/fluxvm/network.go's own doc comment explains the
// idempotent-404 behavior itself): hand-rolled rather than routed
// through the shared do() helper specifically to get at the raw status
// code, since do() treats every non-2xx (404 included) as an error.
// path is the full request path (already url.PathEscape'd by the
// caller); route and resourceID are used only to format the error
// message the same way each caller previously did.
func (c *Client) deleteIdempotent(ctx context.Context, hc *http.Client, path, route, resourceID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	c.Authorize(req)
	resp, err := c.send(hc, req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	// Some FluxVM builds answer DELETE of an already-removed VM with
	// HTTP 400 {"error":"VM not found"} instead of 404. Deletion is
	// idempotent, so treat that as success; otherwise the Machine
	// finalizer is never released.
	if resp.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(string(data)), "not found") {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if se := authStatus(http.MethodDelete, route+"/"+resourceID, resp.StatusCode); se != nil {
			return se
		}
		return fmt.Errorf("fluxvm DELETE %s/%s: HTTP %d: %s", route, resourceID, resp.StatusCode, bodyReason(string(data)))
	}
	return nil
}
