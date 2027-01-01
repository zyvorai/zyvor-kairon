// Copyright 2027 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fleet

import (
	"encoding/json"
	"testing"

	"github.com/zyvorai/kairon/internal/model"
)

func TestValidateMissingSpecSaysSo(t *testing.T) {
	for _, raw := range []string{"", "null"} {
		o := model.FleetResource{Kind: "MachineHAProfile", Metadata: model.ObjectMeta{Name: "a", Namespace: "default"}, Spec: json.RawMessage(raw)}
		if err := Validate(o); err == nil || err.Error() != "spec is required" {
			t.Errorf("spec %q: %v", raw, err)
		}
	}
}
