// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package bootstrap turns a Cluster API bootstrap provider's cloud-config into
// the structured cloudInit of a Kairon Machine.
//
// Kairon (through FluxVM) has no raw user-data field, so anything that cannot
// be carried faithfully is an error, never dropped.
package bootstrap

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"sigs.k8s.io/yaml"
)

// ScriptPath is where the joined runcmd is written in the guest.
const ScriptPath = "/run/cluster-api/kairon-bootstrap.sh"

// LogPath receives the script's output in the guest, readable by root only.
// kubeadm prints join tokens, which must not reach the serial console: that is
// readable through Kairon's logs and incident bundles.
const LogPath = "/var/log/kairon-bootstrap.log"

const runScript = "install -m 0600 /dev/null " + LogPath + " && /bin/sh " + ScriptPath + " >>" + LogPath + " 2>&1"

const maxFileSize = 1 << 20

// CloudInit is a Kairon Machine's spec.cloudInit.
type CloudInit struct {
	Hostname          string   `json:"hostname"`
	SSHAuthorizedKeys []string `json:"sshAuthorizedKeys,omitempty"`
	Packages          []string `json:"packages,omitempty"`
	RunCmd            []string `json:"runCmd,omitempty"`
	WriteFiles        []File   `json:"writeFiles,omitempty"`
}

// File is one entry of spec.cloudInit.writeFiles.
type File struct {
	Path        string `json:"path"`
	Content     string `json:"content"`
	Permissions string `json:"permissions,omitempty"`
}

type cloudConfig struct {
	WriteFiles []struct {
		Path        string `json:"path"`
		Content     string `json:"content"`
		Permissions string `json:"permissions"`
		Owner       string `json:"owner"`
		Encoding    string `json:"encoding"`
		Append      bool   `json:"append"`
		Defer       bool   `json:"defer"`
	} `json:"write_files"`
	RunCmd   []any    `json:"runcmd"`
	Packages []string `json:"packages"`
}

var (
	// The only jinja variables Kairon can answer: both are the hostname.
	jinjaName = regexp.MustCompile(`\{\{\s*(?:ds\.meta_data|v1)\.(?:local_hostname|local-hostname|instance_id|instance-id)\s*\}\}`)
	jinjaLeft = regexp.MustCompile(`\{\{\s*(?:ds|v1)\.[^}]*\}\}|\{%`)
	ownerName = regexp.MustCompile(`^[a-z_][a-z0-9_-]*(:[a-z_][a-z0-9_-]*)?$`)
)

// Translate converts data, in the given bootstrap secret format, for the VM
// named hostname.
func Translate(data []byte, format, hostname string) (CloudInit, error) {
	out := CloudInit{Hostname: hostname}
	if format != "" && format != "cloud-config" {
		return out, fmt.Errorf("bootstrap data format %q is not supported; use cloud-config", format)
	}
	text := string(data)
	jinja := false
	if rest, ok := strings.CutPrefix(text, "## template: jinja\n"); ok {
		text, jinja = rest, true
	}
	if !strings.HasPrefix(text, "#cloud-config") {
		return out, errors.New("bootstrap data is not a #cloud-config document")
	}
	if jinja {
		text = jinjaName.ReplaceAllLiteralString(text, hostname)
		if m := jinjaLeft.FindString(text); m != "" {
			return out, fmt.Errorf("unsupported template expression %q: only the hostname and instance id are known", m)
		}
	}

	var keys map[string]any
	if err := yaml.Unmarshal([]byte(text), &keys); err != nil {
		return out, fmt.Errorf("parse cloud-config: %w", err)
	}
	var unsupported []string
	for k, v := range keys {
		switch k {
		case "write_files", "runcmd", "packages":
		default:
			if v != nil {
				unsupported = append(unsupported, k)
			}
		}
	}
	if len(unsupported) > 0 {
		slices.Sort(unsupported)
		return out, fmt.Errorf("cloud-config keys not supported by Kairon Machines: %s", strings.Join(unsupported, ", "))
	}
	var cc cloudConfig
	if err := yaml.UnmarshalStrict([]byte(text), &cc); err != nil {
		return out, fmt.Errorf("parse cloud-config: %w", err)
	}

	out.Packages = cc.Packages
	var script []string
	for _, f := range cc.WriteFiles {
		if f.Path == "" {
			return out, errors.New("write_files entry without a path")
		}
		if f.Append || f.Defer {
			return out, fmt.Errorf("write_files %s: append and defer are not supported", f.Path)
		}
		content, err := decode(f.Content, f.Encoding)
		if err != nil {
			return out, fmt.Errorf("write_files %s: %w", f.Path, err)
		}
		out.WriteFiles = append(out.WriteFiles, File{Path: f.Path, Content: content, Permissions: f.Permissions})
		if f.Owner != "" && f.Owner != "root" && f.Owner != "root:root" {
			if !ownerName.MatchString(f.Owner) {
				return out, fmt.Errorf("write_files %s: invalid owner %q", f.Path, f.Owner)
			}
			script = append(script, "chown "+f.Owner+" "+quote(f.Path))
		}
	}
	for _, c := range cc.RunCmd {
		line, err := command(c)
		if err != nil {
			return out, err
		}
		script = append(script, line)
	}
	// cloud-init runs all of runcmd as one shell script, so exports and cd
	// carry from one entry to the next. Kairon runs each runCmd entry in its
	// own shell, hence one script file.
	if len(script) > 0 {
		out.WriteFiles = append(out.WriteFiles, File{Path: ScriptPath, Permissions: "0700", Content: "#!/bin/sh\n" + strings.Join(script, "\n") + "\n"})
		out.RunCmd = []string{runScript}
	}
	return out, nil
}

func decode(content, encoding string) (string, error) {
	var b64, gz bool
	switch encoding {
	case "", "text/plain":
	case "b64", "base64":
		b64 = true
	case "gz", "gzip":
		gz = true
	case "gz+b64", "gz+base64", "gzip+b64", "gzip+base64":
		b64, gz = true, true
	default:
		return "", fmt.Errorf("unsupported encoding %q", encoding)
	}
	raw := []byte(content)
	if b64 {
		var err error
		if raw, err = base64.StdEncoding.DecodeString(strings.TrimSpace(content)); err != nil {
			return "", fmt.Errorf("decode base64: %w", err)
		}
	}
	if gz {
		r, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return "", fmt.Errorf("decompress: %w", err)
		}
		if raw, err = io.ReadAll(io.LimitReader(r, maxFileSize+1)); err != nil {
			return "", fmt.Errorf("decompress: %w", err)
		}
	}
	if len(raw) > maxFileSize {
		return "", errors.New("larger than 1 MiB")
	}
	if !utf8.Valid(raw) {
		return "", errors.New("binary content is not supported")
	}
	return string(raw), nil
}

// command renders one runcmd entry: a string is shell text, a list is argv.
func command(c any) (string, error) {
	switch v := c.(type) {
	case string:
		return v, nil
	case []any:
		args := make([]string, len(v))
		for i, a := range v {
			s, ok := a.(string)
			if !ok {
				return "", fmt.Errorf("runcmd argument %v is not a string", a)
			}
			args[i] = quote(s)
		}
		return strings.Join(args, " "), nil
	}
	return "", fmt.Errorf("runcmd entry %v is neither a string nor a list", c)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
