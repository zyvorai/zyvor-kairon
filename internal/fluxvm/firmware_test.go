// Copyright 2026 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxvm

import (
	"strings"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestBuildCreateRequestFirmware(t *testing.T) {
	const code = "/usr/share/OVMF/OVMF_CODE_4M.fd"
	for _, tc := range []struct {
		name, firmware, backend, node string
		secureBoot                    bool
		want, wantErr                 string
	}{
		{name: "unset sends nothing", backend: "qemu", node: code},
		{name: "uefi", firmware: "uefi", backend: "qemu", node: code, want: code},
		{name: "node without firmware", firmware: "uefi", backend: "qemu", wantErr: "--uefi-firmware"},
		{name: "other backend", firmware: "uefi", backend: "cloud-hypervisor", node: code, wantErr: "qemu backend"},
		{name: "unknown value", firmware: "bios", backend: "qemu", node: code, wantErr: "only"},
		{name: "secure boot keeps the FluxVM default", firmware: "uefi", backend: "qemu", node: code, secureBoot: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := New("http://127.0.0.1:1", "")
			c.UEFIFirmware = tc.node
			m := model.Machine{
				Metadata: model.ObjectMeta{Name: "m", Namespace: "default"},
				Spec: model.MachineSpec{
					Image:     model.ImageSpec{Path: "/var/lib/fluxvm/images/a.raw"},
					Resources: model.ResourceSpec{CPU: "1", Memory: "1Gi"},
					Runtime:   model.RuntimeSpec{Backend: tc.backend},
					Firmware:  tc.firmware,
					Security:  model.SecuritySpec{SecureBoot: tc.secureBoot},
				},
			}
			got, err := buildCreateRequest(m, tc.backend, nil, nil)
			if err == nil {
				err = c.applyFirmware(m, &got)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Firmware != tc.want {
				t.Fatalf("firmware = %q, want %q", got.Firmware, tc.want)
			}
		})
	}
}
