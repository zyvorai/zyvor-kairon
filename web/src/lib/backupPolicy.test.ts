// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from "vitest";
import { fieldNames } from "./backupPolicy";

describe("fieldNames", () => {
  it("names the form field, not the spec field", () => {
    expect(fieldNames("spec.incrementalEvery must be at least 5m")).toBe("Back up every must be at least 5m");
    expect(fieldNames("incrementalEvery: invalid duration")).toBe("Back up every: invalid duration");
    expect(fieldNames("fullEvery must be longer than incrementalEvery")).toBe("New full chain every must be longer than Back up every");
  });
  it("leaves other messages alone", () => {
    expect(fieldNames("name is required")).toBe("name is required");
  });
});
