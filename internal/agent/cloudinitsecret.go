// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

// maxCloudInitSecret is Kubernetes' own Secret size limit.
const maxCloudInitSecret = 1 << 20

// errCloudInitSecret marks a Machine that waits for its cloud-init Secret.
var errCloudInitSecret = errors.New("waiting for cloud-init Secret")

// withSecretCloudInit returns m with spec.cloudInit filled from the Secret
// spec.cloudInit.secretRef names. The result is only for the create request:
// it must never be written back to the API, logged or reported.
//
// Anyone who can create a Machine can name any Secret, so the Secret itself
// has to agree: its type, which only its creator can set, and an
// ownerReference to this very Machine's UID. This is checked here, where the
// Secret is read, so it holds without the admission webhook or CRD rules.
func (a *Agent) withSecretCloudInit(ctx context.Context, m model.Machine) (model.Machine, error) {
	ref := m.Spec.CloudInit.SecretRef
	if ref == nil {
		return m, nil
	}
	inline := m.Spec.CloudInit
	inline.SecretRef = nil
	if !reflect.DeepEqual(inline, model.CloudInitSpec{}) {
		return m, fmt.Errorf("%w: spec.cloudInit.secretRef excludes every other spec.cloudInit field", errCloudInitSecret)
	}
	// One message for missing, unreadable and unbound, so that naming a
	// Secret in a Machine says nothing about whether it exists.
	refused := fmt.Errorf("%w %q: it must exist, be readable by kairon-node, have type %s and an ownerReference to this Machine (uid %s)",
		errCloudInitSecret, ref.Name, model.SecretTypeCloudInit, m.Metadata.UID)
	if ref.Name == "" || m.Metadata.UID == "" {
		return m, refused
	}
	secret, err := a.Kube.GetCloudInitSecret(ctx, m.Namespace(), ref.Name)
	if err != nil || secret.Type != model.SecretTypeCloudInit {
		return m, refused
	}
	owned := false
	for _, o := range secret.Metadata.OwnerReferences {
		owned = owned || (o.APIVersion == model.APIVersion && o.Kind == model.KindMachine && o.Name == m.Metadata.Name && o.UID == m.Metadata.UID)
	}
	if !owned {
		return m, refused
	}
	ci, err := decodeCloudInit(secret.Data[model.CloudInitSecretKey])
	if err != nil {
		return m, fmt.Errorf("%w %q: %w", errCloudInitSecret, ref.Name, err)
	}
	m.Spec.CloudInit = commandsAsFiles(ci)
	return m, nil
}

// commandsAsFiles turns each runCmd entry into a file the entry then runs.
// FluxVM keeps the request and its redacted diagnostics bundle hides only file
// content, so a command line holding a secret would otherwise be readable
// there.
func commandsAsFiles(ci model.CloudInitSpec) model.CloudInitSpec {
	files := append([]model.CloudInitFile(nil), ci.WriteFiles...)
	cmds := make([]string, len(ci.RunCmd))
	for i, c := range ci.RunCmd {
		path := fmt.Sprintf("/var/lib/kairon/runcmd-%d", i)
		files = append(files, model.CloudInitFile{Path: path, Content: c + "\n", Permissions: "0700"})
		cmds[i] = "bash " + path
	}
	ci.WriteFiles, ci.RunCmd = files, cmds
	return ci
}

// decodeCloudInit parses a Secret's cloud-init. Its errors never quote the data.
func decodeCloudInit(data []byte) (model.CloudInitSpec, error) {
	var ci model.CloudInitSpec
	if len(data) == 0 {
		return ci, fmt.Errorf("key %s is empty", model.CloudInitSecretKey)
	}
	if len(data) > maxCloudInitSecret {
		return ci, fmt.Errorf("key %s is larger than 1 MiB", model.CloudInitSecretKey)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ci); err != nil || ci.SecretRef != nil {
		return model.CloudInitSpec{}, fmt.Errorf("key %s is not cloud-init JSON", model.CloudInitSecretKey)
	}
	if _, err := dec.Token(); err != io.EOF {
		return model.CloudInitSpec{}, fmt.Errorf("key %s is not cloud-init JSON", model.CloudInitSecretKey)
	}
	return ci, nil
}

// reportWaitingForCloudInit leaves the Machine Pending; the next pass retries.
func (a *Agent) reportWaitingForCloudInit(ctx context.Context, m model.Machine, cause error) error {
	status := m.Status
	status.Phase = "Pending"
	status.NodeName = a.NodeName
	status.Message = cause.Error()
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: "Ready", Status: "False", Reason: "WaitingForCloudInitSecret", Message: status.Message,
	})
	return a.patchMachineStatusIfChanged(ctx, m, status)
}

// hideCloudInit replaces a failed create's error for a Machine with secret
// cloud-init: FluxVM's reason may quote the request, and the error reaches
// status, events and logs.
func hideCloudInit(m model.Machine, err error) error {
	if err == nil || m.Spec.CloudInit.SecretRef == nil || fluxvm.IsCreatePending(err) {
		return err
	}
	var status *fluxvm.StatusError
	if errors.As(err, &status) {
		return fmt.Errorf("FluxVM refused to create the runtime (HTTP %d); its reason is withheld because the cloud-init comes from a Secret, see FluxVM's log on the node", status.StatusCode)
	}
	return errors.New("creating the runtime failed; the reason is withheld because the cloud-init comes from a Secret, see FluxVM's log on the node")
}
