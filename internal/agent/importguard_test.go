// Copyright 2027 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"archive/tar"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type tarEntry struct {
	name string
	body []byte
	link bool
}

func ovaBytes(t *testing.T, entries ...tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Format: tar.FormatUSTAR, Typeflag: tar.TypeReg}
		if e.link {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, "/etc/passwd", 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if !e.link {
			if _, err := w.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func ovfWith(href, extra string) []byte {
	return []byte(`<?xml version="1.0"?>
<Envelope xmlns:ovf="o"><References><File ovf:href="` + href + `" ovf:id="f1"` + extra + `/></References>
<DiskSection><Disk ovf:diskId="d1" ovf:fileRef="f1"/></DiskSection></Envelope>`)
}

func sparseVMDK(capacity uint64, descriptor string) []byte {
	b := make([]byte, 512+vmdkDescriptorMin)
	copy(b, "KDMV")
	binary.LittleEndian.PutUint64(b[12:], capacity)
	binary.LittleEndian.PutUint64(b[28:], 1)
	binary.LittleEndian.PutUint64(b[36:], 20)
	copy(b[512:], descriptor)
	return b
}

const goodDescriptor = "# Disk DescriptorFile\nversion=1\nparentCID=ffffffff\ncreateType=\"streamOptimized\"\n"

func qcow2Header(backing, incompatible uint64) []byte {
	b := make([]byte, 104)
	copy(b, qcow2Magic)
	binary.BigEndian.PutUint32(b[4:], 3)
	binary.BigEndian.PutUint64(b[8:], backing)
	binary.BigEndian.PutUint64(b[24:], 1<<30)
	binary.BigEndian.PutUint64(b[72:], incompatible)
	return b
}

func TestCheckImportSource(t *testing.T) {
	disk := tarEntry{name: "d.vmdk", body: sparseVMDK(2048, goodDescriptor)}
	ova := func(ovf []byte, more ...tarEntry) []byte {
		return ovaBytes(t, append([]tarEntry{{name: "vm.ovf", body: ovf}}, more...)...)
	}
	withDisk := func(body []byte) []byte { return ova(ovfWith("d.vmdk", ""), tarEntry{name: "d.vmdk", body: body}) }
	for _, tc := range []struct {
		name string
		data []byte
		ova  bool
		want string // empty means accepted
	}{
		{"good OVA", ova(ovfWith("d.vmdk", ""), disk), true, ""},
		{"raw disk in OVA", withDisk(make([]byte, 4096)), true, ""},
		{"absolute href", ova(ovfWith("/dev/sda", ""), disk), true, "not a file in the OVA"},
		{"parent directory href", ova(ovfWith("../x/disk0.raw", ""), disk), true, "not a file in the OVA"},
		{"encoded href", ova(ovfWith("&#47;etc&#47;shadow", ""), disk), true, "not a file in the OVA"},
		{"missing href", ova(ovfWith("other.vmdk", ""), disk), true, "not a file in the OVA"},
		{"compressed file", ova(ovfWith("d.vmdk", ` ovf:compression="gzip"`), disk), true, "not supported"},
		{"DTD", ova(append([]byte("<!DOCTYPE x [<!ENTITY a \"b\">]>"), ovfWith("d.vmdk", "")[21:]...), disk), true, "DTD"},
		{"huge descriptor", ova(make([]byte, maxOVFBytes+1), disk), true, "larger than"},
		{"no descriptor", ovaBytes(t, disk), true, "no .ovf"},
		{"two descriptors", ova(ovfWith("d.vmdk", ""), disk, tarEntry{name: "b.ovf", body: ovfWith("d.vmdk", "")}), true, "more than one"},
		{"traversal member", ova(ovfWith("d.vmdk", ""), disk, tarEntry{name: "../escape", body: []byte("x")}), true, "bare name"},
		{"symlink member", ova(ovfWith("d.vmdk", ""), tarEntry{name: "d.vmdk", link: true}), true, "bare name"},
		{"duplicate member", ova(ovfWith("d.vmdk", ""), disk, disk), true, "twice"},
		{"truncated member", ova(ovfWith("d.vmdk", ""), disk)[:4096], true, "past the end"},
		{"not a tar", bytes.Repeat([]byte("x"), 2048), true, "not a tar"},
		{"descriptor disk", withDisk([]byte("# Disk DescriptorFile\nRW 1 FLAT \"/etc/shadow\" 0\n")), true, "text VMDK descriptor"},
		{"descriptor without header", []byte("# x\n\nversion=1\ncreateType=\"vmfs\"\n"), false, "text VMDK descriptor"},
		{"sparse with parent", withDisk(sparseVMDK(2048, goodDescriptor+"parentFileNameHint=\"/x.vmdk\"\n")), true, "parent"},
		{"sparse split extent", sparseVMDK(2048, "createType=\"twoGbMaxExtentSparse\"\nparentCID=ffffffff\n"), false, "not a self-contained"},
		{"sparse zero capacity", sparseVMDK(0, goodDescriptor), false, "out of range"},
		{"sparse huge capacity", sparseVMDK(1<<50, goodDescriptor), false, "out of range"},
		{"good sparse", sparseVMDK(2048, goodDescriptor), false, ""},
		{"good qcow2", qcow2Header(0, 0), false, ""},
		{"backed qcow2 in OVA", withDisk(qcow2Header(512, 0)), true, "backing file"},
		{"qcow2 data file", qcow2Header(0, 4), false, "external data file"},
		{"QED", []byte("QED\x00rest"), false, "not supported"},
		{"ESX sparse", []byte("COWDrest"), false, "not supported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "src")
			if err := os.WriteFile(path, tc.data, 0o600); err != nil {
				t.Fatal(err)
			}
			err := checkImportSource(path, tc.ova)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("rejected: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
