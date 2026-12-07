// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import { describe, expect, it } from 'vitest';
import { passwordCommands, resetCommands } from './passwordHelp';

describe('passwordCommands', () => {
  it('reads the generated admin password when username sign-in is on', () => {
    const [helm, host] = passwordCommands(true);
    expect(helm.command).toBe(
      "kubectl -n kairon-system get secret kairon-ui-session -o jsonpath='{.data.defaultAdminPassword}' | base64 -d; echo",
    );
    expect(host.command).toBe("sudo grep '^KAIRON_UI_DEFAULT_ADMIN_PASSWORD=' /etc/kairon/kairon-ui.env");
  });

  it('reads the shared token on a token-only server', () => {
    const [helm, host] = passwordCommands(false);
    expect(helm.command).toContain("get secret kairon-ui-token -o jsonpath='{.data.token}'");
    expect(host.command).toContain('^KAIRON_UI_TOKEN=');
  });
});

describe('resetCommands', () => {
  it('points at the reset tools for the built-in admin', () => {
    expect(resetCommands(true).map((c) => c.command)).toEqual([
      'kaironctl ui reset-password',
      'sudo kairon-ui-reset-password',
    ]);
  });

  it('offers nothing on a token-only server', () => {
    expect(resetCommands(false)).toEqual([]);
  });
});
