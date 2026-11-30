// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"io"
	"os"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/cli"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
)

func TestUninstallDryRunPrintsManifest(t *testing.T) {
	store := storage.Init(driver.NewMemory())
	manifest := "---\nkind: Deployment\nmetadata: {name: kairon-controller}\n"
	if err := store.Create(&release.Release{
		Name: "kairon", Namespace: "kairon-system", Version: 1, Manifest: manifest,
		Info:  &release.Info{Status: release.StatusDeployed},
		Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "kairon"}},
	}); err != nil {
		t.Fatal(err)
	}
	old := uninstallActionConfig
	defer func() { uninstallActionConfig = old }()
	uninstallActionConfig = func(string) (*action.Configuration, *cli.EnvSettings, error) {
		return &action.Configuration{
			Releases:   store,
			KubeClient: &kubefake.PrintingKubeClient{Out: io.Discard},
			Log:        func(string, ...any) {},
		}, cli.New(), nil
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	runErr := sdkUninstall(&helmInstallOpts{ReleaseName: "kairon", Namespace: "kairon-system", DryRun: true})
	os.Stdout = stdout
	_ = w.Close()
	out, err := io.ReadAll(r)
	if runErr != nil || err != nil {
		t.Fatalf("uninstall: %v, read: %v", runErr, err)
	}
	if !strings.Contains(string(out), "would delete") || !strings.Contains(string(out), "kairon-controller") {
		t.Fatalf("output = %q", out)
	}
	if rel, err := store.Last("kairon"); err != nil || rel.Info.Status != release.StatusDeployed {
		t.Fatalf("a dry run changed the release: %v %v", rel, err)
	}
}
