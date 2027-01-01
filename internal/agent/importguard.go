// Copyright 2027 Zyvor AI Labs · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

// Checks on a downloaded archive or disk before FluxVM's image import reads
// it. The bytes come from whoever authored the image, and the converter opens
// whatever files they name with its own privileges.

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode"
)

const (
	tarBlock          = 512
	maxOVAMembers     = 64
	maxOVFBytes       = 1 << 20
	maxVirtualDisk    = uint64(64) << 40 // above the largest VMDK VMware creates
	diskProbeBytes    = 512
	vmdkDescriptorMin = 20 * 512 // what QEMU reads looking for a parent
	vmdkDescriptorMax = 64 << 10
)

// checkImportSource rejects a source that would make the import read a file
// outside itself or create an implausibly large disk. ova selects the archive
// checks; anything else is a single disk image.
func checkImportSource(path string, ova bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if ova {
		return checkOVA(f, st.Size())
	}
	return checkDisk(io.NewSectionReader(f, 0, st.Size()))
}

// ovaMembers reads the tar headers itself and accepts only plain files with a
// bare name, so there is no extension (PAX, long name, sparse, link) that
// Kairon and FluxVM's tar reader could read differently.
func ovaMembers(r io.ReaderAt, size int64) (map[string]*io.SectionReader, error) {
	members := map[string]*io.SectionReader{}
	hdr := make([]byte, tarBlock)
	for off := int64(0); off+tarBlock <= size; {
		if _, err := r.ReadAt(hdr, off); err != nil {
			return nil, fmt.Errorf("read OVA header: %w", err)
		}
		if bytes.Count(hdr, []byte{0}) == tarBlock {
			break
		}
		var sum int64
		for i, b := range hdr {
			if i >= 148 && i < 156 {
				b = ' '
			}
			sum += int64(b)
		}
		if want, err := tarNumber(hdr[148:156]); err != nil || want != sum {
			return nil, errors.New("OVA is not a tar archive (bad header checksum)")
		}
		name := cString(hdr[0:100])
		if (hdr[156] != '0' && hdr[156] != 0) || (string(hdr[257:263]) == "ustar\x00" && hdr[345] != 0) || !safeMemberName(name) {
			return nil, fmt.Errorf("OVA member %q: only plain files with a bare name are accepted (repack with tar --format=ustar, or gnu for members over 8 GiB)", name)
		}
		n, err := tarNumber(hdr[124:136])
		if err != nil || n < 0 || n > size-off-tarBlock {
			return nil, fmt.Errorf("OVA member %q: size runs past the end of the archive", name)
		}
		if _, dup := members[name]; dup {
			return nil, fmt.Errorf("OVA member %q appears twice", name)
		}
		if len(members) == maxOVAMembers {
			return nil, fmt.Errorf("OVA has more than %d members", maxOVAMembers)
		}
		members[name] = io.NewSectionReader(r, off+tarBlock, n)
		off += tarBlock + (n+tarBlock-1)/tarBlock*tarBlock
	}
	return members, nil
}

func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

// tarNumber decodes an octal or GNU base-256 header field.
func tarNumber(b []byte) (int64, error) {
	if b[0]&0x80 != 0 {
		n := uint64(b[0] & 0x7f)
		for _, c := range b[1:] {
			if n > 1<<54 {
				return 0, errors.New("tar number overflows")
			}
			n = n<<8 | uint64(c)
		}
		return int64(n), nil //nolint:gosec // bounded above
	}
	return strconv.ParseInt(strings.Trim(string(b), " \x00"), 8, 64)
}

// safeMemberName is a bare, visible file name with no control characters
// (which XML attribute normalization would change).
func safeMemberName(name string) bool {
	return name != "" && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, `/\`) &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || r == unicode.ReplacementChar }) < 0
}

func checkOVA(r io.ReaderAt, size int64) error {
	members, err := ovaMembers(r, size)
	if err != nil {
		return err
	}
	var ovf *io.SectionReader
	for name, m := range members {
		if strings.HasSuffix(strings.ToLower(name), ".ovf") {
			if ovf != nil {
				return errors.New("OVA has more than one .ovf descriptor")
			}
			ovf = m
		}
	}
	if ovf == nil {
		return errors.New("OVA has no .ovf descriptor")
	}
	if ovf.Size() > maxOVFBytes {
		return fmt.Errorf("OVF descriptor is larger than %d bytes", maxOVFBytes)
	}
	disks, err := ovfDiskFiles(ovf, members)
	if err != nil {
		return err
	}
	for _, name := range disks {
		if err := checkDisk(members[name]); err != nil {
			return fmt.Errorf("OVA disk %s: %w", name, err)
		}
	}
	return nil
}

// ovfDiskFiles requires every file the descriptor references to be a member
// of the archive, and returns the ones a Disk element uses.
func ovfDiskFiles(r io.Reader, members map[string]*io.SectionReader) ([]string, error) {
	files := map[string][]string{} // File id to hrefs
	var refs []string
	dec := xml.NewDecoder(r)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse OVF: %w", err)
		}
		switch t := tok.(type) {
		case xml.Directive:
			return nil, errors.New("OVF must not contain a DTD")
		case xml.StartElement:
			var ids, hrefs []string
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "id":
					ids = append(ids, a.Value)
				case "href":
					hrefs = append(hrefs, a.Value)
				case "fileRef":
					if t.Name.Local == "Disk" {
						refs = append(refs, a.Value)
					}
				case "compression", "chunkSize":
					if t.Name.Local == "File" {
						return nil, fmt.Errorf("OVF File %s is not supported", a.Name.Local)
					}
				}
			}
			if t.Name.Local != "File" {
				continue
			}
			for _, h := range hrefs {
				if members[h] == nil {
					return nil, fmt.Errorf("OVF references %q, which is not a file in the OVA", h)
				}
			}
			for _, id := range ids {
				files[id] = append(files[id], hrefs...)
			}
		}
	}
	var out []string
	for _, ref := range refs {
		out = append(out, files[ref]...)
	}
	if len(out) == 0 {
		return nil, errors.New("OVF describes no disk")
	}
	return out, nil
}

// checkDisk rejects the formats that can name another file (backing file,
// parent, extent, external data file) unless the image provably does not.
func checkDisk(r *io.SectionReader) error {
	head := make([]byte, diskProbeBytes)
	n, err := r.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read disk header: %w", err)
	}
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte("KDMV")):
		return checkSparseVMDK(r, head)
	case bytes.HasPrefix(head, qcow2Magic):
		return checkQcow2(head)
	case bytes.HasPrefix(head, []byte("COWD")), bytes.HasPrefix(head, []byte("QED\x00")):
		return errors.New("ESX sparse and QED disks are not supported")
	case isVMDKDescriptor(head):
		return errors.New("a text VMDK descriptor names other files; export a monolithicSparse or streamOptimized disk")
	}
	return nil
}

// isVMDKDescriptor matches what FluxVM and QEMU each take for a descriptor:
// the header comment, or a version= line after comments and blank lines.
func isVMDKDescriptor(head []byte) bool {
	if bytes.HasPrefix(head, []byte("# Disk DescriptorFile")) {
		return true
	}
	for _, line := range strings.Split(string(head), "\n") {
		if strings.HasPrefix(line, "#") || strings.TrimLeft(line, " \r") == "" {
			continue
		}
		switch strings.TrimSuffix(line, "\r") {
		case "version=1", "version=2", "version=3":
			return true
		}
		return false
	}
	return false
}

func checkSparseVMDK(r io.ReaderAt, head []byte) error {
	if len(head) < diskProbeBytes {
		return errors.New("truncated VMDK header")
	}
	capacity := binary.LittleEndian.Uint64(head[12:20])
	offset := binary.LittleEndian.Uint64(head[28:36])
	sectors := binary.LittleEndian.Uint64(head[36:44])
	// Capacity 0 makes QEMU treat the file as a descriptor and open its extents.
	if capacity == 0 || capacity > maxVirtualDisk/512 {
		return fmt.Errorf("VMDK capacity of %d sectors is out of range", capacity)
	}
	if offset == 0 || offset > 1<<32 || sectors > vmdkDescriptorMax/512 {
		return errors.New("VMDK has no usable embedded descriptor")
	}
	read := func(off, length uint64) (string, error) {
		b := make([]byte, length)
		n, err := r.ReadAt(b, int64(off)) //nolint:gosec // offset is bounded above
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read VMDK descriptor: %w", err)
		}
		return string(b[:n]), nil
	}
	desc, err := read(offset*512, max(sectors*512, vmdkDescriptorMin))
	if err != nil {
		return err
	}
	// QEMU looks for the parent at sector 1 whatever the header says.
	sector1, err := read(512, vmdkDescriptorMin)
	if err != nil {
		return err
	}
	if strings.Contains(desc, "parentFileNameHint") || strings.Contains(sector1, "parentFileNameHint") {
		return errors.New("VMDK is a delta disk with a parent; consolidate snapshots before exporting")
	}
	var createType, parentCID string
	for _, line := range strings.Split(cString([]byte(desc)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		v = strings.Trim(strings.TrimSpace(v), `"`)
		switch strings.TrimSpace(k) {
		case "createType":
			createType = v
		case "parentCID":
			parentCID = v
		}
	}
	if (createType != "monolithicSparse" && createType != "streamOptimized") || !strings.EqualFold(parentCID, "ffffffff") {
		return fmt.Errorf("VMDK createType %q with parentCID %q is not a self-contained disk", createType, parentCID)
	}
	return nil
}

func checkQcow2(head []byte) error {
	if len(head) < 104 {
		return errors.New("truncated qcow2 header")
	}
	version := binary.BigEndian.Uint32(head[4:8])
	if version != 2 && version != 3 {
		return fmt.Errorf("qcow version %d is not supported", version)
	}
	if binary.BigEndian.Uint64(head[8:16]) != 0 {
		return errors.New("qcow2 has a backing file; flatten it (qemu-img convert) before use")
	}
	if version == 3 && binary.BigEndian.Uint64(head[72:80])&(1<<2) != 0 {
		return errors.New("qcow2 has an external data file")
	}
	if binary.BigEndian.Uint64(head[24:32]) > maxVirtualDisk {
		return errors.New("qcow2 virtual size is out of range")
	}
	return nil
}
