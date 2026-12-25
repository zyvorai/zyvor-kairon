// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package crddrift compares the CustomResourceDefinition schemas installed in
// a cluster with the ones this binary was built with. Helm installs CRDs only
// on first install, so a cluster upgraded chart-side can silently lack newer
// fields: the API server prunes them from every write.
package crddrift

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// Schema is the subset of an OpenAPI v3 schema needed to list field paths.
type Schema struct {
	Properties            map[string]Schema `json:"properties,omitempty"`
	Items                 *Schema           `json:"items,omitempty"`
	PreserveUnknownFields bool              `json:"x-kubernetes-preserve-unknown-fields,omitempty"`
	AdditionalProperties  *Schema           `json:"-"`
}

// UnmarshalJSON decodes additionalProperties, which may be a bool or a schema.
func (s *Schema) UnmarshalJSON(b []byte) error {
	type plain Schema
	aux := struct {
		*plain
		AdditionalProperties json.RawMessage `json:"additionalProperties"`
	}{plain: (*plain)(s)}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	s.AdditionalProperties = nil
	if len(aux.AdditionalProperties) > 0 && aux.AdditionalProperties[0] == '{' {
		var ap Schema
		if err := json.Unmarshal(aux.AdditionalProperties, &ap); err != nil {
			return err
		}
		s.AdditionalProperties = &ap
	}
	return nil
}

// CRD is the slice of a CustomResourceDefinition this package reads.
type CRD struct {
	Spec struct {
		Group string `json:"group"`
		Names struct {
			Plural string `json:"plural"`
		} `json:"names"`
		Versions []struct {
			Name   string `json:"name"`
			Schema struct {
				OpenAPIV3Schema *Schema `json:"openAPIV3Schema"`
			} `json:"schema"`
		} `json:"versions"`
	} `json:"spec"`
}

// Name is the CRD's metadata name, plural.group.
func (c CRD) Name() string { return c.Spec.Names.Plural + "." + c.Spec.Group }

// Schema returns the schema of one version, or nil.
func (c CRD) Schema(version string) *Schema {
	for _, v := range c.Spec.Versions {
		if v.Name == version {
			return v.Schema.OpenAPIV3Schema
		}
	}
	return nil
}

// Load reads every CRD document under dir of fsys (the chart's crds folder).
func Load(fsys fs.FS, dir string) ([]CRD, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var out []CRD
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		data, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, err
		}
		for _, doc := range strings.Split(string(data), "\n---") {
			var c CRD
			if err := yaml.Unmarshal([]byte(doc), &c); err != nil {
				return nil, fmt.Errorf("%s: %w", e.Name(), err)
			}
			if c.Spec.Names.Plural != "" {
				out = append(out, c)
			}
		}
	}
	return out, nil
}

// Missing lists the field paths (dotted, "[]" for array items) present in want
// but absent from have. A subtree the installed schema leaves open
// (x-kubernetes-preserve-unknown-fields) is never reported.
func Missing(want, have *Schema) []string {
	var out []string
	missing(want, have, "", &out)
	sort.Strings(out)
	return out
}

func missing(want, have *Schema, prefix string, out *[]string) {
	if want == nil || have == nil || have.PreserveUnknownFields {
		return
	}
	for name, w := range want.Properties {
		path := prefix + name
		h, ok := have.Properties[name]
		if !ok {
			*out = append(*out, path)
			continue
		}
		w, h := w, h
		missing(&w, &h, path+".", out)
	}
	missing(want.Items, have.Items, strings.TrimSuffix(prefix, ".")+"[].", out)
	missing(want.AdditionalProperties, have.AdditionalProperties, strings.TrimSuffix(prefix, ".")+".*.", out)
}

// OlderThanClient is the message commands print when the API server dropped a
// field this client sent because the installed CRD predates it.
func OlderThanClient(field, version string) string {
	return fmt.Sprintf("the CRD is older than this client (the API server dropped %s): run %s", field, FixCommand(version))
}

// Drift is one CRD version whose installed schema lacks fields.
type Drift struct {
	CRD     string
	Version string
	Fields  []string
}

// Compare returns the drift of every wanted CRD against the installed ones
// returned by get (nil, false when the CRD is not installed: not drift).
func Compare(wanted []CRD, get func(name string) (CRD, bool)) []Drift {
	var out []Drift
	for _, w := range wanted {
		have, ok := get(w.Name())
		if !ok {
			continue
		}
		for _, v := range w.Spec.Versions {
			if v.Schema.OpenAPIV3Schema == nil {
				continue
			}
			if f := Missing(v.Schema.OpenAPIV3Schema, have.Schema(v.Name)); len(f) > 0 {
				out = append(out, Drift{CRD: w.Name(), Version: v.Name, Fields: f})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CRD != out[j].CRD {
			return out[i].CRD < out[j].CRD
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// FixCommand is the command that brings the cluster's CRDs up to date for the
// given client version ("dev" or unparsable: the main branch).
func FixCommand(version string) string {
	ref := "main"
	if strings.HasPrefix(version, "v") && strings.Count(version, ".") >= 2 && !strings.Contains(version, "dirty") {
		ref = version
	}
	return "kubectl apply --server-side --force-conflicts -f https://raw.githubusercontent.com/zyvorai/zyvor-kairon/" + ref + "/deploy/crd.yaml"
}
