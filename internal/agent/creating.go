// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"strings"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/model"
)

const creatingMessage = "FluxVM is still creating the VM (preparing its image and disk)"

func isCreating(rec *fluxvm.Record) bool {
	return rec != nil && strings.EqualFold(rec.Status, "creating")
}

// reportCreating shows a create that has not finished as Starting, not Error.
// rec is nil while FluxVM has not recorded the VM yet; cause is then why the
// create call did not answer.
func (a *Agent) reportCreating(ctx context.Context, m model.Machine, rec *fluxvm.Record, vs csiVolumeStatus, cause error) error {
	if err := a.pruneStaleCSIVolume(ctx, m, vs); err != nil {
		return err
	}
	if cause != nil {
		a.log().Info("create still in progress", "namespace", m.Namespace(), "machine", m.Metadata.Name, "reason", cause.Error())
	}
	status := m.Status
	status.Phase = "Starting"
	status.NodeName = a.NodeName
	status.Message = creatingMessage
	status.RuntimeID = ""
	if rec != nil {
		status.RuntimeID = rec.ID()
		if rec.Backend != "" {
			status.Backend = rec.Backend
		}
	}
	// The staged volume must be known to teardown if the Machine is deleted now.
	status.VolumeStagingPath = vs.StagingPath
	status.VolumePublishPath = vs.PublishPath
	status.VolumeHandle = vs.VolumeID
	status.VolumeDriver = vs.Driver
	status.Conditions = model.SetCondition(status.Conditions, model.Condition{
		Type: "Ready", Status: "False", Reason: "Creating", Message: status.Message,
	})
	return a.patchMachineStatusIfChanged(ctx, m, status)
}
