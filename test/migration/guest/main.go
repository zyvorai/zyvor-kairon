// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

//go:build linux

// Command guest is /init of the live-migration test VM. It rewrites a working
// set at a chosen rate, checks that every page still holds what it last wrote,
// and prints a numbered beat on the serial console. A migration that loses a
// page shows up as errors; two running copies of the guest print the same beat
// numbers on two consoles.
//
// Kernel command line: kairon.mib=<working set> kairon.rate=<MiB/s>.
package main

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	page = 4096
	tick = 10 * time.Millisecond
)

func param(cmdline, name string, def int) int {
	for _, f := range strings.Fields(cmdline) {
		if v, ok := strings.CutPrefix(f, name+"="); ok {
			if n, err := strconv.Atoi(v); err == nil {
				return n
			}
		}
	}
	return def
}

func main() {
	_ = os.MkdirAll("/proc", 0o755)
	_ = os.MkdirAll("/dev", 0o755)
	_ = syscall.Mount("proc", "/proc", "proc", 0, "")
	_ = syscall.Mount("devtmpfs", "/dev", "devtmpfs", 0, "")
	out, err := os.OpenFile("/dev/ttyS0", os.O_WRONLY, 0)
	if err != nil {
		out = os.Stdout
	}
	cmdline, _ := os.ReadFile("/proc/cmdline")
	mib := param(string(cmdline), "kairon.mib", 128)
	rate := param(string(cmdline), "kairon.rate", 1)

	pages := mib << 20 / page
	mem := make([]byte, pages*page)
	// Random bodies: a page of zeros or repeats would cross the link for free.
	_, _ = rand.Read(mem)
	want := make([]uint64, pages) // last stamp written to each page
	body := make([]uint64, pages) // a word of the body that never changes
	for i := range pages {
		binary.LittleEndian.PutUint64(mem[i*page:], 0)
		body[i] = binary.LittleEndian.Uint64(mem[i*page+2048:])
	}
	var id [6]byte
	_, _ = rand.Read(id[:])

	perTick := max(rate<<20/page/int(time.Second/tick), 1)
	var next, beat, errors, stamp uint64
	lastBeat := time.Now()
	for {
		start := time.Now()
		for range perTick {
			i := int(next % uint64(pages))
			next++
			p := mem[i*page:]
			if binary.LittleEndian.Uint64(p) != want[i] || binary.LittleEndian.Uint64(p[2048:]) != body[i] {
				errors++
			}
			stamp++
			want[i] = stamp
			binary.LittleEndian.PutUint64(p, stamp)
		}
		if time.Since(lastBeat) >= 100*time.Millisecond {
			lastBeat = time.Now()
			beat++
			_, _ = fmt.Fprintf(out, "B %x %d %d\n", id, beat, errors)
		}
		// No catching up: a throttled vCPU must dirty less.
		if d := tick - time.Since(start); d > 0 {
			time.Sleep(d)
		}
	}
}
