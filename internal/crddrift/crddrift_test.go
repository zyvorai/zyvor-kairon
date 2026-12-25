// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package crddrift

import (
	"reflect"
	"testing"
	"testing/fstest"
)

const wantCRD = `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
spec:
  group: kairon.zyvor.dev
  names: {plural: machines}
  versions:
  - name: v1
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
            properties:
              access:
                type: object
                properties:
                  gateway: {type: object}
              cdroms:
                type: array
                items:
                  type: object
                  properties:
                    name: {type: string}
                    imageRef: {type: string}
              open:
                type: object
                properties:
                  a: {type: string}
`

const haveCRD = `
spec:
  group: kairon.zyvor.dev
  names: {plural: machines}
  versions:
  - name: v1
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
            properties:
              cdroms:
                type: array
                items:
                  type: object
                  properties:
                    name: {type: string}
              open:
                type: object
                x-kubernetes-preserve-unknown-fields: true
`

func TestCompareNamesMissingFields(t *testing.T) {
	want, err := Load(fstest.MapFS{"crds/m.yaml": {Data: []byte(wantCRD)}}, "crds")
	if err != nil || len(want) != 1 {
		t.Fatalf("load: %v %d", err, len(want))
	}
	have, err := Load(fstest.MapFS{"crds/m.yaml": {Data: []byte(haveCRD)}}, "crds")
	if err != nil {
		t.Fatal(err)
	}
	got := Compare(want, func(name string) (CRD, bool) {
		if name == have[0].Name() {
			return have[0], true
		}
		return CRD{}, false
	})
	exp := []Drift{{CRD: "machines.kairon.zyvor.dev", Version: "v1", Fields: []string{"spec.access", "spec.cdroms[].imageRef"}}}
	if !reflect.DeepEqual(got, exp) {
		t.Fatalf("got %+v want %+v", got, exp)
	}
	if d := Compare(want, func(string) (CRD, bool) { return CRD{}, false }); len(d) != 0 {
		t.Fatalf("an uninstalled CRD is not drift: %+v", d)
	}
}

func TestFixCommand(t *testing.T) {
	if got := FixCommand("v0.10.11"); got != "kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/v0.10.11/deploy/crd.yaml" {
		t.Fatal(got)
	}
	if got := FixCommand("dev"); got[len(got)-len("main/deploy/crd.yaml"):] != "main/deploy/crd.yaml" {
		t.Fatal(got)
	}
}
