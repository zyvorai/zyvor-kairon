// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package gpusim is a SIMULATED GPU harness: its tests feed synthetic
// NodeTopology objects, built from GPU shapes taken from Zyvor Janus
// hardware profiles, to Kairon's real scheduler and topology allocator and
// check placement invariants. No GPU, driver, mdev, VFIO or guest is
// involved, so nothing here is hardware evidence: it must never become a
// pass row in docs/COMPATIBILITY.md. See docs/gpu-simulation.md.
//
// The package holds only tests.
package gpusim
